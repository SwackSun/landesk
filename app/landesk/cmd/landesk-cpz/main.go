// landesk-cpz runs on the foreground Zero console. Input is read only from
// that console while the user has a desktop session open.
package main

import (
	"bufio"
	"context"
	"cpz.local/landesk/internal/identity"
	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/nodes"
	"cpz.local/landesk/internal/pc"
	"cpz.local/landesk/internal/release"
	"cpz.local/landesk/internal/wire"
	"errors"
	"fmt"
	"golang.org/x/term"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

func control(r *bufio.Reader, w io.Writer, d wire.Status) error {
	x, y := d.Width/2, d.Height/2
	mouse := func(mask int) error { return wire.Send(w, wire.Input{Type: "mouse", Mask: mask, X: x, Y: y}) }
	pointer, drag := false, false
	defer func() {
		if drag {
			mouse(10)
		}
	}()
	if e := mouse(0); e != nil {
		return e
	}
	for {
		ch, size, e := r.ReadRune()
		if e != nil {
			return e
		}
		if ch == 29 || ch == 3 {
			return nil
		}
		if ch == 16 {
			if drag {
				if e = mouse(10); e != nil {
					return e
				}
				drag = false
			}
			pointer = !pointer
			continue
		}
		if pointer {
			step := max(1, d.Width/80)
			if unicode.IsUpper(ch) {
				step = 1
			}
			switch unicode.ToLower(ch) {
			case 'q':
				return nil
			case 'a':
				x = max(0, x-step)
			case 'd':
				x = min(d.Width-1, x+step)
			case 'w':
				y = max(0, y-step)
			case 's':
				y = min(d.Height-1, y+step)
			case ' ', 'r':
				if drag {
					continue
				}
				down := 9
				if ch == 'r' {
					down = 17
				}
				if e = mouse(down); e != nil {
					return e
				}
				if e = mouse(down + 1); e != nil {
					return e
				}
				continue
			case 'g':
				if drag {
					e = mouse(10)
				} else {
					e = mouse(9)
				}
				if e != nil {
					return e
				}
				drag = !drag
				continue
			case 'u', 'j':
				dy := 1
				if ch == 'j' {
					dy = -1
				}
				if e = wire.Send(w, wire.Input{Type: "mouse", Mask: 3, Y: dy}); e != nil {
					return e
				}
				continue
			default:
				continue
			}
			if e = mouse(0); e != nil {
				return e
			}
			continue
		}
		var ev wire.Input
		switch ch {
		case '\r', '\n':
			ev = wire.Input{Type: "key", Key: 27}
		case 8, 127:
			ev = wire.Input{Type: "key", Key: 2}
		case '\t':
			ev = wire.Input{Type: "key", Key: 31}
		case 27:
			// Terminal arrow keys are ESC [ A..D; only inspect queued bytes so Escape
			// itself never blocks the local disconnect shortcut.
			ev = wire.Input{Type: "key", Key: 8}
			if r.Buffered() >= 2 {
				seq, _ := r.Peek(2)
				arrows := map[byte]int{'A': 32, 'B': 6, 'C': 28, 'D': 22}
				if k := arrows[seq[1]]; seq[0] == '[' && k != 0 {
					r.Discard(2)
					ev.Key = k
				}
			}
		default:
			if !unicode.IsPrint(ch) || (ch == utf8.RuneError && size == 1) {
				continue
			}
			ev = wire.Input{Type: "text", Text: string(ch)}
		}
		if e = wire.Send(w, ev); e != nil {
			return e
		}
	}
}
func hdmiResolution(dir string) (string, error) {
	value, err := os.ReadFile(filepath.Join(dir, "hdmi-resolution"))
	if os.IsNotExist(err) {
		return "1080p", nil
	}
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(value)) == "1080p" {
		return "1080p", nil
	}
	return "720p", nil
}

func displayProfile(root string, prefer1080 bool) string {
	fallback := "lcd"
	connectors, _ := filepath.Glob(filepath.Join(root, "card*-HDMI-A-*/status"))
	for _, path := range connectors {
		status, _ := os.ReadFile(path)
		modes, _ := os.ReadFile(filepath.Join(filepath.Dir(path), "modes"))
		if strings.TrimSpace(string(status)) == "connected" {
			for _, m := range strings.Fields(string(modes)) {
				if prefer1080 && m == "1920x1080" {
					return "hdmi1080"
				}
				if m == "1280x720" {
					fallback = "hdmi"
				}
			}
		}
	}
	return fallback
}
func run() error {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--serve":
			return runService()
		case "--stop-service":
			return stopService()
		}
	}
	if !term.IsTerminal(0) && !(len(os.Args) == 3 && os.Args[1] == "--forget") {
		return errors.New("start from a Zero terminal")
	}
	reader := bufio.NewReader(os.Stdin)
	if term.IsTerminal(0) {
		restore, err := prepareConsole()
		if err != nil {
			return err
		}
		defer restore()
	}
	if len(os.Args) == 1 {
		return hostMenu(reader)
	}
	args := os.Args[1:]
	if args[0] == "connect" && (len(args) == 1 || len(args) == 2 && args[1] == "--uac") {
		return connectionScreen(reader)
	}
	var target string
	var previous lan.Target
	if len(args) >= 3 && args[0] == "connect" && args[1] == "--target" {
		target = args[2]
		if len(args) == 5 && args[3] == "--replace" {
			var err error
			previous, err = lan.ParseTarget(args[4])
			if err != nil {
				return err
			}
			args = args[:3]
		}
		args = append([]string{"connect"}, args[3:]...)
	}
	return runClient(reader, args, target, previous)
}

