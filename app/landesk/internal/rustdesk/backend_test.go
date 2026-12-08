package rustdesk

import (
	"bytes"
	"crypto/sha256"
	"image"
	"net"
	"testing"
	"time"

	"cpz.local/landesk/internal/wire"
	"github.com/klauspost/compress/zstd"
	pb "google.golang.org/protobuf/encoding/protowire"
)

func TestLANDeskUACUsesPermanentPasswordProof(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	client, backend := Session{Conn: left}, Session{Conn: right}
	result := make(chan error, 1)
	go func() { result <- client.LoginDesktop("192.168.1.20", "example-only", 30) }()
	backend.SetDeadline(time.Now().Add(3 * time.Second))
	if err := backend.send(9, bytesField(bytesField(nil, 1, []byte("salt")), 2, []byte("challenge"))); err != nil {
		t.Fatal(err)
	}
	msg, err := backend.read()
	if err != nil {
		t.Fatal(err)
	}
	login, err := parse(msg.first(7))
	salted := sha256.Sum256([]byte("example-onlysalt"))
	proof := sha256.Sum256(append(salted[:], []byte("challenge")...))
	if err != nil || !bytes.Equal(login.first(2), proof[:]) {
		t.Fatal("missing UAC challenge response", err)
	}
	if err := backend.send(8, bytesField(nil, 1, []byte("Wrong Password"))); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err == nil || !(wire.Status{Error: err.Error()}).PasswordRejected() {
		t.Fatal("failed authentication must return to the credential prompt", err)
	}
}

func TestLANDeskRequiresAttendedApproval(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	client, server := Session{Conn: left}, Session{Conn: right}
	result := make(chan error, 1)
	go func() { result <- client.RequestApproval("192.168.1.20") }()
	server.SetDeadline(time.Now().Add(3 * time.Second))
	if err := server.send(9, bytesField(bytesField(nil, 1, []byte("salt")), 2, []byte("challenge"))); err != nil {
		t.Fatal(err)
	}
	msg, err := server.read()
	if err != nil {
		t.Fatal(err)
	}
	login, err := parse(msg.first(7))
	if err != nil || login.first(2) != nil || string(login.first(5)) != "LAN Desk（含 UAC）· 192.168.1.20" {
		t.Fatal("expected a named consent request without a password proof", err)
	}
	options, err := parse(login.first(6))
	if err != nil || options.num[3] != 2 {
		t.Fatal("cursor shape and position subscription missing")
	}
	if err = server.send(8, bytesField(nil, 1, []byte("No Password Access"))); err != nil {
		t.Fatal(err)
	}
	if err = server.send(5, []byte{8, 1}); err != nil {
		t.Fatal(err)
	}
	if ping, err := server.read(); err != nil || ping.first(5) == nil {
		t.Fatal("session did not wait for approval", err)
	}
	select {
	case <-result:
		t.Fatal("click-only notice completed login")
	default:
	}
	display := number(number(nil, 3, 1280), 4, 720)
	info := bytesField(bytesField(nil, 3, []byte("Windows")), 4, display)
	if err = server.send(8, bytesField(nil, 2, info)); err != nil {
		t.Fatal(err)
	}
	if err = <-result; err != nil || client.ControllerStatus() != (wire.Status{Width: 1280, Height: 720, Keypad: true}) {
		t.Fatal("approved desktop unavailable", err)
	}
	go func() { result <- client.Input(wire.Input{Type: "vkey", Key: 65, Mask: 1}) }()
	msg, err = server.read()
	if err != nil {
		t.Fatal(err)
	}
	key, err := parse(msg.first(15))
	if err != nil || key.num[4] != 65<<16 || key.num[1] != 1 || key.num[9] != 2 {
		t.Fatal("incorrect Windows virtual-key encoding", err)
	}
	if err = <-result; err != nil {
		t.Fatal(err)
	}
}

func TestNonWindowsBackendKeepsTerminalInput(t *testing.T) {
	s := Session{Desktop: Desktop{W: 640, H: 360}}
	if status := s.ControllerStatus(); status != (wire.Status{Width: 640, Height: 360}) {
		t.Fatal("unexpected non-Windows input capabilities", status)
	}
}

