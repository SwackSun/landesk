package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"cpz.local/landesk/internal/wire"
	"golang.org/x/sys/unix"
)

// Each row follows MSC_SCAN (four column bits) from the TCA8418 device tree.
var rows = [...]string{"234567890", "qwertyuiop", "asdfghjkl", "  zxcvbnm", "    1"}

const defaultKeys = "fzxcbn"

var actions = [...]string{"Move up", "Move left", "Move down", "Move right", "Left button", "Right button"}

func physicalKey(scan int) byte {
	if scan < 0 || scan>>4 >= len(rows) {
		return 0
	}
	row, col := rows[scan>>4], scan&15
	if col >= len(row) || row[col] == ' ' {
		return 0
	}
	return row[col]
}

func validBindings(s string) bool {
	if len(s) != len(actions) {
		return false
	}
	for i, k := range s {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz0123456789", k) || strings.ContainsRune(s[:i], k) {
			return false
		}
	}
	return true
}
func bindings() (string, error) {
	b, err := os.ReadFile(filepath.Join(hostDir, "fn-keys"))
	if os.IsNotExist(err) {
		return defaultKeys, nil
	}
	s := strings.TrimSpace(string(b))
	if err == nil && !validBindings(s) {
		err = errors.New("invalid saved Fn keys")
	}
	return s, err
}
func settings(r *bufio.Reader) error {
	keys, err := bindings()
	if err != nil {
		return err
	}
	for {
		fmt.Print("\033[2J\033[HFn mouse settings\n")
		for i, label := range actions {
			fmt.Printf("%d  %-13s Fn+%s\n", i+1, label, strings.ToUpper(keys[i:i+1]))
		}
		choice, err := prompt(r, "1-6 edit, D defaults, Enter/Esc back: ")
		if errors.Is(err, errMenuBack) {
			return nil
		}
		if err != nil {
			return err
		}
		if choice == "" {
			return nil
		}
		next := defaultKeys
		if !strings.EqualFold(choice, "d") {
			n, err := strconv.Atoi(choice)
			if err != nil || n < 1 || n > len(actions) {
				continue
			}
			k, err := prompt(r, "Letter or digit (Esc back): ")
			if errors.Is(err, errMenuBack) {
				continue
			}
			if err != nil {
				return err
			}
			k = strings.ToLower(k)
			if len(k) != 1 || !strings.Contains("abcdefghijklmnopqrstuvwxyz0123456789", k) {
				continue
			}
			buf := []byte(keys)
			if other := strings.Index(keys, k); other >= 0 {
				buf[other] = buf[n-1]
			}
			buf[n-1] = k[0]
			next = string(buf)
		}
		path := filepath.Join(hostDir, "fn-keys")
		if err = os.WriteFile(path+".new", []byte(next+"\n"), 0600); err != nil {
			return err
		}
		if err = os.Rename(path+".new", path); err != nil {
			return err
		}
		keys = next
	}
}

func physicalForeground() bool {
	group, err := unix.IoctlGetInt(0, unix.TIOCGPGRP)
	if err != nil || group != unix.Getpgrp() {
		return false
	}
	active, err := os.ReadFile("/sys/class/tty/tty0/active")
	if err != nil {
		return false
	}
	tty := "/dev/" + strings.TrimSpace(string(active))
	sameTerminal := func(path string) bool {
		a, err := os.Stdin.Stat()
		if err != nil {
			return false
		}
		b, err := os.Stat(path)
		return err == nil && os.SameFile(a, b)
	}
	if sameTerminal(tty) {
		return true
	}
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return false
	}
	clients, err := exec.Command("tmux", "list-clients", "-F", "#{client_tty} #{pane_id} #{pane_tty}").Output()
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(clients), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == tty && fields[1] == pane && sameTerminal(fields[2]) {
			return true
		}
	}
	return false
}

var virtualKeys = map[int]int{
	1: 27, 14: 8, 15: 9, 28: 13, 29: 17, 42: 16, 56: 18, 57: 32, 87: 122, 88: 123,
	99: 44, 102: 36, 103: 38, 104: 33, 105: 37, 106: 39, 107: 35, 108: 40, 109: 34, 110: 45, 111: 46,
	113: 173, 114: 174, 115: 175, 138: 47, 163: 176, 164: 179, 165: 177,
}
var symbols = map[int]rune{26: '!', 27: '@', 39: '#', 40: '$', 41: '%', 43: '^', 51: '&', 52: '*', 53: '(', 94: ')', 55: '~', 69: '`', 70: '_', 71: '-', 72: '+', 73: '=', 74: '[', 75: ']', 76: '{', 77: '}', 79: ';', 80: ':', 81: '\'', 82: '"', 83: '<', 85: '>', 86: '\\', 89: '|', 90: ',', 91: '.', 92: '/', 93: '?'}

