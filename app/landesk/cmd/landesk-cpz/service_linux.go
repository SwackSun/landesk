package main

import (
	"bufio"
	"context"
	"cpz.local/landesk/internal/wire"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"cpz.local/landesk/internal/identity"
	"golang.org/x/sys/unix"
)

const runtimeDir = "/run/cpz-control"
const serviceSocket = runtimeDir + "/service.sock"
const autoStart = hostDir + "/autostart"
const bootService = "/etc/init.d/S85landesk"

func exclusive(name string) (*os.File, error) {
	if err := os.MkdirAll(runtimeDir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(runtimeDir, name), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
func enabled() bool {
	_, err := os.Stat(autoStart)
	return err == nil && bootAvailable()
}

func bootAvailable() bool {
	info, err := os.Stat(bootService)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0
}

func runService() error {
	lock, err := exclusive("service.lock")
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	cert, fp, err := identity.CertificateAt(hostDir)
	if err != nil {
		return err
	}
	if _, err = identity.PairCode(hostDir, false); err != nil {
		return err
	}
	if _, err = os.Stat("/dev/uinput"); os.IsNotExist(err) {
		if err = exec.Command("/sbin/modprobe", "uinput").Run(); err != nil {
			return fmt.Errorf("load uinput: %w", err)
		}
	}
	if err = os.Remove(serviceSocket); err != nil && !os.IsNotExist(err) {
		return err
	}
	control, err := net.Listen("unix", serviceSocket)
	if err != nil {
		return err
	}
	defer control.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	h := boardHost{pin: fp, tls: &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{wire.PairLinux}, ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13},
		slots: make(chan struct{}, 8), listeners: make(map[netip.Addr]net.Listener)}
	h.bind(ctx)
	attached := make(chan struct{}, 1)

	go func() {
		for {
			conn, err := control.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(3 * time.Second))
				r := bufio.NewReader(conn)
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				switch strings.TrimSpace(line) {
				case "attach":
					select {
					case attached <- struct{}{}:
					default:
					}
					fmt.Fprintln(conn, h.addresses())
					conn.SetDeadline(time.Time{})
					// The open connection is the foreground lease. Terminal closure
					// also ends temporary sharing, including after a launcher crash.
					io.Copy(io.Discard, r)
					if !enabled() {
						cancel()
					}
				case "status":
					fmt.Fprintln(conn, h.addresses())
				case "stop":
					fmt.Fprintln(conn, "stopping")
					cancel()
				}
			}()
		}
	}()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-attached:
			timer.Stop()
		case <-timer.C:
			if !enabled() {
				cancel()
			}
		case <-ticker.C:
			h.bind(ctx)
		}
	}
	h.mu.Lock()
	for _, ln := range h.listeners {
		ln.Close()
	}
	h.mu.Unlock()
	h.workers.Wait()
	return nil
}

func localCommand(command string) (net.Conn, *bufio.Reader, error) {
	c, err := net.DialTimeout("unix", serviceSocket, time.Second)
	if err != nil {
		return nil, nil, err
	}
	c.SetDeadline(time.Now().Add(8 * time.Second))
	if _, err = fmt.Fprintln(c, command); err != nil {
		c.Close()
		return nil, nil, err
	}
	return c, bufio.NewReader(c), nil
}

