// landesk is a foreground, attended Windows remote desktop for a single LAN.
package main

// #cgo pkg-config: vpx
// #cgo LDFLAGS: -luxtheme -ldwmapi -lgdi32 -luser32 -lshell32 -ld3d11 -ldxgi -ldxguid
// #include <stdlib.h>
// #include "gui.h"
// #include "resource.h"
import "C"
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
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"

	"cpz.local/landesk/internal/identity"
	"cpz.local/landesk/internal/lan"
	"cpz.local/landesk/internal/nodes"
	"cpz.local/landesk/internal/pc"
	"cpz.local/landesk/internal/scale"
	"cpz.local/landesk/internal/wire"
	"golang.org/x/sys/windows"
)

const appName = "LANDesk"

var task struct {
	sync.Mutex
	clientCancel context.CancelFunc
	hostCancel   context.CancelFunc
	disconnect   context.CancelFunc
	sessionID    C.uint
	input        chan wire.Input
}

func withText(s string, fn func(*C.char)) { p := C.CString(s); defer C.free(unsafe.Pointer(p)); fn(p) }
func notice(s string)                     { withText(s, func(p *C.char) { C.ui_notice(p) }) }
func add(id C.int, s string)              { withText(s, func(p *C.char) { C.ui_add(id, p) }) }
func devices() (string, error) {
	return pc.Directory()
}

//export GoPromptTarget
func GoPromptTarget(value *C.char, cached *C.int) *C.char {
	target, saved, err := pc.TargetInfo(C.GoString(value))
	if err != nil {
		notice(err.Error())
		return nil
	}
	if saved {
		*cached = 1
	}
	return C.CString(target)
}

//export GoReload
func GoReload() { history() }

var tableMu sync.Mutex

func history() {
	tableMu.Lock()
	defer tableMu.Unlock()
	dir, e := devices()
	if e != nil {
		notice(e.Error())
		return
	}
	data, e := pc.Read(dir)
	if e != nil {
		notice(e.Error())
		return
	}
	add(C.TARGET, "")
	for _, d := range data.Devices {
		name := d.Name
		if name == "" {
			name = d.Target
		}
		last := "—"
		if d.Last != nil {
			last = d.Last.Local().Format("2006-01-02 15:04:05")
		}
		system := d.System
		if system == "" {
			system = "—"
		}
		add(C.TARGET, strings.Join([]string{d.Target, name, system, last}, "\t"))
	}
	for _, r := range data.Sessions {
		name := r.Name
		if name == "" {
			name = r.Target
		}
		role := "↗ 控制"
		if r.Role == "in" {
			role = "↙ 被控"
		}
		end := "未记录"
		if r.Active {
			end = "进行中"
		}
		if r.End != nil {
			end = r.End.Local().Format("2006-01-02 15:04:05")
		}
		sys := r.System
		if sys == "" {
			sys = "未知"
		}
		key := r.Start.UTC().Format(time.RFC3339Nano) + "|" + r.Role + "|" + r.Target
		detail := "设备地址  " + r.Target
		if r.IP != "" && r.IP != r.Target {
			detail += "    IP  " + r.IP
		}
		detail += "    系统  " + sys + "    结束时间  " + end
		add(C.RECENT, strings.Join([]string{key, role, name, r.IP, r.Start.Local().Format("2006-01-02 15:04:05"), r.Duration(), detail}, "\t"))
	}
	add(C.TABLE_END, "")
}
func recordSession(target, ip, role string, peer wire.Peer) func() {
	dir, err := devices()
	if err != nil {
		notice(err.Error())
		return func() {}
	}

	end, err := pc.Start(dir, target, ip, role, peer)
	if err != nil {
		notice(err.Error())
		return func() {}
	}
	history()
	return func() {
		if err := end(); err != nil {
			notice(err.Error())
		}
		history()
	}
}

var passwordUI sync.Mutex

func hostDirectory() (string, error) {
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, appName), err
}

//export GoRefresh
func GoRefresh(refresh C.int) {
	passwordUI.Lock()
	defer passwordUI.Unlock()
	dir, err := hostDirectory()
	if err == nil {
		var pass string
		pass, err = identity.PairCode(dir, refresh != 0)
		if err == nil {
			withText(pass, func(p *C.char) { C.ui_password(p) })
			return
		}
	}
	notice(err.Error())
}

