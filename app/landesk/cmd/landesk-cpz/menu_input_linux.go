package main

import (
	"bufio"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

const (
	keyUp rune = -1 - iota
	keyDown
	keyLeft
	keyRight
	keyIgnored
)

var errMenuBack = errors.New("canceled")

// A connection subprocess uses this status to return to the target picker.
const menuBackExit = 20

// A launcher may reuse a PTY left in raw mode by an interrupted session.
func prepareConsole() (func(), error) {
	original, err := unix.IoctlGetTermios(0, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	state := *original
	state.Oflag |= unix.OPOST | unix.ONLCR
	state.Oflag &^= unix.OCRNL | unix.ONLRET
	state.Iflag &^= unix.INLCR | unix.IGNCR | unix.IXON
	state.Iflag |= unix.ICRNL
	state.Lflag |= unix.ISIG | unix.ICANON | unix.ECHO
	if err := unix.IoctlSetTermios(0, unix.TCSETS, &state); err != nil {
		return nil, err
	}
	return func() { unix.IoctlSetTermios(0, unix.TCSETS, original) }, nil
}

func inputReady(r *bufio.Reader, timeout int) (bool, error) {
	if r.Buffered() > 0 {
		return true, nil
	}
	fds := []unix.PollFd{{Fd: 0, Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, timeout)
		if !errors.Is(err, unix.EINTR) {
			return n > 0, err
		}
	}
}

// A lone Escape goes back. Consume terminal key sequences as single events.
func menuKey(r *bufio.Reader) (rune, error) {
	k, _, err := r.ReadRune()
	if err != nil || k != 27 {
		return k, err
	}
	ready, err := inputReady(r, 100)
	if !ready || err != nil {
		return k, err
	}
	prefix, err := r.Peek(1)
	if err != nil || (prefix[0] != '[' && prefix[0] != 'O') {
		return k, err
	}
	r.Discard(1)
	for {
		ready, err := inputReady(r, 100)
		if !ready || err != nil {
			return keyIgnored, err
		}
		b, err := r.ReadByte()
		if err != nil {
			return keyIgnored, err
		}
		if b >= 'A' && b <= 'D' {
			return [...]rune{keyUp, keyDown, keyRight, keyLeft}[b-'A'], nil
		}
		if b < 0x20 || b >= 0x40 {
			return keyIgnored, nil
		}
	}
}

func menuLine(r *bufio.Reader, label string, hidden bool) (string, error) {
	return editMenuLine(r, label, hidden, "")
}

func editMenuLine(r *bufio.Reader, label string, hidden bool, initial string) (string, error) {
	state, err := term.MakeRaw(0)
	if err != nil {
		return "", err
	}
	defer term.Restore(0, state)
	fmt.Print(label)
	defer fmt.Print("\r\n")
	value := []rune(initial)
	if !hidden {
		fmt.Print(initial)
	}
	defer func() { clear(value) }()
	for {
		k, err := menuKey(r)
		if err != nil {
			return "", err
		}
		switch k {
		case 27, 3:
			return "", errMenuBack
		case '\r', '\n':
			return string(value), nil
		case 8, 127, 21:
			n := 1
			if k == 21 {
				n = len(value)
			}
			for ; n > 0 && len(value) > 0; n-- {
				value[len(value)-1] = 0
				value = value[:len(value)-1]
				if !hidden {
					fmt.Print("\b \b")
				}
			}
		default:
			if k >= ' ' {
				value = append(value, k)
				if !hidden {
					fmt.Printf("%c", k)
				}
			}
		}
	}
}

func prompt(r *bufio.Reader, label string) (string, error) {
	value, err := menuLine(r, label, false)
	return strings.TrimSpace(value), err
}
