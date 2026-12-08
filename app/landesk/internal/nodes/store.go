// Package nodes stores a controller's verified peers separately from its host identity.
package nodes

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"cpz.local/landesk/internal/lan"
)

type Store string
type Record struct {
	Paired        bool   `json:",omitempty"`
	ControllerPin string `json:",omitempty"`
	Pending       bool   `json:",omitempty"` // Address saved before the first verified login.
	Pin           string
	Secret        []byte
	UACSecret     []byte `json:",omitempty"`
}

func (r Record) Password() (string, error) {
	if len(r.Secret) == 0 {
		return "", nil
	}
	return unseal(r.Secret)
}
func (s Store) records() (map[string]Record, error) {
	entries := make(map[string]Record)
	data, err := os.ReadFile(filepath.Join(string(s), "nodes.json"))
	if os.IsNotExist(err) {
		return entries, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &entries); err != nil || entries == nil {
		return nil, errors.New("invalid saved nodes file")
	}
	return entries, nil
}
func legacyName(t lan.Target) string {
	ip, err := netip.ParseAddr(t.Host)
	if err != nil || !ip.Is4() {
		return ""
	}
	if runtime.GOOS == "windows" {
		if t.Port == lan.Port {
			return t.Host
		}
		return ""
	}
	if t.Port == 21119 {
		return t.Host
	}
	return netip.AddrPortFrom(ip, t.Port).String()
}
func (s Store) read(entries map[string]Record, t lan.Target) (Record, error) {
	r, ok := entries[t.String()]
	if !ok || (r.Pending && r.Pin == "" && len(r.Secret) == 0 && len(r.UACSecret) == 0) {
		name := legacyName(t)
		if name == "" {
			return r, nil
		}
		data, err := os.ReadFile(filepath.Join(string(s), name))
		if os.IsNotExist(err) {
			return r, nil
		}
		if err != nil {
			return Record{}, err
		}
		r.Pin = strings.TrimSpace(string(data))
	}
	pin, err := hex.DecodeString(r.Pin)
	if err != nil || len(pin) != sha256.Size {
		return Record{}, errors.New("invalid saved host fingerprint")
	}
	return r, nil
}
func (s Store) Load(t lan.Target) (Record, error) {
	entries, err := s.records()
	if err != nil {
		return Record{}, err
	}
	return s.read(entries, t)
}
func (s Store) List() ([]string, error) {
	entries, err := s.records()
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for key := range entries {
		t, err := lan.ParseTarget(key)
		if err != nil || t.String() != key {
			return nil, errors.New("invalid saved address")
		}
		names[key] = true
	}
	files, err := os.ReadDir(string(s))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		ip, err := lan.Endpoint(f.Name())
		if err != nil || f.IsDir() {
			continue
		}
		if runtime.GOOS != "windows" && !strings.Contains(f.Name(), ":") {
			ip = netip.AddrPortFrom(ip.Addr(), 21119)
		}
		t := lan.Target{Host: ip.Addr().String(), Port: ip.Port()}
		if legacyName(t) == f.Name() {
			names[t.String()] = true
		}
	}
	var list []string
	for k := range names {
		list = append(list, k)
	}
	sort.Strings(list)
	return list, nil
}

// HoldActivity keeps a private marker locked while a desktop session exists.
func HoldActivity(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockFile(f); err != nil {
		f.Close()
		os.Remove(path)
		return nil, err
	}
	return func() { f.Close(); os.Remove(path) }, nil
}
func ActivityHeld(path string) bool {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	return lockedElsewhere(f)
}

// WithFileLock serializes read/modify/write operations across desktop processes.
func WithFileLock(path string, update func() error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = lockFile(f); err != nil {
		return err
	}
	return update()
}
func (s Store) change(edit func(map[string]Record) error) error {
	return WithFileLock(filepath.Join(string(s), ".nodes.lock"), func() error {
		entries, err := s.records()
		if err != nil {
			return err
		}
		if err = edit(entries); err != nil {
			return err
		}
		tmp, err := os.CreateTemp(string(s), ".nodes-")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		if err = json.NewEncoder(tmp).Encode(entries); err == nil {
			err = tmp.Sync()
		}
		closeErr := tmp.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		return os.Rename(tmp.Name(), filepath.Join(string(s), "nodes.json"))
	})
}

// Remember adds an address without trusting a host key or replacing credentials.
func (s Store) Remember(t lan.Target) error { return s.RememberController(t, "") }
func (s Store) RememberController(t lan.Target, controllerPin string) error {
	return s.change(func(entries map[string]Record) error {
		if r, exists := entries[t.String()]; exists {
			if controllerPin != "" {
				r.ControllerPin = controllerPin
				entries[t.String()] = r
			}
			return nil
		}
		current, err := s.read(entries, t)
		if err != nil {
			return err
		}
		if current.Pin == "" {
			current.Pending = true
		}
		current.ControllerPin = controllerPin
		entries[t.String()] = current
		return nil
	})
}

func (s Store) Save(t lan.Target, pin, password string) error {
	return s.SavePassword(t, pin, password, false)
}

func (s Store) SavePassword(t lan.Target, pin, password string, uac bool) error {
	return s.change(func(entries map[string]Record) error {
		current, err := s.read(entries, t)
		if err != nil {
			return err
		}
		if current.Pin != "" && current.Pin != pin {
			return errors.New("saved host fingerprint changed")
		}
		secret, err := seal(password)
		if err != nil {
			return fmt.Errorf("save credential: %w", err)
		}
		current.Pending = false
		current.Pin = pin
		if uac {
			current.UACSecret = secret
		} else {
			current.Secret = secret
		}
		entries[t.String()] = current
		return nil
	})
}

// SavePair replaces only the outbound grant observed when the handshake began.
func (s Store) SavePair(t lan.Target, previous, pin string) error {
	return s.change(func(entries map[string]Record) error {
		current, err := s.read(entries, t)
		if err != nil {
			return err
		}
		if current.Pin != previous && !(current.Paired && current.Pin == pin) {
			return errors.New("device record changed during pairing")
		}
		current.Pin = pin
		current.Pending = false
		current.Paired = true
		current.Secret = nil
		current.UACSecret = nil
		entries[t.String()] = current
		return nil
	})
}
func (s Store) Forget(t lan.Target) error {
	return s.Unbind(t, nil)
}
func (s Store) Unbind(t lan.Target, revoke func(string) error) error {
	return s.change(func(entries map[string]Record) error {
		entry, found := entries[t.String()]
		if revoke != nil && entry.ControllerPin != "" {
			if err := revoke(entry.ControllerPin); err != nil {
				return err
			}
		}
		if name := legacyName(t); name != "" {
			err := os.Remove(filepath.Join(string(s), name))
			if err == nil {
				found = true
			} else if !os.IsNotExist(err) {
				return err
			}
		}
		if !found {
			return os.ErrNotExist
		}
		delete(entries, t.String())
		return nil
	})
}