//export GoInit
func GoInit() {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--update-complete":
			notice("更新已完成")
		case "--update-failed":
			notice("安装未完成，可重新检查更新")
		}
	}
	history()
	GoRefresh(0)
	ifaces, e := lan.Interfaces()
	if e != nil {
		notice(e.Error())
		return
	}
	preferred := preferredAddress(ifaces)
	if preferred.IsValid() {
		add(C.LOCAL_IP, preferred.String())
	}
	for _, p := range ifaces {
		if p.Addr() != preferred {
			add(C.LOCAL_IP, p.Addr().String())
		}
	}
}

//export GoForget
func GoForget(value *C.char) {
	node, e := lan.ParseTarget(C.GoString(value))
	if e != nil {
		notice("请选择已保存的设备")
		return
	}
	dir, e := devices()
	if e == nil {
		store := nodes.Store(dir)
		e = identity.Unbind(filepath.Dir(dir), store, node)
	}
	if e != nil {
		notice("解绑失败：" + e.Error())
		return
	}
	history()
	notice("设备记录已删除")
}

//export GoStop
func GoStop(mode C.int) {
	task.Lock()
	defer task.Unlock()
	if mode == C.MODE_CONNECT {
		if task.clientCancel != nil {
			task.clientCancel()
		}
	} else if task.hostCancel != nil {
		task.hostCancel()
	}
}

//export GoSharingAtLogon
func GoSharingAtLogon() C.int {
	if sharingAtLogon() {
		return 1
	}
	return 0
}

//export GoToggleSharingAtLogon
func GoToggleSharingAtLogon() C.int {
	enabled := !sharingAtLogon()
	if err := setSharingAtLogon(enabled); err != nil {
		return -1
	}
	if enabled {
		return 1
	}
	return 0
}

//export GoRestoreAddress
func GoRestoreAddress() *C.char {
	return C.CString(restoredSharingAddress())
}

//export GoDisconnect
func GoDisconnect(session C.uint) {
	task.Lock()
	defer task.Unlock()
	if task.disconnect != nil && task.sessionID == session {
		task.disconnect()
	}
}

//export GoInput
func GoInput(kind, mask, x, y C.int) {
	ev := wire.Input{Type: "mouse", Mask: int(mask), X: int(x), Y: int(y)}
	switch kind {
	case 1:
		ev = wire.Input{Type: "vkey", Key: int(mask), Mask: int(x)}
	case 2:
		ev = wire.Input{Type: "key", Key: int(mask)}
	case 3:
		ev = wire.Input{Type: "text", Text: string(rune(mask))}
	}
	task.Lock()
	defer task.Unlock()
	if task.input == nil {
		return
	}
	select {
	case task.input <- ev:
	default:
		if ev.Type != "mouse" || ev.Mask != 0 {
			task.clientCancel()
		}
	}
}

