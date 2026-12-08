package main

import (
	"bufio"
	"cpz.local/landesk/internal/identity"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/nodes"
	"golang.org/x/term"
)

type ipEditor struct {
	octets [4]byte
	column int
	digits int
}

func (ip *ipEditor) key(k rune) bool {
	n := &ip.octets[ip.column]
	switch k {
	case 'z', 'Z', keyLeft:
		ip.column = (ip.column + 3) % 4
	case 'c', 'C', '.', keyRight:
		ip.column = (ip.column + 1) % 4
	case 8, 127:
		*n /= 10
		if ip.digits > 0 {
			ip.digits--
		}
		return true
	default:
		if k < '0' || k > '9' {
			return false
		}
		value := int(k - '0')
		if ip.digits > 0 && ip.digits < 3 {
			value += int(*n) * 10
		} else {
			ip.digits = 0
		}
		ip.digits++
		if value > 255 {
			value, ip.digits = 0, 0
		}
		*n = byte(value)
		return true
	}
	ip.digits = 0
	return true
}

func (ip ipEditor) draw() {
	for i, value := range ip.octets {
		if i != 0 {
			fmt.Print(".")
		}
		if i == ip.column {
			fmt.Printf("\033[7m%3d\033[0m", value)
		} else {
			fmt.Printf("%3d", value)
		}
	}
}

// Rows exceeding the physical terminal height scroll with the selection.
func drawConnections(history []string, selected int, status string, canRetry bool) {
	width, height, err := term.GetSize(0)
	if err != nil || height < 1 || width < 1 {
		width, height = 40, 13
	}
	page := max(1, height-7)
	first := max(0, min(selected-page/2, len(history)-page))
	fmt.Print("\033[2J\033[HConnect to PC")
	if len(history) == 0 {
		fmt.Println("\nNo saved addresses")
	} else {
		fmt.Printf("   %d/%d\n", selected+1, len(history))
	}
	for i := first; i < min(len(history), first+page); i++ {
		mark := "  "
		if i == selected {
			mark = "> "
		}
		address := history[i]
		room := max(1, width-3)
		if len(address) > room && room > 5 {
			tail := (room - 3) / 2
			address = address[:room-3-tail] + "..." + address[len(address)-tail:]
		}
		fmt.Printf("%s%.*s\n", mark, room, address)
	}
	if len(history) > 0 {
		fmt.Println("Up/Down select   Enter/Connect")
		fmt.Println("A/Add   D/Delete   E/Edit")
	} else {
		fmt.Println("A/Add")
	}
	fmt.Println("Esc/Back   Ctrl+C/End control")
	if canRetry {
		fmt.Println("R/Retry last address")
	}
	fmt.Printf("%.*s", max(1, 2*width-1), status)
}

func readConnectionKey(r *bufio.Reader) (rune, error) {
	state, err := term.MakeRaw(0)
	if err != nil {
		return 0, err
	}
	k, readErr := menuKey(r)
	return k, errors.Join(readErr, term.Restore(0, state))
}

func chooseAddressType(r *bufio.Reader) (bool, error) {
	domain := false
	for {
		fmt.Print("\033[2J\033[HAdd address\n")
		if domain {
			fmt.Println("  IP\n> Domain")
		} else {
			fmt.Println("> IP\n  Domain")
		}
		fmt.Print("Up/Down select   Enter/OK\nI/IP   D/Domain   Esc/Back")
		k, err := readConnectionKey(r)
		if err != nil {
			return false, err
		}
		switch k {
		case 3, 27:
			return false, errMenuBack
		case keyUp, keyDown, 'f', 'F', 'x', 'X':
			domain = !domain
		case 'i', 'I':
			return false, nil
		case 'd', 'D':
			return true, nil
		case '\r', '\n':
			return domain, nil
		}
	}
}

func editConnection(r *bufio.Reader, node lan.Target, domain bool) (lan.Target, error) {
	if domain {
		value := node.Host
		status := ""
		for {
			fmt.Print("\033[2J\033[HDomain name\nEnter/Connect   Esc/Back   Ctrl+U clear\n", status)
			input, err := editMenuLine(r, "> ", false, value)
			if err != nil {
				return node, err
			}
			value = strings.TrimSpace(input)
			t, err := lan.ParseTarget(value)
			_, ipErr := netip.ParseAddr(t.Host)
			if err == nil && !strings.Contains(value, ":") && ipErr != nil {
				node.Host = t.Host
				return node, nil
			}
			status = "Enter a DNS name without a port.\n"
		}
	}
	addr, err := netip.ParseAddr(node.Host)
	if err != nil || !addr.Is4() {
		return node, errors.New("invalid IPv4 address")
	}
	ip := ipEditor{octets: addr.As4()}
	for {
		fmt.Print("\033[2J\033[HIP address\n> ")
		ip.draw()
		fmt.Print("\nLeft/Right segment   0-9 edit\nEnter/Connect   Esc/Back")
		k, err := readConnectionKey(r)
		if err != nil {
			return node, err
		}
		switch k {
		case 3, 27:
			return node, errMenuBack
		case '\r', '\n':
			node.Host = netip.AddrFrom4(ip.octets).String()
			return node, nil
		default:
			ip.key(k)
		}
	}
}

