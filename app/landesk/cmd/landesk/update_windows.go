package main

// #include "gui.h"
// #cgo LDFLAGS: -lcomctl32
import "C"

import (
	"bufio"
	"context"
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"

	"cpz.local/landesk/internal/update"
	"golang.org/x/sys/windows"
)

//go:embed install-update.ps1
var installScript string

var offered atomic.Pointer[update.Release]

// Only the dialog thread reads or replaces the cancellation function.
var cancelUpdate context.CancelFunc

func updateUI(state C.int, message string) {
	withText(message, func(p *C.char) { C.ui_update(state, p) })
}

//export GoCheckUpdate
func GoCheckUpdate(current *C.char, manual C.int) {
	version := C.GoString(current)
	ctx, cancel := context.WithCancel(context.Background())
	cancelUpdate = cancel
	go func() {
		defer cancel()
		r, err := update.Check(ctx, version)
		offered.Store(r)
		switch {
		case err != nil:
			msg := ""
			if manual != 0 {
				msg = err.Error()
			}
			updateUI(C.UPDATE_IDLE, msg)
		case r == nil:
			msg := ""
			if manual != 0 {
				msg = "已是最新版本"
			}
			updateUI(C.UPDATE_IDLE, msg)
		default:
			updateUI(C.UPDATE_OFFER, "更新至 "+r.Version)
		}
	}()
}

//export GoCancelUpdate
func GoCancelUpdate() {
	if cancelUpdate != nil {
		cancelUpdate()
	}
}

//export GoInstallUpdate
func GoInstallUpdate() {
	r := offered.Load()
	if r == nil {
		updateUI(C.UPDATE_IDLE, "请重新检查更新")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancelUpdate = cancel
	go func() {
		defer cancel()
		if err := installUpdate(ctx, r); err != nil {
			updateUI(C.UPDATE_RETRY, err.Error())
			return
		}
		updateUI(C.UPDATE_EXIT, "")
	}()
}

func installUpdate(ctx context.Context, r *update.Release) error {
	dir, err := os.MkdirTemp("", "landesk-update-")
	if err != nil {
		return errors.New("无法创建更新目录")
	}
	file := filepath.Join(dir, "landesk.msi")
	handedOff := false
	defer func() {
		if !handedOff {
			os.Remove(file)
			os.Remove(dir)
		}
	}()
	out, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("无法创建安装包文件")
	}
	err = r.Download(ctx, out, func(p update.Progress) {
		updateUI(C.UPDATE_PROGRESS, "正在下载　"+p.String())
	})
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return errors.New("无法保存安装包")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	updateUI(C.UPDATE_PROGRESS, "下载完成，正在验证安装包并准备请求管理员授权")
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(sys, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoProfile", "-NonInteractive", "-Command", installScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Dir = sys
	cmd.Env = append(os.Environ(), "LANDESK_UPDATE_FILE="+file, "LANDESK_UPDATE_SHA256="+r.SHA256, "LANDESK_UPDATE_VERSION="+r.Version, "LANDESK_UPDATE_PARENT="+strconv.Itoa(os.Getpid()), "LANDESK_UPDATE_FRONTEND="+exe)
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return errors.New("无法启动 Windows 安装助手")
	}
	scanner := bufio.NewScanner(output)
	if !scanner.Scan() || scanner.Text() != "ready" {
		cmd.Wait()
		return errors.New("安装未启动，请检查安装包或管理员授权后重试")
	}
	handedOff = true
	// The helper owns the package and restarts the frontend after MSI exits.
	go cmd.Wait()
	return nil
}