//export GoBegin
func GoBegin(host C.int, value, password *C.char) {
	target, err := lan.ParseTarget(C.GoString(value))
	if err != nil {
		withText("请填写有效的 IPv4 或域名", func(p *C.char) { C.ui_task_done(host, p, 0) })
		return
	}
	pass := C.GoString(password)
	task.Lock()
	slot := &task.clientCancel
	if host != C.MODE_CONNECT {
		slot = &task.hostCancel
	}
	if *slot != nil {
		task.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	*slot = cancel
	task.Unlock()
	go func() {
		var err error
		if host != 0 {
			var addr netip.Addr
			addr, err = netip.ParseAddr(target.Host)
			if err == nil {
				err = share(ctx, addr)
			}
		} else {
			err = connect(ctx, target, pass)
		}
		task.Lock()
		*slot = nil
		if host == C.MODE_CONNECT {
			task.input = nil
		}
		task.Unlock()
		msg := "会话已结束"
		if err != nil && ctx.Err() == nil {
			msg = err.Error()
		}
		var needsPassword C.int
		if ctx.Err() == nil && errors.Is(err, pc.ErrSavedPassword) {
			needsPassword = 1
		}
		cancel()
		withText(msg, func(p *C.char) { C.ui_task_done(host, p, needsPassword) })
		GoRefresh(0)
	}()
}

// Only the full Windows build registers the installed desktop backend.
var serviceSession func(context.Context, net.Conn, *bufio.Reader, netip.Addr, int, int, uint32, bool, identity.Grant, func()) error

func share(ctx context.Context, addr netip.Addr) error {
	useService := serviceSession != nil
	message := "普通共享已开启 · 等待连接 · "
	if useService {
		if C.landesk_service_status() != 0 {
			return errors.New("请检查本机 landesk 安装和 LANDeskHost 服务状态")
		}
		message = "UAC 共享已开启 · 等待连接 · "
	}
	ifaces, e := lan.Interfaces()
	if e != nil {
		return e
	}
	found := false
	for _, p := range ifaces {
		if p.Addr() == addr {
			found = true
			break
		}
	}
	if !found {
		return errors.New("所选网卡地址已变化，请重新打开程序")
	}
	endpoint := netip.AddrPortFrom(addr, lan.Port)
	var lc net.ListenConfig
	ln, e := lc.Listen(ctx, "tcp4", endpoint.String())
	if e != nil {
		return fmt.Errorf("无法监听 %s，请检查端口占用：%w", endpoint, e)
	}
	defer ln.Close()
	ctx, finish := context.WithCancelCause(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer finish(nil)
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	cert, fp, e := identity.Certificate(appName)
	if e != nil {
		return e
	}
	dir, e := hostDirectory()
	if e != nil {
		return e
	}
	ready := func() {
		passwordUI.Lock()
		defer passwordUI.Unlock()
		password, err := identity.PairCode(dir, false)
		if err != nil {
			finish(err)
			return
		}
		if useService {
			C.ui_host_mode(1)
		} else {
			C.ui_host_mode(0)
		}
		withText("", func(p *C.char) { C.ui_controlled(0, p) })
		withText(password, func(p *C.char) { C.ui_password(p) })
		notice(message + endpoint.String())
	}
	if err := os.WriteFile(filepath.Join(dir, "sharing-address"), []byte(addr.String()), 0600); err != nil {
		return err
	}
	if serviceSession != nil {
		if err := os.WriteFile(filepath.Join(dir, "sharing-interface"), []byte(sharingInterface(addr)), 0600); err != nil {
			return err
		}
	}
	ready()
	protocol := wire.PairLite
	if useService {
		protocol = wire.PairWindows
	}
	cfg := &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{protocol}, MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAnyClientCert}
	slots := make(chan struct{}, 8)
	var controller sync.Mutex
	for {
		c, e := ln.Accept()
		if e != nil {
			if cause := context.Cause(ctx); cause != nil {
				if cause == context.Canceled {
					return nil
				}
				return cause
			}
			return e
		}
		peer := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		if !lan.Allowed(addr, peer) {
			c.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer func() { <-slots }()
				incoming(ctx, c, cfg, peer, addr, dir, fp, useService, &controller, ready)
			}()
		default:
			c.Close()
		}
	}
}
func incoming(ctx context.Context, c net.Conn, cfg *tls.Config, peer, local netip.Addr, dir, localPin string, useService bool, controller *sync.Mutex, ready func()) {
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	defer c.Close()
	s := tls.Server(c, cfg)
	s.SetDeadline(time.Now().Add(10 * time.Second))
	if e := s.HandshakeContext(ctx); e != nil {
		return
	}
	s.SetDeadline(time.Now().Add(2 * time.Minute))
	r := bufio.NewReader(s)
	pair, err := identity.PairHost(s, r, dir, peer.String(), localPin, func() { GoRefresh(0) })
	if err != nil {
		return
	}
	folder, err := devices()
	if err != nil {
		return
	}
	if err = nodes.Store(folder).RememberController(lan.Target{Host: peer.String(), Port: lan.Port}, pair.Controller); err != nil {
		return
	}
	var login wire.Login
	if e := wire.Read(r, &login); e != nil {
		return
	}
	w, h, e := wire.Size(login.Profile)
	if login.Profile == "hdmi" && login.HDMI1080 {
		w, h = 1920, 1080
	}
	if login.Client == wire.ZeroClient && login.ServiceDesktop && !useService {
		wire.Send(s, wire.Status{Error: "Windows 未开启 UAC 共享"})
		return
	}
	if e != nil {
		wire.Send(s, wire.Status{Error: "Invalid display profile"})
		return
	}
	if !controller.TryLock() {
		wire.Send(s, wire.Status{Error: "已有设备正在确认或控制本机"})
		return
	}
	defer controller.Unlock()
	if ctx.Err() != nil {
		return
	}
	session, cancel := context.WithCancel(ctx)
	closeSession := context.AfterFunc(session, func() { c.Close() })
	endRecord := func() {}
	defer func() { endRecord() }()
	announceControl := func() {
		peerInfo := login.Peer
		if peerInfo.System == "" && login.Client == wire.ZeroClient {
			peerInfo.System = "CardputerZero"
		}
		endRecord = recordSession(peer.String(), peer.String(), "in", peerInfo)
		task.Lock()
		task.sessionID++
		id := task.sessionID
		task.disconnect = cancel
		task.Unlock()
		withText(peer.String(), func(p *C.char) { C.ui_controlled(id, p) })
	}
	defer func() {
		closeSession()
		cancel()
		task.Lock()
		task.disconnect = nil
		task.Unlock()
		if ctx.Err() == nil {
			ready()
		}
	}()
	if ctx.Err() != nil || !lan.Allowed(local, peer) {
		return
	}
	if !identity.Trusted(dir, peer.String(), pair) {
		wire.Send(s, wire.Status{Error: "Device pairing revoked"})
		return
	}
	if useService {
		serviceSession(session, s, r, peer, w, h, login.Clipboard, login.H264 && w == 1920, pair, announceControl)
		return
	}
	C.ui_host_mode(0)
	streamDesktop(session, s, r, w, h, login.Clipboard, login.H264 && w == 1920, announceControl)
}

