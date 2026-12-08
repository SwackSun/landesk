package main

// #include <stdlib.h>
// #include "gui.h"
import "C"

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"cpz.local/landesk/internal/wire"
)

const supportedClipboard = wire.ClipText
const maxText = 4 << 20

var clipUI struct {
	sync.Mutex
	sessions [2]*clipboardSession // indexed by MODE_CONNECT or MODE_NATIVE (inbound)
}

type clipboardSession struct {
	sync.Mutex
	link                                               *wire.Framed
	ctx                                                context.Context
	caps, allowed, live, generation, desktop, sequence uint32
	peerMask, peerGen                                  uint32
	dirty                                              bool
	partial                                            []byte
	total                                              int
	pending                                            []uint16
}

func hostStream(caps uint32) func(context.Context, net.Conn, *bufio.Reader, wire.Status) (net.Conn, *bufio.Reader, func(), error) {
	return func(ctx context.Context, c net.Conn, r *bufio.Reader, status wire.Status) (net.Conn, *bufio.Reader, func(), error) {
		status.Clipboard = caps & supportedClipboard
		if err := wire.Send(c, status); err != nil {
			return nil, nil, nil, err
		}
		link, in, stop := startClipboard(ctx, c, r, status.Clipboard, C.MODE_NATIVE)
		return link, in, stop, nil
	}
}
func startClipboard(ctx context.Context, c net.Conn, r *bufio.Reader, caps uint32, role C.int) (net.Conn, *bufio.Reader, func()) {
	if caps == 0 {
		return c, r, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &clipboardSession{ctx: ctx, caps: caps, dirty: true, generation: 1, sequence: uint32(C.clip_sequence())}
	s.link = &wire.Framed{Conn: c, Source: r, Control: s.receive}
	clipUI.Lock()
	clipUI.sessions[role] = s
	C.ui_clipboard(role, C.uint(caps), 0)
	clipUI.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(80 * time.Millisecond)
		defer t.Stop()
		for {
			if err := s.poll(); err != nil {
				c.Close()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return s.link, bufio.NewReader(s.link), func() {
		cancel()
		c.Close()
		<-done
		clipUI.Lock()
		if clipUI.sessions[role] == s {
			clipUI.sessions[role] = nil
			C.ui_clipboard(role, 0, 0)
		}
		clipUI.Unlock()
	}
}

//export GoClipToggle
func GoClipToggle(role C.int, bit C.uint) {
	clipUI.Lock()
	defer clipUI.Unlock()
	s := clipUI.sessions[role]
	if s == nil {
		return
	}
	s.Lock()
	defer s.Unlock()
	b := uint32(bit)
	if b == 0 || b&(b-1) != 0 || s.caps&b == 0 {
		return
	}
	s.allowed ^= b
	s.reset()
	C.ui_clipboard(role, C.uint(s.caps), C.uint(s.allowed))
}
func (s *clipboardSession) reset() {
	s.generation++
	s.dirty = true
	s.sequence = uint32(C.clip_sequence())
	s.partial = nil
	s.total = 0
	s.pending = nil
}
func (s *clipboardSession) refresh() {
	mask := s.allowed
	if C.input_desktop_active() == 0 {
		mask = 0
	}
	desktop := uint32(C.clip_desktop_epoch())
	if mask != s.live || desktop != s.desktop {
		s.live = mask
		s.desktop = desktop
		s.reset()
	}
}
func (s *clipboardSession) poll() error {
	s.Lock()
	s.refresh()
	if s.ctx.Err() != nil {
		s.Unlock()
		return nil
	}
	if s.dirty {
		var state [8]byte
		binary.BigEndian.PutUint32(state[:], s.generation)
		binary.BigEndian.PutUint32(state[4:], s.live)
		s.dirty = false
		s.Unlock()
		return s.link.Packet(wire.ClipState, state[:])
	}
	seq := uint32(C.clip_sequence())
	if s.live&s.peerMask&wire.ClipText == 0 {
		s.sequence = seq
		s.Unlock()
		return nil
	}
	if len(s.pending) > 0 {
		if seq != s.sequence {
			s.pending = nil
		} else if C.clip_write_text(unsafe.Pointer(&s.pending[0]), C.int(len(s.pending))) != 0 {
			s.sequence = uint32(C.clip_sequence())
			s.pending = nil
		}
		s.Unlock()
		return nil
	}
	if seq == s.sequence {
		s.Unlock()
		return nil
	}
	var ptr unsafe.Pointer
	var length C.int
	if C.clip_read_text(C.uint(seq), &ptr, &length) == 0 {
		s.Unlock()
		return nil
	}
	s.sequence = seq
	gen, peer := s.generation, s.peerGen
	s.Unlock()
	if ptr == nil {
		return nil
	}
	data := []byte(string(utf16.Decode(unsafe.Slice((*uint16)(ptr), int(length)))))
	C.free(ptr)
	if len(data) == 0 || len(data) > maxText {
		return nil
	}
	for off := 0; off < len(data); {
		s.Lock()
		s.refresh()
		valid := s.ctx.Err() == nil && s.generation == gen && s.peerGen == peer && uint32(C.clip_sequence()) == seq
		s.Unlock()
		if !valid {
			return nil
		}
		n := min(wire.MaxFrame-16, len(data)-off)
		packet := make([]byte, 16+n)
		binary.BigEndian.PutUint32(packet, gen)
		binary.BigEndian.PutUint32(packet[4:], peer)
		binary.BigEndian.PutUint32(packet[8:], uint32(len(data)))
		binary.BigEndian.PutUint32(packet[12:], uint32(off))
		copy(packet[16:], data[off:off+n])
		if err := s.link.Packet(wire.ClipContent, packet); err != nil {
			return err
		}
		off += n
	}
	return nil
}
func (s *clipboardSession) receive(kind byte, p []byte) error {
	s.Lock()
	defer s.Unlock()
	s.refresh()
	invalid := errors.New("无效剪贴板数据")
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	if kind == wire.ClipState {
		if len(p) != 8 {
			return invalid
		}
		gen, mask := binary.BigEndian.Uint32(p), binary.BigEndian.Uint32(p[4:])
		if gen <= s.peerGen || mask & ^s.caps != 0 {
			return invalid
		}
		s.peerGen, s.peerMask = gen, mask
		s.partial = nil
		s.total = 0
		s.pending = nil
		s.sequence = uint32(C.clip_sequence())
		return nil
	}
	if kind != wire.ClipContent || len(p) <= 16 {
		return invalid
	}
	if s.live&s.peerMask&wire.ClipText == 0 || binary.BigEndian.Uint32(p) != s.peerGen || binary.BigEndian.Uint32(p[4:]) != s.generation {
		return nil
	}
	total, off := int(binary.BigEndian.Uint32(p[8:])), int(binary.BigEndian.Uint32(p[12:]))
	if total < 1 || total > maxText || off+len(p)-16 > total {
		return invalid
	}
	if off == 0 {
		s.partial = make([]byte, 0, total)
		s.total = total
	}
	if s.total != total || off != len(s.partial) {
		return invalid
	}
	s.partial = append(s.partial, p[16:]...)
	if len(s.partial) == total {
		if !utf8.Valid(s.partial) {
			return invalid
		}
		for _, b := range s.partial {
			if b == 0 {
				return invalid
			}
		}
		s.pending = utf16.Encode([]rune(string(s.partial)))
		s.sequence = uint32(C.clip_sequence())
		s.partial = nil
		s.total = 0
	}
	return nil
}
