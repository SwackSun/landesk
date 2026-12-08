package identity

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"

	"cpz.local/landesk/internal/wire"
	srp "github.com/ProtonMail/go-srp"
)

// The fixed public group signed by Proton is shipped with go-srp's interoperability vectors.
const signedGroup = `-----BEGIN PGP SIGNED MESSAGE-----
Hash: SHA256

W2z5HBi8RvsfYzZTS7qBaUxxPhsfHJFZpu3Kd6s1JafNrCCH9rfvPLrfuqocxWPgWDH2R8neK7PkNvjxto9TStuY5z7jAzWRvFWN9cQhAKkdWgy0JY6ywVn22+HFpF4cYesHrqFIKUPDMSSIlWjBVmEJZ/MusD44ZT29xcPrOqeZvwtCffKtGAIjLYPZIEbZKnDM1Dm3q2K/xS5h+xdhjnndhsrkwm9U9oyA2wxzSXFL+pdfj2fOdRwuR5nW0J2NFrq3kJjkRmpO/Genq1UW+TEknIWAb6VzJJJA244K/H8cnSx2+nSNZO3bbo6Ys228ruV9A8m6DhxmS+bihN3ttQ==
-----BEGIN PGP SIGNATURE-----
Version: ProtonMail
Comment: https://protonmail.com

wl4EARYIABAFAlwB1j0JEDUFhcTpUY8mAAD8CgEAnsFnF4cF0uSHKkXa1GIa
GO86yMV4zDZEZcDSJo0fgr8A/AlupGN9EdHlsrZLmTA1vhIx+rOgxdEff28N
kvNM7qIK
=q6vu
-----END PGP SIGNATURE-----`

type pairMessage struct {
	Step          string
	Public, Proof []byte `json:",omitempty"`
	Error         string `json:",omitempty"`
}

func receive(r *bufio.Reader, step string) (pairMessage, error) {
	var m pairMessage
	if err := wire.Read(r, &m); err != nil {
		return m, err
	}
	if m.Error != "" {
		return m, errors.New(m.Error)
	}
	if m.Step != step {
		return m, errors.New("invalid pairing response")
	}
	return m, nil
}

func PeerPin(cs tls.ConnectionState) (string, error) {
	if !cs.HandshakeComplete || cs.Version != tls.VersionTLS13 || len(cs.PeerCertificates) != 1 {
		return "", errors.New("invalid device identity")
	}
	sum := sha256.Sum256(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)
	return hex.EncodeToString(sum[:]), nil
}

func pairedAuth(cs tls.ConnectionState, host, controller, code string) (*srp.Auth, error) {
	// Fixed-length role-ordered SPKIs also bind the TLS client certificate.
	binding, err := cs.ExportKeyingMaterial("EXPORTER-LANDesk-SRP-pair-v2", []byte(host+controller), 32)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, binding)
	mac.Write([]byte(code))
	return srp.NewAuthForVerifier(mac.Sum(nil), signedGroup, binding[:10])
}