var setThreadDPI = windows.NewLazySystemDLL("user32.dll").NewProc("SetThreadDpiAwarenessContext")

// Screen metrics, GDI and cursor positions must use the same physical coordinates.
func physicalDesktopThread() func() {
	runtime.LockOSThread()
	var previous uintptr
	if setThreadDPI.Find() == nil {
		previous, _, _ = setThreadDPI.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2
	}
	return func() {
		if previous != 0 {
			setThreadDPI.Call(previous)
		}
		runtime.UnlockOSThread()
	}
}

func streamDesktop(ctx context.Context, raw *tls.Conn, r *bufio.Reader, w, h int, caps uint32, requestH264 bool, announceControl func()) error {
	defer physicalDesktopThread()()
	var sw, sh C.int
	v := C.capture_new(C.int(w), C.int(h), &sw, &sh)
	if v == nil {
		wire.Send(raw, wire.Status{Error: "无法采集当前 Windows 主显示器"})
		return errors.New("无法采集主显示器")
	}
	defer func() { C.video_free(v) }()
	h264 := requestH264 && C.capture_h264(v) != 0
	fps := 15
	if h264 {
		fps = 30
	}
	withText("", func(p *C.char) { C.ui_password(p) })
	s, r, closeStream, e := hostStream(caps)(ctx, raw, r, wire.Status{Peer: wire.LocalPeer(), Width: int(sw), Height: int(sh), Keypad: true, H264: h264})
	if e != nil {
		return e
	}
	defer closeStream()
	if e := scale.VideoHeader(s, w, h, h264); e != nil {
		return e
	}
	s.SetDeadline(time.Time{})
	announceControl()
	done := make(chan struct{})
	var inputErr error
	input := desktopInput{keys: map[int]bool{}, buttons: map[int]bool{}}
	go func(width, height int) {
		defer close(done)
		defer physicalDesktopThread()()
		inputErr = input.receive(r, width, height)
	}(int(sw), int(sh))
	defer func() { raw.NetConn().Close(); <-done }() // Ensure key/button releases finish before another session.
	ticker := time.NewTicker(time.Second / time.Duration(fps))
	defer ticker.Stop()
	var index uint64
	var rate wire.VideoRate
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
			return inputErr
		case <-ticker.C:
			var data *C.uint8_t
			var size C.uint
			state := C.capture_frame(v, &data, &size)
			input.setVisible(state == C.CAPTURE_READY, int(sw), int(sh))
			if state == C.CAPTURE_RESIZED {
				var nextW, nextH C.int
				next := C.capture_new(C.int(w), C.int(h), &nextW, &nextH)
				if next == nil {
					return errors.New("无法重新采集主显示器")
				}
				if h264 && C.capture_h264(next) == 0 {
					C.video_free(next)
					return errors.New("无法恢复 H.264 编码器")
				}
				rate = wire.VideoRate{}
				C.video_free(v)
				v, sw, sh = next, nextW, nextH
				continue
			}
			if state == C.CAPTURE_ERROR {
				return errors.New("Windows 视频编码失败")
			}
			if size == 0 {
				continue
			}
			var head [12]byte
			binary.LittleEndian.PutUint32(head[:], uint32(size))
			binary.LittleEndian.PutUint64(head[4:], index)
			index++
			startWrite := time.Now()
			s.SetWriteDeadline(startWrite.Add(5 * time.Second))
			if _, e := s.Write(head[:]); e != nil {
				return e
			}
			if _, e := s.Write(unsafe.Slice((*byte)(unsafe.Pointer(data)), int(size))); e != nil {
				return e
			}
			if h264 {
				if bps := rate.Observe(startWrite, time.Since(startWrite)); bps != 0 {
					C.capture_rate(v, C.uint(bps))
				}
			}
		}
	}
}