func TestNativeCursorShapePositionAndCache(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	a.SetDeadline(time.Now().Add(3 * time.Second))
	b.SetDeadline(time.Now().Add(3 * time.Second))
	client := Session{Conn: a, Desktop: Desktop{X: -100, Y: 10, W: 640, H: 480}}
	server := Session{Conn: b}
	updates := make(chan DesktopUpdate, 8)
	done := make(chan error, 1)
	go func() {
		done <- client.Frames(func(u DesktopUpdate) error { updates <- u; return nil })
	}()
	pixels := []byte{245, 24, 93, 255, 0, 0, 0, 0}
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	compressed := encoder.EncodeAll(pixels, nil)
	encoder.Close()
	shape := number(number(number(number(nil, 1, 78), 2, 2), 4, 2), 5, 1)
	if err := server.send(12, bytesField(shape, 6, compressed)); err != nil {
		t.Fatal(err)
	}
	pos := number(number(nil, 1, pb.EncodeZigZag(-80)), 2, pb.EncodeZigZag(22))
	if err := server.send(13, pos); err != nil {
		t.Fatal(err)
	}
	// CursorId is a varint in the top-level RustDesk message.
	selectID := func(id byte) {
		if _, err := b.Write([]byte{8, 14 << 3, id}); err != nil {
			t.Fatal(err)
		}
	}
	selectID(78)
	selectID(79)
	request, err := server.read()
	if err != nil {
		t.Fatal(err)
	}
	misc, err := parse(request.first(19))
	if err != nil || misc.num[39] != 79 {
		t.Fatal("missing cache request")
	}
	b.Close()
	<-done
	close(updates)
	var got []DesktopUpdate
	for u := range updates {
		got = append(got, u)
	}
	if len(got) != 4 {
		t.Fatalf("expected four cursor events, got %d", len(got))
	}
	cursor := got[0].Cursor
	if cursor == nil || cursor.Rect != image.Rect(-1, 0, 1, 1) || !bytes.Equal(cursor.Pix, pixels) {
		t.Fatal("cursor hotspot or RGBA changed")
	}
	if got[1].Position == nil || *got[1].Position != image.Pt(20, 12) || got[2].Cursor != cursor || !got[3].Cursor.Rect.Empty() {
		t.Fatal("incorrect monitor position or cached cursor")
	}
}

func TestWindowsInvertingCursor(t *testing.T) {
	// The portable image has a 1px outline and its hotspot is (2,1).
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	msg := number(number(number(number(nil, 2, 4), 3, 2), 4, 6), 5, 3)
	msg = bytesField(msg, 6, encoder.EncodeAll(make([]byte, 6*3*4), nil))
	var cache cursorCache
	defer cache.close()
	for _, mask := range [][]byte{nil, {0x30}, {0x30, 0, 0x50, 0}} {
		c, err := cache.decode(bytesField(bytes.Clone(msg), 1001, mask))
		if err != nil {
			t.Fatal(err)
		}
		if len(mask) < 4 {
			if c.Rect != image.Rect(-2, -1, 4, 2) || c.Invert != nil {
				t.Fatal("legacy RGBA fallback changed")
			}
			continue
		}
		if c.Rect != image.Rect(-1, 0, 3, 1) || !bytes.Equal(c.Invert, []byte{0, 0, 0, 1}) ||
			!bytes.Equal(c.Pix, []byte{0, 0, 0, 255, 255, 255, 255, 255, 0, 0, 0, 0, 0, 0, 0, 0}) {
			t.Fatal("incorrect native mask or hotspot")
		}
	}
}

func TestUbuntuWaitsForLocalRustDeskApproval(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	client, server := Session{Conn: left}, Session{Conn: right}
	result := make(chan error, 1)
	go func() { result <- client.RequestLinuxApproval("192.168.1.20") }()
	server.SetDeadline(time.Now().Add(3 * time.Second))
	if err := server.send(9, bytesField(bytesField(nil, 1, []byte("salt")), 2, []byte("challenge"))); err != nil {
		t.Fatal(err)
	}
	msg, err := server.read()
	if err != nil {
		t.Fatal(err)
	}
	login, err := parse(msg.first(7))
	if err != nil || login.first(2) != nil || string(login.first(5)) != "LANDesk · 192.168.1.20" {
		t.Fatal("expected a named consent request without a password proof", err)
	}
	options, err := parse(login.first(6))
	if err != nil || options.num[3] != 2 {
		t.Fatal("cursor shape and position subscription missing")
	}
	if err = server.send(8, bytesField(nil, 1, []byte("No Password Access"))); err != nil {
		t.Fatal(err)
	}
	if err = server.send(5, []byte{8, 1}); err != nil {
		t.Fatal(err)
	}
	if ping, err := server.read(); err != nil || ping.first(5) == nil {
		t.Fatal("session did not wait for approval", err)
	}
	select {
	case <-result:
		t.Fatal("click-only notice completed login")
	default:
	}
	display := number(number(nil, 3, 1280), 4, 720)
	info := bytesField(bytesField(nil, 3, []byte("Linux")), 4, display)
	if err = server.send(8, bytesField(nil, 2, info)); err != nil {
		t.Fatal(err)
	}
	if err = <-result; err != nil || client.ControllerStatus() != (wire.Status{Width: 1280, Height: 720, Keypad: false}) {
		t.Fatal("approved desktop unavailable", err)
	}
}