func vk(code int) int {
	switch {
	case code >= 2 && code <= 11:
		return int("1234567890"[code-2])
	case code >= 16 && code <= 25:
		return int("QWERTYUIOP"[code-16])
	case code >= 30 && code <= 38:
		return int("ASDFGHJKL"[code-30])
	case code >= 44 && code <= 50:
		return int("ZXCVBNM"[code-44])
	case code >= 59 && code <= 68:
		return 112 + code - 59
	}
	return virtualKeys[code]
}

type keyEvent struct{ scan, code, value int }
type keypad struct {
	keys       string
	w, h, x, y int
	fn, ctrl   bool
	held       map[int]int
}

func (k *keypad) move(w io.Writer) error {
	var dx, dy int
	for _, action := range k.held {
		switch action {
		case 0:
			dy--
		case 1:
			dx--
		case 2:
			dy++
		case 3:
			dx++
		}
	}
	if dx == 0 && dy == 0 {
		return nil
	}
	step := max(1, k.w/100)
	k.x = min(k.w-1, max(0, k.x+dx*step))
	k.y = min(k.h-1, max(0, k.y+dy*step))
	return wire.Send(w, wire.Input{Type: "mouse", X: k.x, Y: k.y})
}

func (k *keypad) handle(w io.Writer, e keyEvent) error {
	if e.code == 389 {
		k.fn = e.value != 0
		return nil
	} // KEY_DVD is the driver's active Fn layer.
	if e.code == 29 {
		k.ctrl = e.value != 0
	}
	if k.ctrl && e.value == 1 && (e.code == 46 || symbols[e.code] == ']') {
		return io.EOF
	}
	action, held := k.held[e.scan]
	if !held && k.fn && e.value == 1 {
		action = strings.IndexByte(k.keys, physicalKey(e.scan))
		if action >= 0 {
			held = true
			k.held[e.scan] = action
		}
	}
	if held {
		if e.value == 2 {
			return nil
		}
		if e.value == 0 {
			delete(k.held, e.scan)
		}
		if action < 4 {
			if e.value == 1 {
				return k.move(w)
			}
			return nil
		}
		mask := 9 + (action-4)*8
		if e.value == 0 {
			mask++
		}
		return wire.Send(w, wire.Input{Type: "mouse", Mask: mask, X: k.x, Y: k.y})
	}
	if key := vk(e.code); key != 0 {
		return wire.Send(w, wire.Input{Type: "vkey", Key: key, Mask: min(1, e.value)})
	}
	if ch := symbols[e.code]; ch != 0 && e.value != 0 {
		return wire.Send(w, wire.Input{Type: "text", Text: string(ch)})
	}
	if (e.code == 224 || e.code == 225) && e.value == 1 {
		adjustBrightness(e.code == 225)
	}
	return nil
}

// These two board shortcuts adjust the panel and have no Windows virtual key.
func adjustBrightness(up bool) {
	const root = "/sys/class/backlight/backlight/"
	read := func(name string) (int, error) {
		b, e := os.ReadFile(root + name)
		if e != nil {
			return 0, e
		}
		return strconv.Atoi(strings.TrimSpace(string(b)))
	}
	cur, e := read("brightness")
	if e != nil {
		return
	}
	limit, e := read("max_brightness")
	if e != nil {
		return
	}
	step := max(1, limit/10)
	if !up {
		step = -step
	}
	_ = os.WriteFile(root+"brightness", []byte(strconv.Itoa(min(limit, max(0, cur+step)))), 0)
}

func boardControl(ctx context.Context, exe string, w io.Writer, d wire.Status) error {
	keys, err := bindings()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, filepath.Join(filepath.Dir(exe), "cpz-keypad"))
	cmd.Stderr = sessionLog.Writer()
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return err
	}
	if err = cmd.Start(); err != nil {
		cancel()
		return err
	}
	defer func() { cancel(); cmd.Wait() }()
	events := make(chan keyEvent)
	go func() {
		defer close(events)
		r := bufio.NewReader(pipe)
		for {
			var e keyEvent
			if _, err := fmt.Fscan(r, &e.scan, &e.code, &e.value); err != nil {
				return
			}
			select {
			case events <- e:
			case <-ctx.Done():
				return
			}
		}
	}()
	k := keypad{keys: keys, w: d.Width, h: d.Height, x: d.Width / 2, y: d.Height / 2, held: make(map[int]int)}
	repeat := time.NewTicker(45 * time.Millisecond)
	defer repeat.Stop()
	focus := time.NewTicker(400 * time.Millisecond)
	defer focus.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-focus.C:
			if !physicalForeground() {
				return nil
			}
		case <-repeat.C:
			if err = k.move(w); err != nil {
				return err
			}
		case e, ok := <-events:
			if !ok {
				return errors.New("CardputerZero keypad disconnected")
			}
			err = k.handle(w, e)
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
		}
	}
}