var controlKeys = map[int]int{2: 8, 8: 27, 22: 37, 28: 39, 32: 38, 6: 40, 27: 13, 31: 9}

type desktopInput struct {
	sync.Mutex
	visible       bool
	width, height int
	keys, buttons map[int]bool
}

// Release only input that Windows previously accepted from this controller.
func (d *desktopInput) release() {
	for k := range d.keys {
		if C.key_action(C.int(k), 0) != 0 {
			delete(d.keys, k)
		}
	}
	for b := range d.buttons {
		if C.release_mouse_button(C.int(b)) != 0 {
			delete(d.buttons, b)
		}
	}
}
func (d *desktopInput) setVisible(visible bool, width, height int) {
	d.Lock()
	defer d.Unlock()
	if visible && !d.visible && C.input_desktop_active() != 0 {
		d.release()
	}
	d.width, d.height = width, height
	d.visible = visible
}
func (d *desktopInput) receive(r *bufio.Reader, w, h int) error {
	defer func() {
		d.Lock()
		defer d.Unlock()
		if C.input_desktop_active() != 0 {
			d.release()
		}
	}()
	for {
		var ev wire.Input
		if err := wire.Read(r, &ev); err != nil {
			return err
		}
		if ev.Type == "disconnect" {
			return nil
		}
		if err := d.apply(ev, w, h); err != nil {
			return err
		}
	}
}
func (d *desktopInput) apply(ev wire.Input, w, h int) error {
	d.Lock()
	defer d.Unlock()
	if !d.visible {
		return nil
	}
	if C.input_desktop_active() == 0 {
		d.visible = false
		return nil
	}
	switch ev.Type {
	case "mouse":
		if ev.Mask == 3 {
			if ev.Y != 1 && ev.Y != -1 {
				return errors.New("无效滚轮事件")
			}
		} else {
			if ev.X < 0 || ev.X >= w || ev.Y < 0 || ev.Y >= h {
				return errors.New("无效指针位置")
			}
			ev.X = wire.MapCoordinate(ev.X, w, d.width)
			ev.Y = wire.MapCoordinate(ev.Y, h, d.height)
		}
		switch ev.Mask {
		case 0, 3, 9, 17:
		case 10, 18:
			if !d.buttons[ev.Mask-1] {
				return nil
			}
		default:
			return errors.New("无效鼠标事件")
		}
		if C.mouse_action(C.int(ev.Mask), C.int(ev.X), C.int(ev.Y)) != 0 {
			if ev.Mask == 9 || ev.Mask == 17 {
				d.buttons[ev.Mask] = true
			}
			if ev.Mask == 10 || ev.Mask == 18 {
				delete(d.buttons, ev.Mask-1)
			}
		}
	case "key":
		k, ok := controlKeys[ev.Key]
		if !ok {
			return errors.New("无效按键")
		}
		if C.key_action(C.int(k), 1) != 0 {
			if C.key_action(C.int(k), 0) == 0 {
				d.keys[k] = true
			}
		}
	case "vkey":
		if ev.Key < 1 || ev.Key > 254 || (ev.Mask != 0 && ev.Mask != 1) {
			return errors.New("无效键盘事件")
		}
		if ev.Mask == 0 && !d.keys[ev.Key] {
			return nil
		}
		if C.key_action(C.int(ev.Key), C.int(ev.Mask)) != 0 {
			if ev.Mask == 1 {
				d.keys[ev.Key] = true
			} else {
				delete(d.keys, ev.Key)
			}
		}
	case "text":
		if len(ev.Text) > 128 || !utf8.ValidString(ev.Text) || strings.ContainsRune(ev.Text, 0) {
			return errors.New("无效文字")
		}
		withText(ev.Text, func(p *C.char) { C.text_action(p) })
	default:
		return errors.New("未知输入事件")
	}
	return nil
}

