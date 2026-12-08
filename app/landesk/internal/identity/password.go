package identity

import (
	"crypto/rand"
	"math/big"
	"strings"
)

const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func validPassword(s string) bool {
	if len(s) != 6 || strings.Trim(s, alphabet) != "" {
		return false
	}
	return strings.ContainsAny(s, alphabet[:26]) && strings.ContainsAny(s, alphabet[26:])
}

func newCode(old string) (string, error) {
	var pass [6]byte
	for !validPassword(string(pass[:])) || string(pass[:]) == old {
		for i := range pass {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
			if err != nil {
				return "", err
			}
			pass[i] = alphabet[n.Int64()]
		}
	}
	return string(pass[:]), nil
}
