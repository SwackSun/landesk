package nodes

import (
	"golang.org/x/sys/unix"
	"os"
)

func lockFile(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX) }

func lockedElsewhere(f *os.File) bool {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == unix.EWOULDBLOCK
}

// The Zero stores credentials inside the owner's private configuration directory.
func seal(password string) ([]byte, error) { return []byte(password), nil }
func unseal(data []byte) (string, error)   { return string(data), nil }
