package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"cpz.local/landesk/internal/identity"
	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/nodes"
	"cpz.local/landesk/internal/wire"
)

const hostDir = "/etc/cpz-control"

type boardHost struct {
	tls         *tls.Config
	pin         string
	controller  sync.Mutex
	slots       chan struct{}
	workers     sync.WaitGroup
	mu          sync.Mutex
	listeners   map[netip.Addr]net.Listener
	listenError string
}

func (h *boardHost) addresses() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var ips []string
	for ip := range h.listeners {
		ips = append(ips, ip.String())
	}
	if len(ips) == 0 {
		if h.listenError != "" {
			return h.listenError
		}
		return "waiting for LAN"
	}
	sort.Strings(ips)
	return strings.Join(ips, ", ")
}

// Refresh exact interface bindings as Wi-Fi comes and goes, including after boot.
func (h *boardHost) bind(ctx context.Context) {
	prefixes, err := lan.Interfaces()
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		h.listenError = err.Error()
		return
	}
	h.listenError = ""
	current := map[netip.Addr]bool{}
	for _, p := range prefixes {
		ip := p.Addr()
		current[ip] = true
		if h.listeners[ip] != nil {
			continue
		}
		ln, err := net.Listen("tcp4", netip.AddrPortFrom(ip, lan.Port).String())
		if err != nil {
			h.listenError = err.Error()
			continue
		}
		h.listeners[ip] = ln
		h.workers.Add(1)
		go h.accept(ctx, ln, ip)
	}
	for ip, ln := range h.listeners {
		if !current[ip] {
			ln.Close()
			delete(h.listeners, ip)
		}
	}
}

func (h *boardHost) accept(ctx context.Context, ln net.Listener, local netip.Addr) {
	defer h.workers.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		peer := conn.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		if !lan.Allowed(local, peer) {
			conn.Close()
			continue
		}
		select {
		case h.slots <- struct{}{}:
			h.workers.Add(1)
			go func() {
				defer h.workers.Done()
				defer func() { <-h.slots }()
				defer conn.Close()
				stop := context.AfterFunc(ctx, func() { conn.Close() })
				defer stop()
				h.session(ctx, tls.Server(conn, h.tls), local, peer)
			}()
		default:
			conn.Close()
		}
	}
}

// Linux mirrors the uinput registration notices to the physical console,
// outside tmux. Keep them in dmesg while the helper creates its two devices.
func quietInputRegistration() func() {
	const path = "/proc/sys/kernel/printk"
	level := func() int {
		data, err := os.ReadFile(path)
		if fields := strings.Fields(string(data)); err == nil && len(fields) > 0 {
			n, _ := strconv.Atoi(fields[0])
			return n
		}
		return 0
	}
	const info = 6
	previous := level()
	if previous <= info || os.WriteFile(path, []byte("6"), 0) != nil {
		return func() {}
	}
	restore := sync.OnceFunc(func() {
		if level() == info {
			_ = os.WriteFile(path, []byte(strconv.Itoa(previous)), 0)
		}
	})
	timer := time.AfterFunc(2*time.Second, restore)
	return func() { timer.Stop(); restore() }
}

