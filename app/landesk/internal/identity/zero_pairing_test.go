package identity

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"sync"
	"testing"
	"time"
)

func TestZeroPairing(t *testing.T) {
	dir := t.TempDir()
	host, _, err := CertificateAt(dir)
	if err != nil {
		t.Fatal(err)
	}
	controller := func() (tls.Certificate, string) {
		c, pin, err := certificateAt(t.TempDir(), x509.ExtKeyUsageClientAuth)
		if err != nil {
			t.Fatal(err)
		}
		return c, pin
	}
	paired, pin := controller()
	stranger, otherPin := controller()
	state := func(certs ...tls.Certificate) tls.ConnectionState {
		left, right := net.Pipe()
		defer left.Close()
		defer right.Close()
		left.SetDeadline(time.Now().Add(5 * time.Second))
		right.SetDeadline(time.Now().Add(5 * time.Second))
		server := tls.Server(left, &tls.Config{Certificates: []tls.Certificate{host},
			MinVersion: tls.VersionTLS13, ClientAuth: tls.RequestClientCert})
		client := tls.Client(right, &tls.Config{MinVersion: tls.VersionTLS13,
			Certificates: certs, InsecureSkipVerify: true}) // Isolated in-memory test host.
		done := make(chan error, 1)
		go func() { done <- client.Handshake() }()
		if err := server.Handshake(); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		return server.ConnectionState()
	}
	authorized, unknown, legacy := state(paired), state(stranger), state()
	if got, e := PeerPin(authorized); e != nil || got != pin {
		t.Fatal("controller identity mismatch", e)
	}
	if got, e := PeerPin(unknown); e != nil || got != otherPin {
		t.Fatal("distinct controller identity mismatch", e)
	}
	if _, e := PeerPin(legacy); e == nil {
		t.Fatal("accepted missing client certificate")
	}
}

func TestOneUseGrantCommit(t *testing.T) {
	dir := t.TempDir()
	code, e := PairCode(dir, false)
	if e != nil {
		t.Fatal(e)
	}
	pair := Grant{"host", "controller"}
	success := make(chan bool, 2)
	var g sync.WaitGroup
	for i := 0; i < 2; i++ {
		g.Add(1)
		go func() { defer g.Done(); success <- grant(dir, "ip", pair, code) == nil }()
	}
	g.Wait()
	close(success)
	count := 0
	for ok := range success {
		if ok {
			count++
		}
	}
	if count != 1 {
		t.Fatal(count)
	}
	if valid, e := resume(dir, "new ip", pair); e != nil || !valid || Trusted(dir, "ip", pair) {
		t.Fatal("DHCP resume failed", e)
	}
	if Trusted(dir, "new ip", Grant{"new host", "controller"}) {
		t.Fatal("host replacement kept grant")
	}
	code, e = PairCode(dir, false)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = PairCode(dir, true); e != nil {
		t.Fatal(e)
	}
	if grant(dir, "ip", pair, code) == nil {
		t.Fatal("concurrently refreshed code accepted")
	}
	for i := 0; i < 8; i++ {
		if _, e = reserveCode(dir); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = reserveCode(dir); e == nil {
		t.Fatal("aborted online guesses were not limited")
	}
}
