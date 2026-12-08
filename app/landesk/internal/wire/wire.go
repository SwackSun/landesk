// The TLS stream starts with bounded JSON lines. After Login the host sends IVF,
// while the controller continues sending input events as JSON lines.
package wire

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
)

// ZeroClient is the on-wire ID also recognized by previously released Windows hosts.
const ZeroClient = "rdlan-cpz"

// ALPN identifies the host session before the controller selects a credential.
const (
	PairWindows   = "landesk-pair-windows-uac/2"
	PairLite      = "landesk-pair-windows-desktop/2"
	PairLinux     = "landesk-pair-linux-desktop/2"
	WindowsUAC    = "landesk-windows-uac/1"
	LinuxDesktop  = "landesk-linux-desktop/1"
	WindowsLegacy = "landesk-windows-desktop/1"
)

type Peer struct {
	Name   string `json:",omitempty"`
	System string `json:",omitempty"`
}

func LocalPeer() Peer {
	name, _ := os.Hostname()
	system := runtime.GOOS
	switch system {
	case "windows":
		system = "Windows"
	case "linux":
		system = "Linux"
	}
	return Peer{Name: name, System: system}
}

type Login struct {
	Peer
	H264           bool   `json:",omitempty"`
	HDMI1080       bool   `json:",omitempty"`
	Clipboard      uint32 `json:",omitempty"`
	ServiceDesktop bool   `json:",omitempty"`
	Client         string `json:",omitempty"`
	Profile        string
	Password       string `json:",omitempty"`
}
type Status struct {
	Peer
	H264          bool   `json:",omitempty"`
	Clipboard     uint32 `json:",omitempty"`
	Keypad        bool   `json:",omitempty"`
	Width, Height int
	Error         string
}

func (s Status) PasswordRejected() bool {
	switch s.Error {
	case "密码或显示模式不正确", "密码已刷新，请重新连接", "Invalid password or display profile", "RustDesk login: Wrong Password":
		return true
	}
	return false
}

type Input struct {
	Type            string
	Text            string
	Key, Mask, X, Y int
}

func Read(r *bufio.Reader, v any) error {
	line, err := r.ReadSlice('\n')
	if err != nil {
		return err
	}
	if len(line) > 4096 {
		return errors.New("control message too long")
	}
	return json.Unmarshal(bytes.TrimSpace(line), v)
}
func Send(w io.Writer, v any) error { return json.NewEncoder(w).Encode(v) }
func Size(profile string) (int, int, error) {
	switch profile {
	case "lcd":
		return 640, 360, nil
	case "hdmi":
		return 1280, 720, nil
	}
	return 0, 0, fmt.Errorf("unknown display profile")
}

// Map an input coordinate from the negotiated range to the current desktop.
// Both end pixels stay reachable after a resolution change.
func MapCoordinate(value, from, to int) int {
	if from <= 1 || to <= 1 {
		return 0
	}
	return (value*(to-1) + (from-1)/2) / (from - 1)
}