func PairClient(c *tls.Conn, r *bufio.Reader, localPin, previous string, paired bool, ask func(bool) (string, error)) (string, error) {
	cs := c.ConnectionState()
	pin, err := PeerPin(cs)
	if err != nil {
		return "", err
	}
	resume := paired && pin == previous
	step := "pair"
	if resume {
		step = "resume"
	}
	if err = wire.Send(c, pairMessage{Step: step}); err != nil {
		return "", err
	}
	var reply pairMessage
	if err = wire.Read(r, &reply); err != nil {
		return "", err
	}
	if reply.Step == "ready" && resume {
		return pin, nil
	}
	if reply.Step != "code" {
		return "", errors.New("device does not support pairing")
	}
	code, err := ask(previous != "" && (previous != pin || paired))
	if err != nil {
		return "", err
	}
	if !validPassword(code) {
		return "", errors.New("Enter the six-character connection code from the device.")
	}
	if err = wire.Send(c, pairMessage{Step: "start"}); err != nil {
		return "", err
	}
	challenge, err := receive(r, "challenge")
	if err != nil {
		return "", err
	}
	if len(challenge.Public) != 256 {
		return "", errors.New("invalid pairing challenge")
	}
	auth, err := pairedAuth(cs, pin, localPin, code)
	if err != nil {
		return "", err
	}
	auth.ServerEphemeral = challenge.Public
	proof, err := auth.GenerateProofs(2048)
	if err != nil {
		return "", err
	}
	if err = wire.Send(c, pairMessage{Step: "proof", Public: proof.ClientEphemeral, Proof: proof.ClientProof}); err != nil {
		return "", err
	}
	reply, err = receive(r, "confirm")
	if err != nil {
		return "", err
	}
	if !hmac.Equal(reply.Proof, proof.ExpectedServerProof) {
		return "", errors.New("device could not verify the connection code")
	}
	if err = wire.Send(c, pairMessage{Step: "commit"}); err != nil {
		return "", err
	}
	_, err = receive(r, "ready")
	return pin, err
}

// PairHost returns the TLS-authenticated controller pin once its grant is active.
func PairHost(c *tls.Conn, r *bufio.Reader, dir, addr, localPin string, rotated func()) (Grant, error) {
	cs := c.ConnectionState()
	switch cs.NegotiatedProtocol {
	case wire.PairWindows, wire.PairLite, wire.PairLinux:
	default:
		return Grant{}, errors.New("update LANDesk on the controller")
	}
	pin, err := PeerPin(cs)
	if err != nil {
		return Grant{}, err
	}
	pair := Grant{Host: localPin, Controller: pin}
	var request pairMessage
	if err = wire.Read(r, &request); err != nil {
		return Grant{}, err
	}
	switch request.Step {
	case "resume":
		known, err := resume(dir, addr, pair)
		if err != nil {
			return Grant{}, err
		}
		if known {
			return pair, wire.Send(c, pairMessage{Step: "ready"})
		}
	case "pair":
	default:
		return Grant{}, errors.New("invalid pairing request")
	}
	if err = wire.Send(c, pairMessage{Step: "code"}); err != nil {
		return Grant{}, err
	}
	if _, err = receive(r, "start"); err != nil {
		return Grant{}, err
	}
	code, err := reserveCode(dir)
	if err != nil {
		wire.Send(c, pairMessage{Error: "Too many attempts or pairing unavailable."})
		return Grant{}, err
	}
	auth, err := pairedAuth(cs, localPin, pin, code)
	if err != nil {
		return Grant{}, err
	}
	verifier, err := auth.GenerateVerifier(2048)
	if err != nil {
		return Grant{}, err
	}
	srv, err := srp.NewServer(auth.Modulus, verifier, 2048)
	if err != nil {
		return Grant{}, err
	}
	challenge, err := srv.GenerateChallenge()
	if err != nil {
		return Grant{}, err
	}
	if err = wire.Send(c, pairMessage{Step: "challenge", Public: challenge}); err != nil {
		return Grant{}, err
	}
	response, err := receive(r, "proof")
	if err != nil {
		return Grant{}, err
	}
	if len(response.Public) != 256 || len(response.Proof) != 256 {
		return Grant{}, errors.New("invalid proof length")
	}
	confirmed, err := srv.VerifyProofs(response.Public, response.Proof)
	if err != nil {
		wire.Send(c, pairMessage{Error: "Connection code incorrect. Enter the current code."})
		return Grant{}, err
	}
	if err = wire.Send(c, pairMessage{Step: "confirm", Proof: confirmed}); err != nil {
		return Grant{}, err
	}
	if _, err = receive(r, "commit"); err != nil {
		return Grant{}, err
	}
	if err = grant(dir, addr, pair, code); err != nil {
		wire.Send(c, pairMessage{Error: "Code changed. Reconnect with the current code."})
		return Grant{}, err
	}
	if rotated != nil {
		rotated()
	}
	return pair, wire.Send(c, pairMessage{Step: "ready"})
}
