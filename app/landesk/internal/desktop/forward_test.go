package desktop

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"cpz.local/landesk/internal/rustdesk"
	"cpz.local/landesk/internal/wire"
	pb "google.golang.org/protobuf/encoding/protowire"
)

func startVideo(t *testing.T) (viewer, backend net.Conn, in *bufio.Reader, video []byte) {
	return startCodec(t, false)
}
func startCodec(t *testing.T, h264 bool) (viewer, backend net.Conn, in *bufio.Reader, video []byte) {
	t.Helper()
	host, viewer := net.Pipe()
	link, backend := net.Pipe()
	t.Cleanup(func() { viewer.Close(); backend.Close(); host.Close(); link.Close() })
	deadline := time.Now().Add(4 * time.Second)
	viewer.SetDeadline(deadline)
	backend.SetDeadline(deadline)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	rd := &rustdesk.Session{Conn: link, Desktop: rustdesk.Desktop{W: 32, H: 32}}
	w, h := 32, 32
	if h264 {
		w, h = 1920, 1080
	}
	go ForwardVideo(ctx, host, bufio.NewReader(host), rd, w, h, nil, h264)

	in = bufio.NewReader(viewer)
	var status wire.Status
	if err := wire.Read(in, &status); err != nil {
		t.Fatal(err)
	}
	var ivf [32]byte
	if _, err := io.ReadFull(in, ivf[:]); err != nil {
		t.Fatal(err)
	}
	if status.H264 != h264 {
		t.Fatalf("negotiated H.264 = %v", status.H264)
	}
	if h264 && (string(ivf[8:12]) != "H264" || ivf[16] != 30) {
		t.Fatal("incorrect H.264 stream header")
	}
	// One uniform 32x32 VP8 keyframe.
	keyframe, _ := hex.DecodeString("3002009d012a200020000047088585889984880202000790f3c9c0fec3e000")
	video = field(6, field(12, field(1, field(1, keyframe))))
	video = append([]byte{byte(len(video) << 2)}, video...)
	return viewer, backend, in, video
}

func field(n pb.Number, data []byte) []byte {
	return pb.AppendBytes(pb.AppendTag(nil, n, pb.BytesType), data)
}

func TestInputWhileViewerStopsReadingVideo(t *testing.T) {
	viewer, backend, _, video := startVideo(t)
	if _, err := backend.Write(video); err != nil {
		t.Fatal(err)
	}
	masks := []int{0, 0, 0, 0, 0, 0, 9, 10, 17, 18}
	for i, mask := range masks {
		if err := wire.Send(viewer, wire.Input{Type: "mouse", X: i, Y: 10, Mask: mask}); err != nil {
			t.Fatal(err)
		}
		var header [1]byte
		if _, err := io.ReadFull(backend, header[:]); err != nil {
			t.Fatalf("input blocked by framebuffer output at event %d: %v", i, err)
		}
		got := make([]byte, header[0]>>2)
		if _, err := io.ReadFull(backend, got); err != nil {
			t.Fatal(err)
		}
		var mouse []byte
		mouse = pb.AppendVarint(pb.AppendTag(mouse, 1, pb.VarintType), uint64(mask))
		mouse = pb.AppendVarint(pb.AppendTag(mouse, 2, pb.VarintType), pb.EncodeZigZag(int64(i)))
		mouse = pb.AppendVarint(pb.AppendTag(mouse, 3, pb.VarintType), 20)
		if string(got) != string(field(10, mouse)) {
			t.Fatalf("backend input %d changed: %x", i, got)
		}
	}
}

