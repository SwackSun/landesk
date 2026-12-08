package identity

import (
	"cpz.local/landesk/internal/lan"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"cpz.local/landesk/internal/nodes"
)

// Pairing codes and controller grants change in one locked file replacement.
type Grant struct {
	Host       string
	Controller string
}

type pairState struct {
	Code        string
	Controllers map[string]Grant
	Attempts    int
	Window      time.Time
}

func pairFile(dir string, edit func(*pairState) (bool, error)) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return nodes.WithFileLock(filepath.Join(dir, ".pairing-v2.lock"), func() error {
		path := filepath.Join(dir, "pairing-v2.json")
		data, err := os.ReadFile(path)
		var state pairState
		fresh := os.IsNotExist(err)
		if fresh {
			state.Controllers = map[string]Grant{}
			state.Code, err = newCode("")
		} else if err == nil {
			err = json.Unmarshal(data, &state)
			if err == nil && (!validPassword(state.Code) || state.Controllers == nil) {
				return errors.New("invalid pairing state")
			}
		}
		if err != nil {
			return err
		}
		changed, err := edit(&state)
		if err != nil || (!changed && !fresh) {
			return err
		}
		f, err := os.CreateTemp(dir, ".pairing-v2-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		if err = json.NewEncoder(f).Encode(state); err == nil {
			err = f.Sync()
		}
		closed := f.Close()
		if err != nil {
			return err
		}
		if closed != nil {
			return closed
		}
		return os.Rename(f.Name(), path)
	})
}

func PairCode(dir string, refresh bool) (code string, err error) {
	err = pairFile(dir, func(s *pairState) (bool, error) {
		if refresh {
			next, e := newCode(s.Code)
			if e != nil {
				return false, e
			}
			s.Code = next
		}
		code = s.Code
		return refresh, nil
	})
	return
}

func Trusted(dir, addr string, pair Grant) bool {
	ok := false
	err := pairFile(dir, func(s *pairState) (bool, error) {
		ok = pair.Controller != "" && s.Controllers[addr] == pair
		return false, nil
	})
	return err == nil && ok
}

// Resume keeps a paired controller working when DHCP changes its source address.
func resume(dir, addr string, identity Grant) (bool, error) {
	known := false
	err := pairFile(dir, func(s *pairState) (bool, error) {
		if existing, ok := s.Controllers[addr]; ok {
			known = existing == identity
			return false, nil
		}
		for previous, grant := range s.Controllers {
			if grant == identity {
				known = true
				delete(s.Controllers, previous)
				s.Controllers[addr] = grant
				return true, nil
			}
		}
		return false, nil
	})
	return known, err
}

func Unbind(dir string, store nodes.Store, target lan.Target) error {
	return store.Unbind(target, func(controller string) error {
		return pairFile(dir, func(s *pairState) (bool, error) {
			changed := false
			for address, grant := range s.Controllers {
				if grant.Controller == controller {
					delete(s.Controllers, address)
					changed = true
				}
			}
			return changed, nil
		})
	})
}

func reserveCode(dir string) (code string, err error) {
	err = pairFile(dir, func(s *pairState) (bool, error) {
		now := time.Now()
		if now.Before(s.Window) || now.Sub(s.Window) >= time.Minute {
			s.Window = now
			s.Attempts = 0
		}
		if s.Attempts >= 8 {
			return false, errors.New("Too many pairing attempts. Try again in a minute.")
		}
		s.Attempts++
		code = s.Code
		return true, nil
	})
	return
}

func grant(dir, addr string, pair Grant, used string) error {
	return pairFile(dir, func(s *pairState) (bool, error) {
		if s.Code != used {
			return false, errors.New("Pairing code changed. Enter the current code.")
		}
		next, err := newCode(used)
		if err != nil {
			return false, err
		}
		for address, grant := range s.Controllers {
			if grant == pair {
				delete(s.Controllers, address)
			}
		}
		s.Controllers[addr] = pair
		s.Code = next
		return true, nil
	})
}
