//go:build landesk_service

package main

// #cgo LDFLAGS: -liphlpapi -lws2_32 -ladvapi32 -lwtsapi32
// #cgo CFLAGS: -DLANDESK_SERVICE
// #include "gui.h"
// int landesk_worker_password(int client_port, int server_port, char result[11]);
import "C"

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"cpz.local/landesk/internal/desktop"
	"cpz.local/landesk/internal/identity"
	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/rustdesk"
	"cpz.local/landesk/internal/wire"
)

func init() { serviceSession = shareWithService }

func shareWithService(ctx context.Context, pc net.Conn, in *bufio.Reader, peer netip.Addr, w, h int, caps uint32, h264 bool, pair identity.Grant, announceControl func()) error {
	fail := func(msg string) error {
		wire.Send(pc, wire.Status{Error: msg})
		return errors.New(msg)
	}
	dial := net.Dialer{Timeout: 4 * time.Second}
	conn, err := dial.DialContext(ctx, "tcp4", "127.0.0.1:32109")
	if err != nil {
		return fail("无法连接本机 LAN Desk 服务，请检查安装和服务状态")
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	localPort := conn.LocalAddr().(*net.TCPAddr).Port
	var credential [11]C.char
	if C.landesk_worker_password(C.int(localPort), 32109, &credential[0]) == 0 {
		return fail("无法验证本机桌面服务，请使用已登记的 Windows 用户和配套版本")
	}
	rd := &rustdesk.Session{Conn: conn}
	notice("正在验证 UAC 共享凭据 · " + peer.String())
	fps := 15
	if h264 {
		fps = 30
	}
	err = rd.LoginDesktop(peer.String(), C.GoString(&credential[0]), fps)
	clear(credential[:])
	if err != nil {
		return fail(err.Error())
	}
	local := pc.LocalAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
	if ctx.Err() != nil || !lan.Allowed(local, peer) {
		return fail("局域网连接已变化")
	}
	dir, err := hostDirectory()
	if err != nil {
		return fail("无法访问本机配对记录")
	}
	if !identity.Trusted(dir, peer.String(), pair) {
		return fail("设备授权已撤销，请重新配对")
	}
	announceControl()
	return desktop.ForwardVideo(ctx, pc, in, rd, w, h, hostStream(caps), h264)
}
