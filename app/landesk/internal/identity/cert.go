package identity

import (
	"cpz.local/landesk/internal/nodes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

func Certificate(app string) (tls.Certificate, string, error) {
	var empty tls.Certificate
	dir, e := os.UserConfigDir()
	if e != nil {
		return empty, "", e
	}
	return CertificateAt(filepath.Join(dir, app))
}

func CertificateAt(dir string) (tls.Certificate, string, error) {
	return certificateAt(dir, x509.ExtKeyUsageServerAuth)
}

func ZeroControllerCertificate() (tls.Certificate, string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return tls.Certificate{}, "", err
	}
	app := "landesk-cpz"
	if runtime.GOOS == "windows" {
		app = "LANDesk"
	}
	return certificateAt(filepath.Join(dir, app, "controller"), x509.ExtKeyUsageClientAuth)
}

func certificateAt(dir string, usage x509.ExtKeyUsage) (tls.Certificate, string, error) {
	var empty tls.Certificate
	if e := os.MkdirAll(dir, 0700); e != nil {
		return empty, "", e
	}
	path := filepath.Join(dir, "identity")
	var seed []byte
	e := nodes.WithFileLock(filepath.Join(dir, ".identity.lock"), func() error {
		data, err := os.ReadFile(path)
		if err == nil {
			seed = data
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		seed = make([]byte, ed25519.SeedSize)
		if _, err = rand.Read(seed); err != nil {
			return err
		}
		f, err := os.CreateTemp(dir, ".identity-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		if _, err = f.Write(seed); err == nil {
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
	if e != nil {
		return empty, "", e
	}
	if len(seed) != ed25519.SeedSize {
		return empty, "", errors.New("invalid host identity")
	}
	key := ed25519.NewKeyFromSeed(seed)
	pub := key.Public().(ed25519.PublicKey)
	now := time.Now()
	tmpl := x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: "Zero LAN desktop"}, NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(1, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
	der, e := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, pub, key)
	if e != nil {
		return empty, "", e
	}
	cert, e := x509.ParseCertificate(der)
	if e != nil {
		return empty, "", e
	}
	fp := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, hex.EncodeToString(fp[:]), nil
}
