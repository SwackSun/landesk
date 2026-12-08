// Package rustdesk implements the desktop-only subset of RustDesk 1.5.3.
// Field numbers follow upstream/rustdesk/libs/base/protos/message.proto.
package rustdesk

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"net"
	"sync"
	"time"
	"unicode/utf8"

	"cpz.local/landesk/internal/wire"
	pb "google.golang.org/protobuf/encoding/protowire"
)

type fields struct {
	data map[pb.Number][][]byte
	num  map[pb.Number]uint64
}

func parse(b []byte) (fields, error) {
	f := fields{make(map[pb.Number][][]byte), make(map[pb.Number]uint64)}
	for n := 0; len(b) > 0; n++ {
		if n > 512 {
			return f, errors.New("too many protocol fields")
		}
		k, t, h := pb.ConsumeTag(b)
		if h < 0 {
			return f, pb.ParseError(h)
		}
		b = b[h:]
		var l int
		switch t {
		case pb.BytesType:
			var v []byte
			v, l = pb.ConsumeBytes(b)
			f.data[k] = append(f.data[k], v)
		case pb.VarintType:
			var v uint64
			v, l = pb.ConsumeVarint(b)
			f.num[k] = v
		default:
			l = pb.ConsumeFieldValue(k, t, b)
		}
		if l < 0 {
			return f, pb.ParseError(l)
		}
		b = b[l:]
	}
	return f, nil
}
func (f fields) first(k pb.Number) []byte {
	if a := f.data[k]; len(a) > 0 {
		return a[0]
	}
	return nil
}
func bytesField(b []byte, k pb.Number, v []byte) []byte {
	return pb.AppendBytes(pb.AppendTag(b, k, pb.BytesType), v)
}
func number(b []byte, k pb.Number, v uint64) []byte {
	return pb.AppendVarint(pb.AppendTag(b, k, pb.VarintType), v)
}

type Desktop struct{ X, Y, W, H, Index int }
type Session struct {
	net.Conn
	mu             sync.Mutex
	Desktop        Desktop
	windowsPeer    bool
	cursorEmbedded bool
}

// ControllerStatus advertises physical keypad input only for desktops that
// accept the Windows virtual-key events emitted alongside Fn mouse events.
func (s *Session) ControllerStatus() wire.Status {
	return wire.Status{Width: s.Desktop.W, Height: s.Desktop.H, Keypad: s.windowsPeer}
}

func (s *Session) send(k pb.Number, b []byte) error {
	data := bytesField(nil, k, b)
	header := uint32(len(data)) << 2
	n := 1
	for header >= 1<<(8*n) && n < 4 {
		n++
	}
	var raw [4]byte
	binary.LittleEndian.PutUint32(raw[:], header|uint32(n-1))
	// Keyboard events and keepalive replies can be produced concurrently.
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := s.Write(append(raw[:n:n], data...))
	return err
}
func (s *Session) read() (fields, error) {
	var h [4]byte
	if _, e := io.ReadFull(s, h[:1]); e != nil {
		return fields{}, e
	}
	if _, e := io.ReadFull(s, h[1:1+int(h[0]&3)]); e != nil {
		return fields{}, e
	}
	size := binary.LittleEndian.Uint32(h[:]) >> 2
	if size > 8<<20 {
		return fields{}, errors.New("oversize RustDesk frame")
	}
	b := make([]byte, size)
	if _, e := io.ReadFull(s, b); e != nil {
		return fields{}, e
	}
	return parse(b)
}
func (s *Session) Login(pass string) error {
	return s.login(pass, "CardputerZero", "Zero LAN", "Linux", false, 15)
}

func (s *Session) LoginDesktop(peer, password string, fps int) error {
	return s.login(password, "LANDesk", "LAN Desk（含 UAC）· "+peer, "Windows", false, fps)
}

// RequestApproval asks the installed backend to show its local consent window.
func (s *Session) RequestLinuxApproval(peer string) error {
	return s.login("", "LANDesk", "LANDesk · "+peer, "Linux", true, 15)
}
func (s *Session) RequestApproval(peer string) error {
	return s.RequestApprovalFPS(peer, 15)
}
func (s *Session) RequestApprovalFPS(peer string, fps int) error {
	return s.login("", "LANDesk", "LAN Desk（含 UAC）· "+peer, "Windows", true, fps)
}