func TestVideoBurstIsPaced(t *testing.T) {
	viewer, backend, in, video := startVideo(t)
	finished := make(chan error, 1)
	go func() {
		for i := 0; i < 40; i++ {
			if _, err := backend.Write(video); err != nil {
				finished <- err
				return
			}
		}
		finished <- nil
	}()
	start := time.Now()
	count := 0
	for {
		viewer.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
		var header [12]byte
		if _, err := io.ReadFull(in, header[:]); err != nil {
			if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
				break
			}
			t.Fatal(err)
		}
		size := binary.LittleEndian.Uint32(header[:])
		if size == 0 || size > 4<<20 {
			t.Fatal("invalid IVF packet")
		}
		if _, err := io.CopyN(io.Discard, in, int64(size)); err != nil {
			t.Fatal(err)
		}
		count++
		if count > 2+int(time.Since(start)/(time.Second/15)) {
			t.Fatal("burst exceeded the output frame rate")
		}
	}
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if count == 0 || count >= 40 {
		t.Fatalf("expected coalesced video, got %d frames", count)
	}
}

func TestResizeKeepsStreamAndMapsPointer(t *testing.T) {
	viewer, backend, in, video := startVideo(t)
	readKey := func(index uint64) {
		t.Helper()
		var h [12]byte
		if _, err := io.ReadFull(in, h[:]); err != nil {
			t.Fatal(err)
		}
		size := binary.LittleEndian.Uint32(h[:])
		if size < 10 || size > 4<<20 || binary.LittleEndian.Uint64(h[4:]) != index {
			t.Fatal("invalid resized IVF frame")
		}
		b := make([]byte, size)
		if _, err := io.ReadFull(in, b); err != nil {
			t.Fatal(err)
		}
		if b[0]&1 != 0 || binary.LittleEndian.Uint16(b[6:8]) != 32 || binary.LittleEndian.Uint16(b[8:10]) != 32 {
			t.Fatal("output canvas changed")
		}
	}
	if _, err := backend.Write(video); err != nil {
		t.Fatal(err)
	}
	readKey(0)
	var display []byte
	for _, pair := range []struct {
		n pb.Number
		v uint64
	}{{2, pb.EncodeZigZag(-10)}, {3, pb.EncodeZigZag(5)}, {4, 64}, {5, 48}} {
		display = pb.AppendVarint(pb.AppendTag(display, pair.n, pb.VarintType), pair.v)
	}
	key, _ := hex.DecodeString("b002009d012a40003000004708858588858488020200068e621367998f2f00fe6800")
	for _, msg := range [][]byte{field(19, field(5, display)), field(6, field(12, field(1, field(1, key))))} {
		if _, err := backend.Write(append([]byte{byte(len(msg) << 2)}, msg...)); err != nil {
			t.Fatal(err)
		}
	}
	readKey(1)
	if err := wire.Send(viewer, wire.Input{Type: "mouse", X: 31, Y: 31}); err != nil {
		t.Fatal(err)
	}
	var h [1]byte
	if _, err := io.ReadFull(backend, h[:]); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, h[0]>>2)
	if _, err := io.ReadFull(backend, b); err != nil {
		t.Fatal(err)
	}
	var mouse []byte
	for _, pair := range []struct {
		n pb.Number
		v uint64
	}{{1, 0}, {2, pb.EncodeZigZag(53)}, {3, pb.EncodeZigZag(52)}} {
		mouse = pb.AppendVarint(pb.AppendTag(mouse, pair.n, pb.VarintType), pair.v)
	}
	if string(b) != string(field(10, mouse)) {
		t.Fatalf("mouse did not reach new display corner: %x", b)
	}
}

func TestServiceH264(t *testing.T) {
	if os.Getenv("LANDESK_TEST_MEDIA_FOUNDATION") != "1" {
		t.Skip("requires the packaged Windows encoder DLL")
	}
	_, backend, in, video := startCodec(t, true)
	if _, err := backend.Write(video); err != nil {
		t.Fatal(err)
	}
	var frame [12]byte
	if _, err := io.ReadFull(in, frame[:]); err != nil {
		t.Fatal(err)
	}
	size := binary.LittleEndian.Uint32(frame[:])
	if size < 10 || size > 4<<20 {
		t.Fatal("invalid access unit")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(in, data); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte{0, 0, 1, 0x67}) || !bytes.Contains(data, []byte{0, 0, 1, 0x65}) {
		t.Fatal("first frame missing decoder parameters or IDR")
	}
}
