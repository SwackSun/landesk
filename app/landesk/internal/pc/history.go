// Package pc stores desktop session history separately from pairing credentials.
package pc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/nodes"
	"cpz.local/landesk/internal/wire"
)

type Session struct {
	wire.Peer
	Target, IP, Role string
	Start            time.Time
	End              *time.Time
	Active           bool `json:",omitempty"`
}
type Device struct {
	wire.Peer
	Target string
	Last   *time.Time
}
type Tables struct {
	Devices  []Device
	Sessions []Session
}

func Directory() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "LANDesk", "devices")
	return dir, os.MkdirAll(dir, 0700)
}
func clean(s string) string {
	chars := []rune(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return -1
		}
		return r
	}, s))
	if len(chars) > 128 {
		chars = chars[:128]
	}
	return strings.TrimSpace(string(chars))
}
func Start(dir string, target, ip, role string, peer wire.Peer) (func() error, error) {
	entries := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(entries, 0700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(entries, ".session-")
	if err != nil {
		return nil, err
	}
	record := Session{Peer: wire.Peer{Name: clean(peer.Name), System: clean(peer.System)}, Target: target, IP: ip, Role: role, Start: time.Now()}
	path := f.Name() + ".json"
	release, err := nodes.HoldActivity(path + ".active")
	if err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	save := func(file *os.File) error {
		err := json.NewEncoder(file).Encode(record)
		closed := file.Close()
		defer os.Remove(file.Name())
		if err != nil {
			return err
		}
		if closed != nil {
			return closed
		}
		return os.Rename(file.Name(), path)
	}
	if err := save(f); err != nil {
		release()
		return nil, err
	}
	return func() error {
		defer release()
		end := time.Now()
		record.End = &end
		f, err := os.CreateTemp(entries, ".finish-")
		if err != nil {
			return err
		}
		return save(f)
	}, nil
}
func Read(dir string) (Tables, error) {
	var t Tables
	names, err := nodes.Store(dir).List()
	if err != nil {
		return t, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "sessions"))
	if err != nil && !os.IsNotExist(err) {
		return t, err
	}
	for _, file := range entries {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "sessions", file.Name()))
		if err != nil {
			return t, err
		}
		var s Session
		if err = json.Unmarshal(b, &s); err != nil {
			return t, err
		}
		s.Active = s.End == nil && nodes.ActivityHeld(filepath.Join(dir, "sessions", file.Name()+".active"))
		t.Sessions = append(t.Sessions, s)
	}
	sort.Slice(t.Sessions, func(i, j int) bool { return t.Sessions[i].Start.After(t.Sessions[j].Start) })
	latest := map[string]Device{}
	for _, s := range t.Sessions {
		d := latest[s.Target]
		if d.Last == nil {
			start := s.Start
			d.Last = &start
		}
		if d.Name == "" {
			d.Name = s.Name
		}
		if d.System == "" {
			d.System = s.System
		}
		latest[s.Target] = d
	}
	for _, name := range names {
		d := latest[name]
		d.Target = name
		t.Devices = append(t.Devices, d)
	}
	return t, nil
}
func (s Session) Duration() string {
	now := time.Now()
	if s.Active {
		s.End = &now
	}
	if s.End == nil {
		return "—"
	}
	seconds := int(s.End.Sub(s.Start).Seconds())
	if seconds < 0 {
		seconds = 0
	}
	return fmt.Sprintf("%02d:%02d:%02d", seconds/3600, seconds/60%60, seconds%60)
}
func RememberIncoming(dir, addr string) error {
	target, err := lan.ParseTarget(addr)
	if err != nil {
		return err
	}
	return nodes.Store(dir).Remember(target)
}
