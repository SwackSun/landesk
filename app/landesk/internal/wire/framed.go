package wire

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const (
	ClipText uint32 = 1 << iota
	ClipFiles
	ClipMove
)

const (
	StreamData byte = iota
	ClipState
	ClipContent
	FileOffer
	FileRequest
	FileResponse
)

const MaxFrame = 64 << 10

// Framed preserves the ordered desktop byte stream while allowing clipboard
// packets between video chunks. The handshake's buffered reader may already
// contain part of the first packet.
type Framed struct {
	net.Conn
	Source    io.Reader
	Control   func(byte, []byte) error
	writeMu   sync.Mutex
	remaining int
}

func (c *Framed) Packet(kind byte, p []byte) error {
	if len(p) == 0 || len(p) > MaxFrame {
		return errors.New("invalid desktop packet size")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.Conn.SetWriteDeadline(time.Now().Add(8 * time.Second)); err != nil {
		return err
	}
	var h [5]byte
	h[0] = kind
	binary.BigEndian.PutUint32(h[1:], uint32(len(p)))
	if _, err := c.Conn.Write(h[:]); err != nil {
		return err
	}
	_, err := c.Conn.Write(p)
	return err
}

func (c *Framed) Write(p []byte) (int, error) {
	var n int
	for n < len(p) {
		k := min(MaxFrame, len(p)-n)
		if err := c.Packet(StreamData, p[n:n+k]); err != nil {
			return n, err
		}
		n += k
	}
	return n, nil
}

func (c *Framed) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for c.remaining == 0 {
		var h [5]byte
		if _, err := io.ReadFull(c.Source, h[:]); err != nil {
			return 0, err
		}
		n := binary.BigEndian.Uint32(h[1:])
		if n == 0 || n > MaxFrame || h[0] > FileResponse {
			return 0, errors.New("invalid desktop packet")
		}
		if h[0] == StreamData {
			c.remaining = int(n)
			break
		}
		data := make([]byte, n)
		if _, err := io.ReadFull(c.Source, data); err != nil {
			return 0, err
		}
		if err := c.Control(h[0], data); err != nil {
			return 0, err
		}
	}
	n, err := c.Source.Read(p[:min(len(p), c.remaining)])
	c.remaining -= n
	return n, err
}