func connect(ctx context.Context, target lan.Target, pass string) error {
	endpoint, local, e := target.Route(ctx)
	if e != nil {
		return e
	}
	dir, e := devices()
	if e != nil {
		return e
	}
	store := nodes.Store(dir)
	linkPC, e := pc.Open(ctx, target, endpoint, local, store, pass, serviceSession != nil, supportedClipboard, notice)
	if e != nil {
		return e
	}
	defer linkPC.Close()
	s, reader, status := linkPC.Conn, linkPC.Reader, linkPC.Status
	if status.Clipboard & ^supportedClipboard != 0 {
		return errors.New("无效剪贴板能力")
	}
	link, reader, endClipboard := startClipboard(ctx, s, reader, status.Clipboard, C.MODE_CONNECT)
	defer endClipboard()
	if _, e = pc.ReadVideoHeader(reader); e != nil {
		return e
	}
	s.SetDeadline(time.Time{})
	v := C.decoder_new()
	if v == nil {
		return errors.New("VP8 解码器初始化失败")
	}
	defer C.video_free(v)
	input := make(chan wire.Input, 128)
	session, closeSession := context.WithCancel(ctx)
	defer closeSession()
	task.Lock()
	task.input = input
	task.Unlock()
	go func() {
		for {
			select {
			case <-session.Done():
				return
			case ev := <-input:
				s.SetWriteDeadline(time.Now().Add(4 * time.Second))
				if wire.Send(link, ev) != nil {
					linkPC.Close()
					return
				}
			}
		}
	}()
	endRecord := recordSession(target.String(), linkPC.IP, "out", status.Peer)
	defer endRecord()
	var vkeys C.int
	if status.Keypad || status.System == "Windows" {
		vkeys = 1
	}
	C.ui_dimensions(C.int(status.Width), C.int(status.Height), vkeys)
	notice("正在控制 " + target.String())
	var buf []byte
	for {
		var header [12]byte
		if _, e = io.ReadFull(reader, header[:]); e != nil {
			return e
		}
		n := int(binary.LittleEndian.Uint32(header[:]))
		if n < 1 || n > 4<<20 {
			return errors.New("无效视频帧")
		}
		if cap(buf) < n {
			buf = make([]byte, n)
		}
		buf = buf[:n]
		if _, e = io.ReadFull(reader, buf); e != nil {
			return e
		}
		if C.decode_frame(v, (*C.uint8_t)(unsafe.Pointer(&buf[0])), C.uint(n)) == 0 {
			return errors.New("视频解码失败")
		}
	}
}
func main() {
	if serviceSession != nil && len(os.Args) == 2 {
		switch os.Args[1] {
		case "--host-service-on":
			os.Exit(int(C.landesk_apply_service(1)))
		case "--host-service-off":
			os.Exit(int(C.landesk_disable_service()))
		case "--host-service-stop":
			os.Exit(int(C.landesk_apply_service(0)))
		}
	}
	runtime.LockOSThread()
	var tray C.int
	if len(os.Args) == 2 && os.Args[1] == "--tray-share" {
		if !sharingAtLogon() {
			return
		}
		tray = 1
	}
	os.Exit(int(C.ui_run(tray)))
}
