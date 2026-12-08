package pc

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"time"

	"cpz.local/landesk/internal/identity"
	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/nodes"
	"cpz.local/landesk/internal/wire"
)

// ErrSavedPassword identifies a credential failure that a new password can resolve.
var ErrSavedPassword = errors.New("请重新输入对方当前显示的连接码")

type Connection struct {
	*tls.Conn
	Reader *bufio.Reader
	Status wire.Status
	IP     string
	stop   func() bool
}

func (c *Connection) Close() error { c.stop(); return c.Conn.Close() }
func Open(ctx context.Context, target lan.Target, endpoint netip.AddrPort, local netip.Addr, store nodes.Store, pass string, service bool, clips uint32, notice func(string)) (*Connection, error) {
	ask := func(changed bool) (string, error) {
		if changed {
			notice("设备身份或配对记录已变化，请输入对方当前显示的连接码")
		}
		if pass == "" {
			return "", ErrSavedPassword
		}
		return pass, nil
	}
	return OpenLogin(ctx, target, endpoint, local, store, wire.Login{Peer: wire.LocalPeer(), Profile: "hdmi", Clipboard: clips, ServiceDesktop: service}, ask, notice)
}

func OpenLogin(ctx context.Context, target lan.Target, endpoint netip.AddrPort, local netip.Addr, store nodes.Store, login wire.Login, ask func(bool) (string, error), notice func(string)) (*Connection, error) {
	record, err := store.Load(target)
	if err != nil {
		return nil, err
	}
	cert, localPin, err := identity.ZeroControllerCertificate()
	if err != nil {
		return nil, err
	}
	requestedCertificate := false
	cfg := &tls.Config{GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		requestedCertificate = true
		return &cert, nil
	}, MinVersion: tls.VersionTLS13,
		NextProtos:         []string{wire.PairWindows, wire.PairLinux, wire.PairLite, wire.WindowsUAC, wire.LinuxDesktop, wire.WindowsLegacy},
		InsecureSkipVerify: true, // PairClient authenticates both TLS identities; legacy requires the existing exact pin.
	}
	dial := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.IP(local.AsSlice())}}
	raw, err := dial.DialContext(ctx, "tcp4", endpoint.String())
	if err != nil {
		return nil, fmt.Errorf("check sharing and TCP port %d: %w", endpoint.Port(), err)
	}
	s := tls.Client(raw, cfg)
	r := bufio.NewReader(s)
	link := &Connection{Conn: s, Reader: r, IP: endpoint.Addr().String(), stop: context.AfterFunc(ctx, func() { raw.Close() })}
	ok := false
	defer func() {
		if !ok {
			link.Close()
		}
	}()
	s.SetDeadline(time.Now().Add(2 * time.Minute))
	if err = s.HandshakeContext(ctx); err != nil {
		return nil, err
	}
	cs := s.ConnectionState()
	pin, err := identity.PeerPin(cs)
	if err != nil {
		return nil, err
	}
	protocol := cs.NegotiatedProtocol
	if protocol == "" && requestedCertificate {
		protocol = wire.WindowsUAC
	}
	if login.Client == wire.ZeroClient {
		login.ServiceDesktop = protocol == wire.PairWindows || protocol == wire.WindowsUAC
		if protocol == wire.PairLite || protocol == wire.WindowsLegacy {
			return nil, errors.New("install the Windows service edition for UAC")
		}
	}
	switch protocol {
	case wire.PairWindows, wire.PairLinux, wire.PairLite:
		login.Password = ""
		_, err = identity.PairClient(s, r, localPin, record.Pin, record.Paired, ask)
		if err != nil {
			return nil, err
		}
		if !record.Paired || record.Pin != pin {
			if err = store.SavePair(target, record.Pin, pin); err != nil {
				return nil, err
			}
		}
	case wire.WindowsUAC, wire.WindowsLegacy, wire.LinuxDesktop, "":
		if record.Paired || record.Pin != pin {
			return nil, errors.New("请更新对端 LANDesk 以使用连接码配对 / Update the remote LANDesk to pair")
		}
		if login.Client == wire.ZeroClient && protocol == wire.WindowsUAC {
			record.Secret = record.UACSecret
		}
		login.Password, err = record.Password()
		if err != nil || login.Password == "" {
			return nil, errors.New("Update the remote LANDesk to pair with a connection code.")
		}
	default:
		return nil, errors.New("unsupported LANDesk protocol")
	}
	if err = wire.Send(s, login); err != nil {
		return nil, err
	}
	notice("等待被控端确认…")
	if err = wire.Read(r, &link.Status); err != nil {
		return nil, err
	}
	if link.Status.Error != "" {
		return nil, errors.New(link.Status.Error)
	}
	if link.Status.Width < 1 || link.Status.Width > 8192 || link.Status.Height < 1 || link.Status.Height > 8192 {
		return nil, errors.New("无效桌面尺寸")
	}
	if link.Status.System == "" {
		switch protocol {
		case wire.WindowsUAC, wire.WindowsLegacy, wire.PairWindows, wire.PairLite:
			link.Status.System = "Windows"
		case wire.LinuxDesktop, wire.PairLinux:
			link.Status.System = "Linux"
		}
	}
	ok = true
	return link, nil
}

// ReadVideoHeader checks the negotiated PC video format before starting a decoder.
func ReadVideoHeader(reader io.Reader) ([32]byte, error) {
	var hdr [32]byte
	if _, e := io.ReadFull(reader, hdr[:]); e != nil {
		return hdr, e
	}
	if string(hdr[:4]) != "DKIF" || binary.LittleEndian.Uint16(hdr[6:]) != 32 || string(hdr[8:12]) != "VP80" || binary.LittleEndian.Uint16(hdr[12:]) != 1280 || binary.LittleEndian.Uint16(hdr[14:]) != 720 {
		return hdr, errors.New("远端视频格式不受支持")
	}
	return hdr, nil
}

// TargetInfo describes the password prompt without exposing the stored credential.
func TargetInfo(value string) (string, bool, error) {
	target, err := lan.ParseTarget(value)
	if err != nil {
		return "", false, errors.New("请输入有效的 IPv4 或域名，可附加端口")
	}
	dir, err := Directory()
	if err != nil {
		return "", false, err
	}
	r, err := nodes.Store(dir).Load(target)
	return target.String(), r.Paired || len(r.Secret) > 0, err
}