func (h *boardHost) session(ctx context.Context, s *tls.Conn, local, peer netip.Addr) {
	s.SetDeadline(time.Now().Add(10 * time.Second))
	if s.HandshakeContext(ctx) != nil {
		return
	}
	s.SetDeadline(time.Now().Add(2 * time.Minute))
	r := bufio.NewReader(s)
	pair, err := identity.PairHost(s, r, hostDir, peer.String(), h.pin, nil)
	if err != nil {
		return
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return
	}
	dir := filepath.Join(config, "cpz-control", "devices")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return
	}
	if err = nodes.Store(dir).RememberController(lan.Target{Host: peer.String(), Port: lan.Port}, pair.Controller); err != nil {
		return
	}
	var login wire.Login
	if wire.Read(r, &login) != nil {
		return
	}
	if _, _, err := wire.Size(login.Profile); err != nil || !identity.Trusted(hostDir, peer.String(), pair) {
		wire.Send(s, wire.Status{Error: "Invalid password or display profile"})
		return
	}
	if !h.controller.TryLock() {
		wire.Send(s, wire.Status{Error: "Zero is already being controlled"})
		return
	}
	defer h.controller.Unlock()
	if !lan.Allowed(local, peer) {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.CommandContext(ctx, filepath.Join(filepath.Dir(exe), "cpz-desktop"), login.Profile)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	input, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	defer output.Close()
	restoreConsole := quietInputRegistration()
	if err = cmd.Start(); err != nil {
		restoreConsole()
		wire.Send(s, wire.Status{Error: "Could not start Zero display helper"})
		return
	}
	defer func() { cancel(); cmd.Wait() }()
	video := bufio.NewReader(output)
	var d wire.Status
	err = wire.Read(video, &d)
	restoreConsole()
	if err != nil || d.Width <= 0 || d.Height <= 0 {
		wire.Send(s, wire.Status{Error: "Zero framebuffer or keyboard unavailable"})
		return
	}
	if wire.Send(s, d) != nil {
		return
	}
	s.SetDeadline(time.Time{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		for {
			var ev wire.Input
			if wire.Read(r, &ev) != nil || boardInput(input, ev, d) != nil {
				return
			}
		}
	}()
	defer func() { s.NetConn().Close(); input.Close(); <-done }()
	buf := make([]byte, 32<<10)
	for {
		n, err := video.Read(buf)
		if n > 0 {
			s.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, e := s.Write(buf[:n]); e != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

var specialKeys = map[int]int{2: 8, 8: 27, 22: 37, 28: 39, 32: 38, 6: 40, 27: 13, 31: 9}

func boardInput(w io.Writer, ev wire.Input, d wire.Status) error {
	switch ev.Type {
	case "disconnect":
		return io.EOF
	case "mouse":
		if ev.Mask == 3 {
			if ev.Y != 1 && ev.Y != -1 {
				break
			}
		} else {
			switch ev.Mask {
			case 0, 9, 10, 17, 18:
			default:
				return errors.New("invalid mouse button")
			}
			if ev.X < 0 || ev.X >= d.Width || ev.Y < 0 || ev.Y >= d.Height {
				break
			}
		}
		_, err := fmt.Fprintf(w, "M %d %d %d\n", ev.Mask, ev.X, ev.Y)
		return err
	case "vkey":
		if ev.Key < 1 || ev.Key > 254 || (ev.Mask != 0 && ev.Mask != 1) {
			break
		}
		_, err := fmt.Fprintf(w, "K %d %d 0\n", ev.Key, ev.Mask)
		return err
	case "key":
		if key, ok := specialKeys[ev.Key]; ok {
			_, err := fmt.Fprintf(w, "K %d 1 0\nK %d 0 0\n", key, key)
			return err
		}
	case "text":
		if len(ev.Text) > 128 {
			break
		}
		// Linux console uses the device keyboard layout. Map printable US ASCII.
		const plain = "abcdefghijklmnopqrstuvwxyz0123456789 `-=[]\\;',./"
		const shifted = "ABCDEFGHIJKLMNOPQRSTUVWXYZ)!@#$%^&*( ~_+{}|:\"<>?"
		keys := []byte("ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 ")
		keys = append(keys, 192, 189, 187, 219, 221, 220, 186, 222, 188, 190, 191)
		for _, ch := range ev.Text {
			i := strings.IndexRune(plain, ch)
			shift := i < 0
			if shift {
				i = strings.IndexRune(shifted, ch)
			}
			if i < 0 {
				continue
			}
			var seq strings.Builder
			if shift {
				seq.WriteString("K 16 1 0\n")
			}
			fmt.Fprintf(&seq, "K %d 1 0\nK %d 0 0\n", keys[i], keys[i])
			if shift {
				seq.WriteString("K 16 0 0\n")
			}
			if _, err := io.WriteString(w, seq.String()); err != nil {
				return err
			}
		}
		return nil
	}
	return errors.New("invalid input")
}