func connectionScreen(r *bufio.Reader) error {
	config, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	store := nodes.Store(filepath.Join(config, "cpz-control", "devices"))
	if err = os.MkdirAll(string(store), 0700); err != nil {
		return err
	}
	history, err := store.List()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	selected := 0
	status := ""
	var retryTarget lan.Target
	var retryPrevious string
	for {
		drawConnections(history, selected, status, retryTarget.Host != "")
		k, err := readConnectionKey(r)
		if err != nil {
			return err
		}
		var node lan.Target
		var replace string
		switch k {
		case 'r', 'R':
			if retryTarget.Host == "" {
				continue
			}
			node, replace = retryTarget, retryPrevious
		case 3, 27, 'q', 'Q':
			return nil
		case 'f', 'F', keyUp, 'x', 'X', keyDown:
			retryTarget = lan.Target{}
			if len(history) > 0 {
				step := 1
				if k == keyUp || k == 'f' || k == 'F' {
					step = -1
				}
				selected = (selected + len(history) + step) % len(history)
			}
			status = ""
			continue
		case 'a', 'A':
			retryTarget, status = lan.Target{}, ""
			domain, err := chooseAddressType(r)
			if errors.Is(err, errMenuBack) {
				continue
			}
			if err != nil {
				return err
			}
			node = lan.Target{Port: lan.Port}
			if !domain {
				node.Host = "192.168.1.1"
			}
			node, err = editConnection(r, node, domain)
			if errors.Is(err, errMenuBack) {
				continue
			}
			if err != nil {
				return err
			}
		case 'd', 'D', 'e', 'E', '\r', '\n':
			retryTarget, status = lan.Target{}, ""
			if len(history) == 0 {
				status = "Press A to add an address"
				continue
			}
			node, err = lan.ParseTarget(history[selected])
			if err != nil {
				return err
			}
			if k == 'd' || k == 'D' {
				if err = identity.Unbind(hostDir, store, node); err != nil && !os.IsNotExist(err) {
					status = err.Error()
					continue
				}
				history, err = store.List()
				if err != nil {
					return err
				}
				selected = max(0, min(selected, len(history)-1))
				status = "Address deleted"
				continue
			}
			if k == 'e' || k == 'E' {
				replace = node.String()
				_, ipErr := netip.ParseAddr(node.Host)
				node, err = editConnection(r, node, ipErr != nil)
				if errors.Is(err, errMenuBack) {
					continue
				}
				if err != nil {
					return err
				}
			}
		default:
			continue
		}
		fmt.Printf("\033[2J\033[HConnecting to %s ...\n", node.String())
		args := []string{"connect", "--target", node.String()}
		if replace != "" && replace != node.String() {
			args = append(args, "--replace", replace)
		}
		cmd := exec.Command(exe, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		runErr := cmd.Run()
		if runErr == nil {
			return nil
		}
		status = "Failed: " + runErr.Error()
		retryTarget, retryPrevious = node, replace
		var exited *exec.ExitError
		if errors.As(runErr, &exited) {
			if exited.ExitCode() == menuBackExit {
				status = ""
				retryTarget = lan.Target{}
			} else if msg := sessionError(filepath.Join(config, "landesk-cpz", "connect.log")); msg != "" {
				status = "Failed: " + msg
			}
		}
		// Authentication may have saved an address before a later playback error.
		history, err = store.List()
		if err != nil {
			return err
		}
		if index := slices.Index(history, node.String()); index >= 0 {
			selected = index
			// A playback failure can arrive after the edited address was saved.
			if slices.Index(history, retryPrevious) < 0 {
				retryPrevious = ""
			}
		} else {
			selected = max(0, min(selected, len(history)-1))
		}
	}
}

func sessionError(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > 2048 {
		f.Seek(-2048, io.SeekEnd)
	}
	data, _ := io.ReadAll(io.LimitReader(f, 2048))
	const marker = "session ended: "
	pos := strings.LastIndex(string(data), marker)
	if pos < 0 {
		return ""
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.TrimSpace(string(data[pos+len(marker):])))
}
