// Package desktop forwards one authenticated desktop session to a LAN Desk viewer.
package desktop

import (
	"bufio"
	"context"
	"fmt"
	"image"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"cpz.local/landesk/internal/rustdesk"
	"cpz.local/landesk/internal/scale"
	"cpz.local/landesk/internal/wire"
)

type OpenStream func(context.Context, net.Conn, *bufio.Reader, wire.Status) (net.Conn, *bufio.Reader, func(), error)

func Forward(ctx context.Context, pc net.Conn, in *bufio.Reader, rd *rustdesk.Session, w, h int, open OpenStream) error {
	return ForwardVideo(ctx, pc, in, rd, w, h, open, false)
}
func ForwardVideo(ctx context.Context, pc net.Conn, in *bufio.Reader, rd *rustdesk.Session, w, h int, open OpenStream, requestH264 bool) error {
	if requestH264 {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
	}
	d := rd.Desktop
	var current atomic.Pointer[rustdesk.Desktop]
	current.Store(&d)
	enc, e := scale.New(w, h, d.W, d.H)
	if e != nil {
		return e
	}
	defer enc.Close()
	status := rd.ControllerStatus()
	status.Peer = wire.LocalPeer()
	status.H264 = requestH264 && enc.EnableH264()
	fps := 15
	if status.H264 {
		fps = 30
	}
	var rate wire.VideoRate
	if open == nil {
		e = wire.Send(pc, status)
	} else {
		var closeStream func()
		pc, in, closeStream, e = open(ctx, pc, in, status)
		if e == nil {
			defer closeStream()
		}
	}
	if e != nil {
		return e
	}
	if e = scale.VideoHeader(pc, w, h, status.H264); e != nil {
		return e
	}
	pc.SetDeadline(time.Time{})
	ctx, cancel := context.WithCancel(ctx)
	var readers sync.WaitGroup
	readers.Add(2)
	defer func() {
		cancel()
		rd.Close()
		pc.SetReadDeadline(time.Now())
		readers.Wait()
	}()
	updates := make(chan rustdesk.DesktopUpdate, 1)
	pointer := make(chan image.Point, 1)
	done := make(chan error, 2)
	go func() {
		defer readers.Done()
		err := rd.Frames(func(update rustdesk.DesktopUpdate) error {
			select {
			case updates <- update:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		done <- fmt.Errorf("RustDesk desktop: %w", err)
	}()
	go func() {
		defer readers.Done()
		for {
			var ev wire.Input
			if e := wire.Read(in, &ev); e != nil {
				done <- fmt.Errorf("controller input: %w", e)
				return
			}
			if ev.Type == "disconnect" {
				done <- nil
				return
			}
			display := current.Load()
			point := image.Pt(ev.X, ev.Y)
			if ev.Type == "mouse" && ev.Mask != 3 {
				if ev.X < 0 || ev.Y < 0 || ev.X >= d.W || ev.Y >= d.H {
					done <- fmt.Errorf("pointer outside negotiated display")
					return
				}
				ev.X = wire.MapCoordinate(ev.X, d.W, display.W)
				ev.Y = wire.MapCoordinate(ev.Y, d.H, display.H)
			}
			if e := rd.InputOn(ev, *display); e != nil {
				done <- e
				return
			}
			if ev.Type == "mouse" && ev.Mask != 3 {
				queuePointer(pointer, point)
			}
		}
	}()
	position := image.Pt(-1, -1)
	cursor := &rustdesk.Cursor{}
	// Decode every source frame in order (VP8 deltas depend on it). The
	// outgoing 15 fps stream only needs the latest desktop and cursor per frame.
	timer := time.NewTimer(time.Second)
	timer.Stop()
	defer timer.Stop()
	var nextFrame <-chan time.Time
	dirty := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e := <-done:
			return e
		case <-nextFrame:
			nextFrame = nil
		case u := <-updates:
			if u.Display != nil {
				old := current.Load()
				if old.W != u.Display.W || old.H != u.Display.H {
					rate = wire.VideoRate{}
					if err := enc.Resize(w, h, u.Display.W, u.Display.H); err != nil {
						return err
					}
				}
				current.Store(u.Display)
				position = image.Pt(-1, -1)
				dirty = false
			}
			if len(u.Frame) > 0 {
				if e := enc.Decode(u.Frame); e != nil {
					return e
				}
				dirty = true
			}
			if u.Cursor != nil && u.Cursor != cursor {
				cursor = u.Cursor
				dirty = true
			}
			if u.Position != nil && *u.Position != position {
				position = *u.Position
				dirty = true
			}
		case p := <-pointer:
			display := current.Load()
			p = image.Pt(wire.MapCoordinate(p.X, d.W, display.W), wire.MapCoordinate(p.Y, d.H, display.H))
			if p != position {
				position = p
				dirty = true
			}
		}
		if !dirty || nextFrame != nil {
			continue
		}
		start := time.Now()
		pc.SetWriteDeadline(start.Add(8 * time.Second))
		if e = enc.Frame(pc, position, &cursor.NRGBA, cursor.Invert); e != nil {
			return e
		}
		if status.H264 && enc.WriteTime() > 0 {
			if bps := rate.Observe(start, enc.WriteTime()); bps != 0 {
				enc.Rate(bps)
			}
		}
		dirty = false
		timer.Reset(time.Until(start.Add(time.Second / time.Duration(fps))))
		nextFrame = timer.C
	}
}

// The single input reader has already delivered this event to the backend.
// Replace an obsolete visual position without holding up the next input event.
func queuePointer(ch chan image.Point, p image.Point) {
	select {
	case ch <- p:
	default:
		select {
		case <-ch:
		default:
		}
		ch <- p
	}
}
