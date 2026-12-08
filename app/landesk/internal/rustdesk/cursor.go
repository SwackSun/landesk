package rustdesk

import (
	"errors"
	"image"

	"github.com/klauspost/compress/zstd"
	pb "google.golang.org/protobuf/encoding/protowire"
)

// Cursor coordinates are relative to the hotspot. Invert marks pixels that
// take their color from the inverse of the desktop underneath them.
type Cursor struct {
	image.NRGBA
	Invert []byte
}

type DesktopUpdate struct {
	Display  *Desktop
	Frame    []byte
	Cursor   *Cursor
	Position *image.Point
}

// RustDesk sends compressed RGBA once, then selects a previous image by ID.
// Ask the backend to resend an image if its ID outlives this session cache.
type cursorCache struct {
	decoder *zstd.Decoder
	shapes  map[uint64]*Cursor
	order   []uint64
}

func (c *cursorCache) close() {
	if c.decoder != nil {
		c.decoder.Close()
	}
}

func (c *cursorCache) decode(raw []byte) (*Cursor, error) {
	f, err := parse(raw)
	if err != nil {
		return nil, err
	}
	w, h := f.num[4], f.num[5]
	hx, hy := pb.DecodeZigZag(f.num[2]), pb.DecodeZigZag(f.num[3])
	if w == 0 || h == 0 || w > 512 || h > 512 || hx < 0 || hx >= int64(w) || hy < 0 || hy >= int64(h) {
		return nil, errors.New("invalid cursor geometry")
	}
	if c.decoder == nil {
		c.decoder, err = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(1<<20), zstd.WithDecodeAllCapLimit(true))
		if err != nil {
			return nil, err
		}
		c.shapes = make(map[uint64]*Cursor)
	}
	size := int(w*h) * 4
	pixels, err := c.decoder.DecodeAll(f.first(6), make([]byte, 0, size))
	if err != nil || len(pixels) != size {
		return nil, errors.New("invalid cursor pixels")
	}
	shape := &Cursor{NRGBA: image.NRGBA{Pix: pixels, Stride: int(w) * 4, Rect: image.Rect(0, 0, int(w), int(h)).Sub(image.Pt(int(hx), int(hy)))}}
	if mask := f.first(1001); len(mask) > 0 {
		shape.restoreMonochrome(mask)
	}
	id := f.num[1]
	if _, exists := c.shapes[id]; !exists {
		const limit = 16
		if len(c.order) == limit {
			delete(c.shapes, c.order[0])
			c.order = c.order[1:]
		}
		c.order = append(c.order, id)
	}
	c.shapes[id] = shape
	return shape, nil
}

// RustDesk's portable image adds a one-pixel outline on all sides of
// monochrome XOR cursors. Our Windows backend also includes the two native
// word-aligned bitmap planes so an HDMI viewer can reproduce the original.
func (c *Cursor) restoreMonochrome(mask []byte) {
	rect := c.Rect.Inset(1)
	w, h := rect.Dx(), rect.Dy()
	pitch := ((w + 15) / 16) * 2
	if rect.Empty() || !image.Pt(0, 0).In(rect) || len(mask) != 2*pitch*h {
		return
	}
	pic := image.NewNRGBA(rect)
	invert := make([]byte, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*pitch + x/8
			bit := byte(0x80 >> (x & 7))
			xor := mask[h*pitch+i]&bit != 0
			p := y*w + x
			if mask[i]&bit != 0 {
				if xor {
					invert[p] = 1
				}
			} else {
				pic.Pix[4*p+3] = 255
				if xor {
					pic.Pix[4*p], pic.Pix[4*p+1], pic.Pix[4*p+2] = 255, 255, 255
				}
			}
		}
	}
	c.NRGBA, c.Invert = *pic, invert
}