func stopService() error {
	c, r, err := localCommand("stop")
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return nil
	}
	if err != nil {
		return err
	}
	defer c.Close()
	s, err := r.ReadString('\n')
	if err != nil {
		return err
	}
	if s != "stopping\n" {
		return errors.New("unexpected service response")
	}
	for i := 0; i < 100; i++ {
		lock, err := exclusive("service.lock")
		if err == nil {
			lock.Close()
			return nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("service shutdown timed out")
}

func attachService() (net.Conn, *bufio.Reader, error) {
	c, r, err := localCommand("attach")
	if err == nil {
		return c, r, nil
	}
	if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED) {
		return nil, nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.Command(exe, "--serve")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Never keep the launcher's terminal open in background mode.
	log, err := os.OpenFile(runtimeDir+"/service.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return nil, nil, err
	}
	cmd.Stderr = log
	err = cmd.Start()
	log.Close()
	if err != nil {
		return nil, nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for i := 0; i < 100; i++ {
		c, r, err = localCommand("attach")
		if err == nil {
			return c, r, nil
		}
		select {
		case err = <-done:
			if err != nil {
				return nil, nil, fmt.Errorf("service failed; see %s/service.log: %w", runtimeDir, err)
			}
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil, nil, errors.New("service startup timed out")
}

// Read Ctrl+C as a menu exit so the normal terminal cleanup runs.
func menuChoice(r *bufio.Reader, ips, pass string, selected *int) (string, string, error) {
	boot := "off"
	toggle := "Enable autostart"
	if !bootAvailable() {
		boot, toggle = "n/a", "Autostart unavailable"
	} else if enabled() {
		boot, toggle = "on", "Disable autostart"
	}
	resolution, err := hdmiResolution(hostDir)
	if err != nil {
		return "", ips, err
	}
	labels := []string{"Connect to PC", toggle, "Fn mouse settings", "HDMI resolution: " + resolution, "Refresh code", "Stop sharing and disable boot", "Exit menu"}
	shortcuts := "cakhrsq"
	fd := int(os.Stdin.Fd())
	original, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return "", ips, err
	}
	term := *original
	term.Lflag &^= unix.ICANON | unix.ECHO | unix.ISIG
	term.Cc[unix.VMIN], term.Cc[unix.VTIME] = 1, 0
	if err = unix.IoctlSetTermios(fd, unix.TCSETS, &term); err != nil {
		return "", ips, err
	}
	defer unix.IoctlSetTermios(fd, unix.TCSETS, original)
	draw := func() {
		fmt.Printf("\033[Hlandesk-cpz   Sharing ON   Boot %s\033[K\nIP: %s\033[K\nCode: %s\033[K\n", boot, strings.TrimSpace(ips), pass)
		for i, label := range labels {
			marker := "  "
			if i == *selected {
				marker = "> "
			}
			fmt.Printf("%s[%c] %s\033[K\n", marker, strings.ToUpper(shortcuts)[i], label)
		}
		fmt.Print("F up  X down  Enter select  Esc back\033[J")
	}
	draw()
	for {
		ready, err := inputReady(r, 2000)
		if err != nil {
			return "", ips, err
		}
		if !ready {
			c, rr, err := localCommand("status")
			if err != nil {
				return "", ips, err
			}
			current, err := rr.ReadString('\n')
			c.Close()
			if err != nil {
				return "", ips, err
			}
			currentCode, err := identity.PairCode(hostDir, false)
			if err != nil {
				return "", ips, err
			}
			if current != ips || currentCode != pass {
				pass = currentCode
				ips = current
				draw()
			}
			continue
		}
		k, err := menuKey(r)
		if err != nil {
			return "", ips, err
		}
		switch k {
		case keyUp, 'f', 'F':
			*selected = (*selected + len(labels) - 1) % len(labels)
			draw()
		case keyDown, 'x', 'X':
			*selected = (*selected + 1) % len(labels)
			draw()
		case 3, 27:
			return "q", ips, nil
		case '\n', '\r':
			return shortcuts[*selected : *selected+1], ips, nil
		default:
			if action := strings.ToLower(string(k)); strings.Contains(shortcuts, action) {
				return action, ips, nil
			}
		}
	}
}

func hostMenu(r *bufio.Reader) error {
	menu, err := exclusive("menu.lock")
	if errors.Is(err, unix.EWOULDBLOCK) {
		return errors.New("landesk-cpz menu is already open")
	}
	if err != nil {
		return err
	}
	defer menu.Close()
	lease, reply, err := attachService()
	if err != nil {
		return err
	}
	defer lease.Close()
	ips, err := reply.ReadString('\n')
	if err != nil {
		return err
	}
	lease.SetDeadline(time.Time{})
	// The alternate screen keeps credentials out of normal terminal scrollback.
	fmt.Print("\033[?1049h\033[0m\033[r\033[2J\033[H")
	defer fmt.Print("\033[2J\033[H\033[?1049l")
	selected := 0
	for {
		pass, err := identity.PairCode(hostDir, false)
		if err != nil {
			return err
		}
		var action string
		action, ips, err = menuChoice(r, ips, pass, &selected)
		if err != nil {
			return err
		}
		switch strings.ToLower(action) {
		case "h":
			value, err := hdmiResolution(hostDir)
			if err != nil {
				return err
			}
			if value == "720p" {
				value = "1080p"
			} else {
				value = "720p"
			}
			if err = os.WriteFile(filepath.Join(hostDir, "hdmi-resolution"), []byte(value+"\n"), 0600); err != nil {
				return err
			}
		case "k":
			if err = settings(r); err != nil {
				return err
			}
		case "a":
			if !bootAvailable() {
				fmt.Print("\033[2J\033[HAutostart unavailable\nSystem boot service is not installed.\n")
				if _, err = prompt(r, "Enter/Esc back: "); err != nil && !errors.Is(err, errMenuBack) {
					return err
				}
				continue
			}
			if enabled() {
				if err = os.Remove(autoStart); err != nil {
					return err
				}
				continue
			}
			if err = os.WriteFile(autoStart, []byte("enabled\n"), 0600); err != nil {
				return err
			}
		case "s":
			if err = os.Remove(autoStart); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return stopService()
		case "q":
			if !enabled() {
				return stopService()
			}
			return nil
		case "r":
			if _, err = identity.PairCode(hostDir, true); err != nil {
				return err
			}
		case "c":
			fmt.Print("\033[2J\033[H")
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			client := exec.Command(exe, "connect")
			client.Stdin, client.Stdout, client.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err = client.Run(); err != nil {
				fmt.Println(err)
				if _, err = prompt(r, "Enter/Esc back: "); err != nil && !errors.Is(err, errMenuBack) {
					return err
				}
			}
		}
	}
}
