package main

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"cpz.local/landesk/internal/lan"
	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const runName = "LANDeskSharing"

func startupCommand() (string, error) {
	exe, err := os.Executable()
	return `"` + exe + `" --tray-share`, err
}

func sharingAtLogon() bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	value, _, err := key.GetStringValue(runName)
	command, exeErr := startupCommand()
	return err == nil && exeErr == nil && strings.EqualFold(value, command)
}

func setSharingAtLogon(on bool) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	if !on {
		err = key.DeleteValue(runName)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	command, err := startupCommand()
	if err != nil {
		return err
	}
	return key.SetStringValue(runName, command)
}

func sharingInterface(addr netip.Addr) string {
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Unmap() == addr {
				return iface.Name
			}
		}
	}
	return ""
}

func restoredSharingAddress() string {
	dir, err := hostDirectory()
	if err != nil {
		return ""
	}
	name, _ := os.ReadFile(filepath.Join(dir, "sharing-interface"))
	choices, _ := lan.Interfaces()
	if len(choices) == 0 {
		return ""
	}
	if len(name) == 0 {
		if preferred := preferredAddress(choices); preferred.IsValid() {
			return preferred.String()
		}
		return ""
	}
	old, _ := os.ReadFile(filepath.Join(dir, "sharing-address"))
	interfaceName := string(name)
	savedAddr := string(old)
	var candidate string
	for _, p := range choices {
		if sharingInterface(p.Addr()) != interfaceName {
			continue
		}
		if p.Addr().String() == savedAddr {
			return savedAddr
		}
		if candidate == "" && !p.Addr().IsLinkLocalUnicast() {
			candidate = p.Addr().String()
		}
	}
	return candidate
}
