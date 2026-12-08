// cpz-host serves one attended Zero session against the local RustDesk desktop.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"cpz.local/landesk/internal/desktop"
	"cpz.local/landesk/internal/identity"
	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/nodes"
	"cpz.local/landesk/internal/pc"
	"cpz.local/landesk/internal/rustdesk"
	"cpz.local/landesk/internal/wire"
)

func serve(ctx context.Context, conn *tls.Conn, backendPort, dir, localPin string, graphical bool, rotated func()) error {
	in := bufio.NewReader(conn)
	ip := conn.RemoteAddr().(*net.TCPAddr).IP.String()
	pair, err := identity.PairHost(conn, in, filepath.Dir(dir), ip, localPin, rotated)
	if err != nil {
		return err
	}
	if err = nodes.Store(dir).RememberController(lan.Target{Host: ip, Port: lan.Port}, pair.Controller); err != nil {
		return err
	}
	var login wire.Login
	if e := wire.Read(in, &login); e != nil {
		return e
	}
	w, h, e := wire.Size(login.Profile)
	if e != nil {
		return e
	}
	backend, e := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", backendPort), 4*time.Second)
	if e != nil {
		wire.Send(conn, wire.Status{Error: "Open RustDesk on the PC and enable direct IP access"})
		return e
	}
	rd := &rustdesk.Session{Conn: backend}
	defer rd.Close()
	stopBackend := context.AfterFunc(ctx, func() { backend.Close() })
	defer stopBackend()
	e = rd.RequestLinuxApproval(ip)
	if e != nil {
		wire.Send(conn, wire.Status{Error: e.Error()})
		return e
	}
	fmt.Printf("Connected. Desktop %dx%d, stream %dx%d. Close this window to disconnect.\n", rd.Desktop.W, rd.Desktop.H, w, h)
	if !identity.Trusted(filepath.Dir(dir), ip, pair) {
		wire.Send(conn, wire.Status{Error: "Device pairing revoked"})
		return errors.New("device pairing revoked")
	}
	peer := login.Peer
	if peer.System == "" && login.Client == wire.ZeroClient {
		peer.System = "CardputerZero"
	}
	done, err := pc.Start(dir, ip, ip, "in", peer)
	if err != nil {
		return err
	}
	defer func() {
		if err := done(); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}()
	if graphical {
		event("connected", ip)
	}
	return desktop.Forward(ctx, conn, in, rd, w, h, nil)
}

var version = "development"

func run() error {
	graphical := len(os.Args) > 1 && os.Args[1] == "--pc-host"
	if graphical {
		os.Args = append(os.Args[:1], os.Args[2:]...)
	} else if handled, err := pcCommand(); handled {
		return err
	}
	ctx := context.Background()
	if graphical {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
	}

	name := filepath.Base(os.Args[0])
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(name, version)
		return nil
	}
	keyboard := bufio.NewReader(os.Stdin)
	ifaces, e := lan.Interfaces()
	if e != nil {
		return e
	}
	if len(ifaces) == 0 {
		return errors.New("no private IPv4 interface")
	}
	fmt.Print("Local LAN interfaces:")
	for _, p := range ifaces {
		fmt.Print(" ", p)
	}
	fmt.Println()
	var ip string
	backendPort := "32108"
	if len(os.Args) == 3 {
		n, err := strconv.ParseUint(os.Args[2], 10, 16)
		if err != nil || n == 0 {
			return errors.New("invalid local RustDesk port")
		}
		backendPort = strconv.FormatUint(n, 10)
	}
	if len(os.Args) == 2 || len(os.Args) == 3 {
		ip = os.Args[1]
	} else if len(os.Args) == 1 {
		fmt.Print("PC LAN IPv4: ")
		s, e := keyboard.ReadString('\n')
		if e != nil {
			return e
		}
		ip = strings.TrimSpace(s)
	} else {
		return fmt.Errorf("usage: %s [local IPv4[:port] [local RustDesk port]]", name)
	}
	endpoint, e := lan.Endpoint(ip)
	if e != nil {
		return e
	}
	addr := endpoint.Addr()
	found := false
	for _, p := range ifaces {
		if p.Addr() == addr {
			found = true
		}
	}
	if !found {
		return errors.New("select an address listed above")
	}
	cert, fp, e := identity.Certificate("cpz-lan-host")
	if e != nil {
		return e
	}
	l, e := net.Listen("tcp4", endpoint.String())
	if e != nil {
		return e
	}
	defer l.Close()
	stopListener := context.AfterFunc(ctx, func() { l.Close() })
	defer stopListener()
	dir, e := pc.Directory()
	if e != nil {
		return e
	}
	showCode := func() {
		code, err := identity.PairCode(filepath.Dir(dir), false)
		if err != nil {
			return
		}
		if graphical {
			event("code", code)
		} else {
			fmt.Println("Connection code:", code)
		}
	}
	showCode()
	protocol := wire.PairLinux
	if runtime.GOOS == "windows" {
		protocol = wire.PairLite
	}
	for {
		if graphical {
			event("listening", endpoint.String())
		} else {
			fmt.Println("Waiting on", l.Addr())
		}
		c, e := l.Accept()
		if e != nil {
			return e
		}
		peer := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		if !lan.Allowed(addr, peer) {
			c.Close()
			continue
		}
		c.SetDeadline(time.Now().Add(10 * time.Second))
		t := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{protocol}, ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13})
		if e = t.Handshake(); e != nil {
			c.Close()
			continue
		}
		t.SetDeadline(time.Now().Add(2 * time.Minute))
		stopConn := context.AfterFunc(ctx, func() { t.Close() })
		e = serve(ctx, t, backendPort, dir, fp, graphical, showCode)
		stopConn()
		t.Close()
		if ctx.Err() != nil {
			return nil
		}
		if e != nil && !errors.Is(e, io.EOF) {
			if graphical {
				event("status", e.Error())
			} else {
				fmt.Fprintln(os.Stderr, e)
			}
		}

	}
}
func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, "Session ended:", e)
		if errors.Is(e, pc.ErrSavedPassword) {
			os.Exit(3) // The desktop UI can request a replacement for a saved credential.
		}
		os.Exit(1)
	}
}
