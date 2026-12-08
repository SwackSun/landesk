package wire

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

func TestFramedAndLegacyHandshake(t *testing.T) {
	for _, caps := range []uint32{0, ClipText} {
		a, b := net.Pipe()
		a.SetDeadline(time.Now().Add(3 * time.Second))
		b.SetDeadline(time.Now().Add(3 * time.Second))
		payload := bytes.Repeat([]byte("VP80"), MaxFrame)
		done := make(chan error, 1)
		go func() {
			defer a.Close()
			in := bufio.NewReader(a)
			var login Login
			if e := Read(in, &login); e != nil {
				done <- e
				return
			}
			agreed := login.Clipboard & ClipText
			if e := Send(a, Status{Width: 1920, Height: 1080, Clipboard: agreed}); e != nil {
				done <- e
				return
			}
			var out io.Writer = a
			if agreed != 0 {
				f := &Framed{Conn: a, Source: in}
				if e := f.Packet(ClipState, []byte("state")); e != nil {
					done <- e
					return
				}
				out = f
			}
			_, e := out.Write(payload)
			done <- e
		}()
		if err := Send(b, Login{Profile: "hdmi", Clipboard: caps}); err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(b)
		var s Status
		if err := Read(r, &s); err != nil || s.Clipboard != caps {
			t.Fatal(s, err)
		}
		var stream io.Reader = r
		called := false
		if caps != 0 {
			stream = &Framed{Conn: b, Source: r, Control: func(kind byte, p []byte) error {
				called = kind == ClipState && string(p) == "state"
				return nil
			}}
		}
		data, err := io.ReadAll(stream)
		b.Close()
		if err != nil || !bytes.Equal(data, payload) || called != (caps != 0) {
			t.Fatal("mixed stream", err)
		}
		if e := <-done; e != nil {
			t.Fatal(e)
		}
	}
}

func TestClipboardAfterIdleInput(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	a.SetWriteDeadline(time.Now().Add(-time.Second))
	b.SetReadDeadline(time.Now().Add(time.Second))
	done := make(chan error, 1)
	go func() { done <- (&Framed{Conn: a}).Packet(ClipState, []byte{1}) }()
	var packet [6]byte
	if _, err := io.ReadFull(b, packet[:]); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil || packet != [6]byte{ClipState, 0, 0, 0, 1, 1} {
		t.Fatal(packet, err)
	}
}
