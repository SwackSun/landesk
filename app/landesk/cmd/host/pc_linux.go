package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"

	"cpz.local/landesk/internal/identity"
	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/nodes"
	"cpz.local/landesk/internal/pc"
	"cpz.local/landesk/internal/wire"
)

func event(kind, text string) {
	json.NewEncoder(os.Stderr).Encode(map[string]string{"event": kind, "text": text})
}

func pcCommand() (bool, error) {
	args := os.Args[1:]
	if len(args) == 0 && os.Getenv("DISPLAY") != "" || len(args) == 1 && args[0] == "--gui" {
		const py = "/usr/bin/python3"
		return true, syscall.Exec(py, []string{py, "/usr/share/landesk/desktop.py"}, os.Environ())
	}
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "--pc-target":
		if len(args) != 2 {
			return true, errors.New("missing device address")
		}
		target, cached, err := pc.TargetInfo(args[1])
		if err != nil {
			return true, err
		}
		return true, json.NewEncoder(os.Stdout).Encode(struct {
			Target string
			Cached bool
		}{target, cached})
	case "--pc-code", "--pc-refresh-code", "--pc-data", "--pc-forget", "--pc-view":
	default:
		return false, nil
	}
	dir, err := pc.Directory()
	if err != nil {
		return true, err
	}
	if args[0] == "--pc-code" || args[0] == "--pc-refresh-code" {
		code, err := identity.PairCode(filepath.Dir(dir), args[0] == "--pc-refresh-code")
		if err == nil {
			fmt.Println(code)
		}
		return true, err
	}
	if args[0] == "--pc-data" {
		tables, err := pc.Read(dir)
		if err != nil {
			return true, err
		}
		ifaces, err := lan.Interfaces()
		if err != nil {
			return true, err
		}
		ips := []string{}
		for _, v := range ifaces {
			ips = append(ips, v.Addr().String())
		}
		return true, json.NewEncoder(os.Stdout).Encode(struct {
			pc.Tables
			IPs []string
		}{tables, ips})
	}
	if len(args) != 2 {
		return true, errors.New("missing device address")
	}
	target, err := lan.ParseTarget(args[1])
	if err != nil {
		return true, err
	}
	if args[0] == "--pc-forget" {
		return true, identity.Unbind(filepath.Dir(dir), nodes.Store(dir), target)
	}
	return true, view(dir, target)
}

// The UI sends the password and user input on stdin; stdout is exclusively the IVF stream.
func view(dir string, target lan.Target) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	input := bufio.NewReader(os.Stdin)
	var password string
	if err := wire.Read(input, &password); err != nil {
		return err
	}
	endpoint, local, err := target.Route(ctx)
	if err != nil {
		return err
	}
	c, err := pc.Open(ctx, target, endpoint, local, nodes.Store(dir), password, true, 0, func(s string) { event("status", s) })
	if err != nil {
		return err
	}
	defer c.Close()
	header, err := pc.ReadVideoHeader(c.Reader)
	if err != nil {
		return err
	}
	c.SetDeadline(time.Time{})
	end, err := pc.Start(dir, target.String(), c.IP, "out", c.Status.Peer)
	if err != nil {
		return err
	}
	defer func() {
		if err := end(); err != nil {
			event("error", err.Error())
		}
	}()
	json.NewEncoder(os.Stderr).Encode(map[string]any{"event": "view", "width": c.Status.Width, "height": c.Status.Height, "keypad": c.Status.Keypad, "text": c.IP})
	var disconnected atomic.Bool
	go func() {
		defer c.Close()
		for {
			var ev wire.Input
			if wire.Read(input, &ev) != nil {
				return
			}
			if ev.Type == "disconnect" {
				disconnected.Store(true)
			}
			c.SetWriteDeadline(time.Now().Add(4 * time.Second))
			if wire.Send(c, &ev) != nil || ev.Type == "disconnect" {
				return
			}
		}
	}()
	if _, err := os.Stdout.Write(header[:]); err != nil {
		return err
	}
	_, err = io.Copy(os.Stdout, c.Reader)
	if disconnected.Load() || ctx.Err() != nil {
		return nil
	}
	return err
}