var sessionLog = log.New(io.Discard, "", log.Ldate|log.Ltime|log.LUTC)

func runClient(reader *bufio.Reader, args []string, target string, previous lan.Target) (result error) {
	// Older launchers passed --uac. The host now selects the desktop.
	if len(args) == 2 && args[1] == "--uac" {
		args = args[:1]
	}
	config, e := os.UserConfigDir()
	if e != nil {
		return e
	}
	dir := filepath.Join(config, "cpz-control", "devices")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	store := nodes.Store(dir)
	if len(args) == 2 && args[0] == "--forget" {
		t, err := lan.ParseTarget(args[1])
		if err != nil {
			return err
		}
		return identity.Unbind(hostDir, store, t)
	}
	if len(args) != 1 {
		return errors.New("usage: landesk-cpz [connect|lcd|hdmi] [--uac]")
	}
	mode := args[0]
	const connectionMode = "connect"
	logDir := filepath.Join(config, "landesk-cpz")
	logPath := filepath.Join(logDir, connectionMode+".log")
	if e = os.MkdirAll(logDir, 0700); e == nil {
		// Retain the preceding attempt as well when a user immediately retries.
		e = os.Rename(logPath, logPath+".previous")
		if e == nil || os.IsNotExist(e) {
			var file *os.File
			file, e = os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
			if e == nil {
				sessionLog.SetOutput(file)
				defer func() {
					sessionLog.Printf("session ended: %v", result)
					sessionLog.SetOutput(io.Discard)
					file.Close()
				}()
			}
		}
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, "Cannot open session log:", e)
	}
	sessionLog.Printf("version=%s mode=%s requested_display=%s", release.Tag(), connectionMode, mode)
	if mode == "connect" {
		preference, err := hdmiResolution(hostDir)
		if err != nil {
			return err
		}
		mode = displayProfile("/sys/class/drm", preference == "1080p")
		sessionLog.Printf("selected display=%s", mode)
	}
	if _, _, e = wire.Size(mode); e != nil && mode != "hdmi1080" {
		return e
	}
	if target == "" {
		history, err := store.List()
		if err != nil {
			return err
		}
		for i, name := range history {
			fmt.Printf("[%d] %s\n", i+1, name)
		}
		target, err = prompt(reader, "PC IP or DNS name (or saved number): ")
		if err != nil {
			return err
		}
		for i, ip := range history {
			if target == fmt.Sprint(i+1) {
				target = ip
				break
			}
		}
	}
	node, e := lan.ParseTarget(target)
	if e != nil {
		return e
	}
	endpoint, local, e := node.Route(context.Background())
	if e != nil {
		return e
	}
	sessionLog.Printf("connecting from %s to %s display=%s", local, endpoint, mode)
	profile := mode
	if args[0] == "connect" || mode == "hdmi1080" {
		profile = "hdmi"
	}
	ask := func(changed bool) (string, error) {
		if changed {
			fmt.Println("Device identity or pairing changed.")
		}
		return menuLine(reader, "Current connection code: ", true)
	}
	conn, e := pc.OpenLogin(context.Background(), node, endpoint, local, store, wire.Login{Client: wire.ZeroClient, Profile: profile, HDMI1080: mode == "hdmi1080", H264: mode == "hdmi1080" && canDecodeH264()}, ask, func(string) { fmt.Println("Connecting to the desktop...") })
	if e != nil {
		return e
	}
	inbound, status := conn.Reader, conn.Status
	defer conn.Close()
	if previous.Host != "" && previous != node {
		// The new endpoint has now authenticated and has its own saved credentials.
		if err := store.Forget(previous); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("new address saved; cannot remove previous address: %w", err)
		}
	}
	sessionLog.Printf("login accepted desktop=%dx%d h264=%t", status.Width, status.Height, status.H264)
	auto := args[0] == "connect"
	stream := mode
	if auto && mode != "hdmi1080" {
		stream = "hdmi"
	}
	conn.SetDeadline(time.Time{})
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGHUP, os.Interrupt)
	defer cancel()
	physical := status.Keypad && physicalForeground()
	if physical {
		fmt.Println("Fn mouse keys.")
	} else {
		fmt.Println("Ctrl+P pointer: WASD, Space click, G drag, R right click. Ctrl+] exits.")
	}
	fmt.Println("Ctrl+C/End control")
	oldTerm, e := term.MakeRaw(0)
	if e != nil {
		return e
	}
	defer term.Restore(0, oldTerm)
	inputDone := make(chan error, 1)
	go func() {
		if physical {
			inputDone <- boardControl(ctx, exe, conn, status)
		} else {
			inputDone <- control(reader, conn, status)
		}
	}()
	videoDone := make(chan error, 1)
	go func() {
		videoDone <- playVideo(ctx, inbound, filepath.Join(filepath.Dir(exe), "cpz-display"), mode, stream, auto, status)
	}()
	select {
	case e = <-inputDone:
		if e == nil {
			e = wire.Send(conn, wire.Input{Type: "disconnect"})
		}
	case e = <-videoDone:
		cancel()
		conn.Close()
		if physical {
			<-inputDone
		}
		if e == io.EOF {
			return errors.New("PC ended the video stream")
		}
		return e
	case <-ctx.Done():
		e = ctx.Err()
	}
	conn.Close()
	cancel()
	<-videoDone
	return e
}
func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(release.Tag())
		return
	}
	if e := run(); e != nil {
		if errors.Is(e, errMenuBack) {
			os.Exit(menuBackExit)
		}
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