func (s *Session) login(pass, idLabel, name, platform string, attended bool, fps int) error {
	timeout := 30 * time.Second
	if attended {
		timeout = 90 * time.Second
	}
	s.SetReadDeadline(time.Now().Add(timeout))
	defer s.SetReadDeadline(time.Time{})
	sent := false
	for {
		m, e := s.read()
		if e != nil {
			return e
		}
		if raw := m.first(9); raw != nil && !sent {
			h, e := parse(raw)
			if e != nil {
				return e
			}
			if len(h.first(1)) == 0 || len(h.first(2)) == 0 {
				return errors.New("invalid RustDesk challenge")
			}
			login := bytesField(nil, 1, []byte("127.0.0.1"))
			if !attended {
				salted := sha256.Sum256(append([]byte(pass), h.first(1)...))
				proof := sha256.Sum256(append(salted[:], h.first(2)...))
				login = bytesField(login, 2, proof[:])
			}
			login = bytesField(login, 4, []byte(idLabel))
			login = bytesField(login, 5, []byte(name))
			options := number(nil, 3, 2) // Subscribe to the backend cursor shape and position.
			options = number(options, 7, 2)
			options = number(options, 8, 2)
			options = number(options, 9, 1)
			options = bytesField(options, 10, number(number(nil, 4, 4), 5, 1))
			options = number(options, 11, uint64(fps))
			login = bytesField(login, 6, options)
			var id [8]byte
			if _, e = rand.Read(id[:]); e != nil {
				return e
			}
			login = number(login, 10, binary.LittleEndian.Uint64(id[:]))
			login = bytesField(login, 11, []byte("1.5.3"))
			login = bytesField(login, 13, []byte(platform))
			if e = s.send(7, login); e != nil {
				return e
			}
			sent = true
		}
		if ping := m.first(5); ping != nil {
			if e = s.send(5, ping); e != nil {
				return e
			}
		}
		if raw := m.first(8); raw != nil {
			reply, e := parse(raw)
			if e != nil {
				return e
			}
			if reason := reply.first(1); len(reason) > 0 {
				if attended && sent && string(reason) == "No Password Access" {
					continue // Click-only mode sends this notice before the user's decision.
				}
				return fmt.Errorf("RustDesk login: %.160s", reason)
			}
			if !sent || reply.first(2) == nil {
				return errors.New("unexpected RustDesk login response")
			}
			peer, e := parse(reply.first(2))
			if e != nil {
				return e
			}
			displays := peer.data[4]
			s.windowsPeer = string(peer.first(3)) == "Windows"
			i := peer.num[5]
			if i >= uint64(len(displays)) {
				return errors.New("RustDesk reported no active desktop")
			}
			d, e := parse(displays[i])
			if e != nil {
				return e
			}
			s.Desktop = Desktop{int(pb.DecodeZigZag(d.num[1])), int(pb.DecodeZigZag(d.num[2])), int(d.num[3]), int(d.num[4]), int(i)}
			s.cursorEmbedded = d.num[7] != 0
			if s.Desktop.W < 1 || s.Desktop.H < 1 || s.Desktop.W > 8192 || s.Desktop.H > 8192 {
				return errors.New("unsupported remote desktop dimensions")
			}
			return nil
		}
	}
}

