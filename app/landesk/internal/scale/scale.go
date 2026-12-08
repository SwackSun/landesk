package scale

// #cgo pkg-config: vpx
// #include "scale.h"
import "C"
import (
	"encoding/binary"
	"errors"
	"image"
	"io"
	"time"
	"unsafe"
)

type Encoder struct {
	s         *C.scaler
	index     uint64
	h264      bool
	writeTime time.Duration
}

func New(w, h, sw, sh int) (*Encoder, error) {
	s := C.scale_open(C.int(w), C.int(h), C.int(sw), C.int(sh))
	if s == nil {
		return nil, errors.New("cannot initialize VP8 scaler")
	}
	return &Encoder{s: s}, nil
}

func (e *Encoder) EnableH264() bool { e.h264 = C.scale_h264(e.s) != 0; return e.h264 }
func (e *Encoder) Rate(bps int)     { C.scale_rate(e.s, C.uint(bps)) }

// Replace the source decoder and scale maps. Keep stream timestamps continuous.
func (e *Encoder) Resize(w, h, sw, sh int) error {
	next, err := New(w, h, sw, sh)
	if err != nil {
		return err
	}
	if e.h264 && !next.EnableH264() {
		next.Close()
		return errors.New("cannot reopen H.264 encoder")
	}
	e.Close()
	e.s = next.s
	return nil
}
func (e *Encoder) Close() { C.scale_close(e.s) }
func Header(w io.Writer, width, height int) error {
	return VideoHeader(w, width, height, false)
}
func VideoHeader(w io.Writer, width, height int, h264 bool) error {
	var b [32]byte
	copy(b[:], "DKIF")
	b[6] = 32
	copy(b[8:], "VP80")
	binary.LittleEndian.PutUint16(b[12:], uint16(width))
	binary.LittleEndian.PutUint16(b[14:], uint16(height))
	b[16] = 15
	b[20] = 1
	if h264 {
		copy(b[8:], "H264")
		b[16] = 30
	}
	_, err := w.Write(b[:])
	return err
}
func (e *Encoder) Decode(data []byte) error {
	if len(data) == 0 || C.scale_decode(e.s, (*C.uint8_t)(unsafe.Pointer(&data[0])), C.size_t(len(data))) != 0 {
		return errors.New("invalid RustDesk VP8 frame")
	}
	return nil
}

func (e *Encoder) WriteTime() time.Duration { return e.writeTime }
func (e *Encoder) Frame(w io.Writer, pos image.Point, cursor *image.NRGBA, invert []byte) error {
	e.writeTime = 0
	var out, pixels, inverted *C.uint8_t
	var width, height, hx, hy C.int
	var n C.size_t
	if cursor != nil && len(cursor.Pix) > 0 {
		pixels = (*C.uint8_t)(unsafe.Pointer(&cursor.Pix[0]))
		width, height = C.int(cursor.Rect.Dx()), C.int(cursor.Rect.Dy())
		hx, hy = C.int(-cursor.Rect.Min.X), C.int(-cursor.Rect.Min.Y)
	}
	if len(invert) > 0 {
		if len(invert) != int(width)*int(height) {
			return errors.New("invalid cursor inversion mask")
		}
		inverted = (*C.uint8_t)(unsafe.Pointer(&invert[0]))
	}
	if C.scale_frame(e.s, C.int(pos.X), C.int(pos.Y), pixels, inverted, width, height, hx, hy, &out, &n) != 0 {
		return errors.New("RustDesk video dimensions or VP8 format changed")
	}
	if n == 0 {
		return nil
	}
	var h [12]byte
	binary.LittleEndian.PutUint32(h[:], uint32(n))
	binary.LittleEndian.PutUint64(h[4:], e.index)
	e.index++
	start := time.Now()
	defer func() { e.writeTime = time.Since(start) }()
	if _, err := w.Write(h[:]); err != nil {
		return err
	}
	_, err := w.Write(unsafe.Slice((*byte)(unsafe.Pointer(out)), int(n)))
	return err
}
