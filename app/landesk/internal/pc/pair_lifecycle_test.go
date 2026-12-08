package pc

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"cpz.local/landesk/internal/identity"
	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/nodes"
	"cpz.local/landesk/internal/wire"
)

func TestPairingLifecycle(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("AppData", config)
	dir := t.TempDir()
	store := nodes.Store(t.TempDir())
	hostDir := t.TempDir()
	host, hostPin, err := identity.CertificateAt(hostDir)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	endpoint := l.Addr().(*net.TCPAddr).AddrPort()
	target := lan.Target{Host: "test.local", Port: endpoint.Port()}
	local := netip.MustParseAddr("127.0.0.1")
	code := func() string {
		v, e := identity.PairCode(dir, false)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	run := func(protocol string, ask func(bool) (string, error), want bool) {
		t.Helper()
		done := make(chan error, 1)
		go func() {
			raw, e := l.Accept()
			if e != nil {
				done <- e
				return
			}
			defer raw.Close()
			s := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{host}, ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13, NextProtos: []string{protocol}})
			s.SetDeadline(time.Now().Add(12 * time.Second))
			if e = s.Handshake(); e != nil {
				done <- e
				return
			}
			r := bufio.NewReader(s)
			if protocol != wire.PairLinux {
				var msg wire.Login
				e = wire.Read(r, &msg)
				if e == nil {
					e = errors.New("legacy host received a login")
				}
				done <- e
				return
			}
			_, e = identity.PairHost(s, r, dir, local.String(), hostPin, nil)
			if e == nil {
				var login wire.Login
				e = wire.Read(r, &login)
				if e == nil && login.Password != "" {
					e = errors.New("wire login contained password")
				}
				if e == nil {
					e = wire.Send(s, wire.Status{Width: 640, Height: 360})
				}
			}
			done <- e
		}()
		link, e := OpenLogin(context.Background(), target, endpoint, local, store, wire.Login{Profile: "hdmi"}, ask, func(string) {})
		if link != nil {
			link.Close()
		}
		se := <-done
		if (e == nil) != want || (se == nil) != want || se != nil && se.Error() == "legacy host received a login" {
			t.Fatalf("wanted success=%v, client=%v host=%v", want, e, se)
		}
	}
	never := func(bool) (string, error) { t.Error("unexpected code prompt"); return "", errors.New("prompt") }
	input := func(value string, changed bool) func(bool) (string, error) {
		return func(observed bool) (string, error) {
			if observed != changed {
				t.Errorf("changed=%v want=%v", observed, changed)
			}
			return value, nil
		}
	}
	first := code()
	run(wire.LinuxDesktop, never, false)
	run(wire.PairLinux, input(first, false), true)
	if code() == first {
		t.Fatal("code reused")
	}
	rec, e := store.Load(target)
	if e != nil || !rec.Paired || rec.Pin != hostPin || len(rec.Secret)+len(rec.UACSecret) != 0 {
		t.Fatal("outbound grant missing or retains password")
	}
	run(wire.PairLinux, never, true)
	renewed, matched, e := identity.CertificateAt(hostDir)
	if e != nil || matched != hostPin {
		t.Fatal("certificate renewal")
	}
	host = renewed
	run(wire.PairLinux, never, true)
	refreshed, e := identity.PairCode(dir, true)
	if e != nil {
		t.Fatal(e)
	}
	run(wire.PairLinux, never, true)
	oldPin := hostPin
	host, hostPin, e = identity.CertificateAt(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	run(wire.LinuxDesktop, never, false)
	run(wire.PairLinux, input(first, true), false)
	run(wire.PairLinux, func(bool) (string, error) { return "", context.Canceled }, false)
	rec, e = store.Load(target)
	if e != nil || rec.Pin != oldPin || code() != refreshed {
		t.Fatal("failed pairing changed trusted identity or code")
	}
	run(wire.PairLinux, input(refreshed, true), true)
	run(wire.PairLinux, never, true)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AppData", t.TempDir())
	run(wire.PairLinux, input(first, true), false)
	run(wire.PairLinux, input(code(), true), true)
	_, clientPin, e := identity.ZeroControllerCertificate()
	if e != nil {
		t.Fatal(e)
	}
	hostEntries := nodes.Store(t.TempDir())
	if e = hostEntries.RememberController(target, clientPin); e != nil {
		t.Fatal(e)
	}
	if e = identity.Unbind(dir, hostEntries, target); e != nil {
		t.Fatal(e)
	}
	run(wire.PairLinux, input(first, true), false)
	run(wire.PairLinux, input(code(), true), true)
	if e = store.Forget(target); e != nil {
		t.Fatal(e)
	}
	run(wire.PairLinux, input(code(), false), true)
}

func TestPairingConcurrentFirstUse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	var group sync.WaitGroup
	out := make(chan string, 12)
	for i := 0; i < 12; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			c, e := identity.PairCode(dir, false)
			if e != nil {
				t.Error(e)
			}
			out <- c
		}()
	}
	group.Wait()
	close(out)
	first := ""
	for c := range out {
		if first != "" && first != c {
			t.Fatal("different initial codes")
		}
		first = c
	}
	if _, e := os.Stat(filepath.Join(dir, "pairing-v2.json")); e != nil {
		t.Fatal(e)
	}
}