// Frames delivers the encoded desktop that RustDesk authorized for this session.
func (s *Session) Frames(consume func(DesktopUpdate) error) error {
	display := s.Desktop
	var cursors cursorCache
	defer cursors.close()
	embedded := s.cursorEmbedded
	for {
		m, e := s.read()
		if e != nil {
			return e
		}
		if t := m.first(5); t != nil {
			if e = s.send(5, t); e != nil {
				return e
			}
		}
		if !embedded {
			var update DesktopUpdate
			if raw := m.first(12); raw != nil {
				update.Cursor, e = cursors.decode(raw)
				if e != nil {
					update.Cursor = &Cursor{}
				}
			} else if id, ok := m.num[14]; ok {
				update.Cursor = cursors.shapes[id]
				if update.Cursor == nil {
					update.Cursor = &Cursor{}
					if e = s.send(19, number(nil, 39, id)); e != nil {
						return e
					}
				}
			} else if raw := m.first(13); raw != nil {
				pos, err := parse(raw)
				if err != nil {
					return err
				}
				p := image.Pt(int(pb.DecodeZigZag(pos.num[1]))-display.X, int(pb.DecodeZigZag(pos.num[2]))-display.Y)
				update.Position = &p
			}
			if update.Cursor != nil || update.Position != nil {
				if e := consume(update); e != nil {
					return e
				}
			}
		}
		if raw := m.first(19); raw != nil {
			misc, e := parse(raw)
			if e != nil {
				return e
			}
			if misc.first(9) != nil {
				return errors.New("RustDesk ended the session")
			}
			if v := misc.first(5); v != nil {
				d, e := parse(v)
				if e != nil {
					return e
				}
				if int(d.num[1]) != display.Index {
					continue
				}
				next := Desktop{X: int(pb.DecodeZigZag(d.num[2])), Y: int(pb.DecodeZigZag(d.num[3])), W: int(d.num[4]), H: int(d.num[5]), Index: display.Index}
				if next.W < 1 || next.W > 8192 || next.H < 1 || next.H > 8192 {
					return errors.New("unsupported display change")
				}
				if next != display {
					display = next
					if e := consume(DesktopUpdate{Display: &next}); e != nil {
						return e
					}
				}
				if embedded != (d.num[6] != 0) {
					embedded = d.num[6] != 0
					if e := consume(DesktopUpdate{Cursor: &Cursor{}}); e != nil {
						return e
					}
				}
			}
		}
		raw := m.first(6)
		if raw == nil {
			continue
		}
		video, e := parse(raw)
		if e != nil {
			return e
		}
		if int(video.num[14]) != display.Index {
			continue
		}
		if video.first(12) == nil {
			return errors.New("RustDesk did not negotiate VP8")
		}
		frames, e := parse(video.first(12))
		if e != nil {
			return e
		}
		for _, v := range frames.data[1] {
			packet, e := parse(v)
			if e != nil {
				return e
			}
			if data := packet.first(1); len(data) > 0 {
				if e = consume(DesktopUpdate{Frame: data}); e != nil {
					return e
				}
			}
		}
	}
}
func (s *Session) Input(ev wire.Input) error { return s.InputOn(ev, s.Desktop) }

func (s *Session) InputOn(ev wire.Input, display Desktop) error {
	switch ev.Type {
	case "vkey":
		if !s.windowsPeer || ev.Key < 1 || ev.Key > 254 || (ev.Mask != 0 && ev.Mask != 1) {
			return errors.New("invalid virtual key")
		}
		// RustDesk Translate mode carries a Windows virtual key in the high word of chr.
		key := number(number(nil, 1, uint64(ev.Mask)), 4, uint64(ev.Key)<<16)
		return s.send(15, number(key, 9, 2))
	case "text":
		if len(ev.Text) == 0 || len(ev.Text) > 128 || !utf8.ValidString(ev.Text) {
			return errors.New("invalid text")
		}
		return s.send(15, bytesField(number(nil, 1, 1), 6, []byte(ev.Text)))
	case "key":
		if ev.Key < 1 || ev.Key > 32 {
			return errors.New("invalid control key")
		}
		return s.send(15, number(number(nil, 2, 1), 3, uint64(ev.Key)))
	case "mouse":
		var x, y int
		switch ev.Mask {
		case 0, 9, 10, 17, 18:
			if ev.X < 0 || ev.Y < 0 || ev.X >= display.W || ev.Y >= display.H {
				return errors.New("pointer outside display")
			}
			x, y = ev.X+display.X, ev.Y+display.Y
		case 3:
			if ev.Y != 1 && ev.Y != -1 {
				return errors.New("invalid wheel delta")
			}
			y = ev.Y
		default:
			return errors.New("invalid mouse mask")
		}
		return s.send(10, number(number(number(nil, 1, uint64(ev.Mask)), 2, pb.EncodeZigZag(int64(x))), 3, pb.EncodeZigZag(int64(y))))
	}
	return errors.New("unsupported input event")
}
