package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"cpz.local/landesk/internal/wire"
)

func canDecodeH264() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return exec.Command(filepath.Join(filepath.Dir(exe), "cpz-display-1080"), "--probe-h264").Run() == nil
}

// An Annex B access unit that can initialize a fresh decoder contains SPS, PPS and IDR.
func h264Key(packet []byte) bool {
	var sps, pps bool
	for {
		i := bytes.Index(packet, []byte{0, 0, 1})
		if i < 0 || i+3 >= len(packet) {
			return false
		}
		packet = packet[i+3:]
		switch packet[0] & 31 {
		case 7:
			sps = true
		case 8:
			pps = true
		case 5:
			return sps && pps
		}
	}
}

// Keep the authenticated stream while replacing the local renderer on a display
// change. Each new decoder starts with the IVF header and a complete keyframe.
func playStream(ctx context.Context, source io.Reader, executable, output, stream string, auto bool) error {
	return playVideo(ctx, source, executable, output, stream, auto, wire.Status{})
}
func playVideo(ctx context.Context, source io.Reader, executable, output, stream string, auto bool, status wire.Status) (result error) {
	h264 := status.H264
	var header [32]byte
	if _, err := io.ReadFull(source, header[:]); err != nil {
		return err
	}
	codec := "VP80"
	if h264 {
		if stream != "hdmi1080" || binary.LittleEndian.Uint16(header[12:14]) != 1920 || binary.LittleEndian.Uint16(header[14:16]) != 1080 {
			return errors.New("invalid H.264 display profile")
		}
		codec = "H264"
	}
	if string(header[:8]) != "DKIF\x00\x00\x20\x00" || string(header[8:12]) != codec {
		return errors.New("unexpected video stream header")
	}
	if stream == "hdmi1080" {
		width := binary.LittleEndian.Uint16(header[12:14])
		height := binary.LittleEndian.Uint16(header[14:16])
		switch {
		case width == 1920 && height == 1080:
			executable += "-1080"
		case width == 1280 && height == 720:
			// An older host ignored the optional login capability.
			stream, output = "hdmi", "hdmi"
		default:
			return errors.New("unexpected HDMI stream dimensions")
		}
	}
	var player *exec.Cmd
	var pipe io.WriteCloser
	stop := func() error {
		if player != nil {
			pipe.Close()
			err := player.Wait()
			player = nil
			return err
		}
		return nil
	}
	defer func() {
		if err := stop(); err != nil && ctx.Err() == nil {
			result = errors.Join(fmt.Errorf("display helper: %w", err), result)
		}
	}()
	var nextProbe time.Time
	var packet []byte
	var frame [12]byte
	for {
		if _, err := io.ReadFull(source, frame[:]); err != nil {
			return err
		}
		n := binary.LittleEndian.Uint32(frame[:4])
		if n == 0 || n > 4<<20 {
			return errors.New("invalid video frame length")
		}
		if uint32(cap(packet)) < n {
			packet = make([]byte, n)
		}
		packet = packet[:n]
		if _, err := io.ReadFull(source, packet); err != nil {
			return err
		}
		if auto && time.Now().After(nextProbe) {
			nextProbe = time.Now().Add(500 * time.Millisecond)
			wanted := displayProfile("/sys/class/drm", stream == "hdmi1080")
			if wanted != output {
				stop()
				output = wanted
			}
		}
		if player == nil {
			if (h264 && !h264Key(packet)) || (!h264 && packet[0]&1 != 0) {
				continue
			}
			playerStream := stream
			if h264 {
				playerStream = "h264"
			}
			cmd := exec.CommandContext(ctx, executable, output, playerStream)
			if output == "lcd" {
				cmd.Env = append(os.Environ(), fmt.Sprintf("LANDESK_LCD_DESKTOP=%dx%d", status.Width, status.Height))
			}
			sessionLog.Printf("starting %s output=%s stream=%s", filepath.Base(executable), output, playerStream)
			cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
			cmd.Stderr = sessionLog.Writer()
			var err error
			pipe, err = cmd.StdinPipe()
			if err != nil {
				return err
			}
			if err = cmd.Start(); err != nil {
				pipe.Close()
				return err
			}
			player = cmd
			if !h264 {
				_, err = pipe.Write(header[:])
			}
			if err != nil {
				return err
			}
		}
		_, err := pipe.Write(frame[:])
		if err == nil {
			_, err = pipe.Write(packet)
		}
		if err != nil {
			// A disconnected framebuffer can close before the next connector poll.
			wanted := output
			if auto && ctx.Err() == nil {
				wanted = displayProfile("/sys/class/drm", stream == "hdmi1080")
			}
			if wanted == output {
				return err
			}
			stop()
			output = wanted
		}
	}
}
