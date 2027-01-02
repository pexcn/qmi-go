//go:build linux

package netcfg

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// PDNLinkCapabilities reports the data paths that can be opened on this
// interface. A missing interface is returned as an error so callers can retry.
func PDNLinkCapabilities(ifname string) (qmap, nativeRawIP bool, err error) {
	return pdnLinkCapabilitiesAt(sysClassNetRoot, ifname)
}

func pdnLinkCapabilitiesAt(root, ifname string) (qmap, nativeRawIP bool, err error) {
	ifname, err = validateUserspaceInterfaceName(ifname)
	if err != nil {
		return false, false, err
	}
	dir := filepath.Join(root, ifname)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, false, err
	}
	if canAdd, err := canAddQMAPMux(root, ifname); canAdd || err != nil {
		return canAdd, false, err
	}
	hasLowerLink := false
	for _, entry := range entries {
		lower, ok := strings.CutPrefix(entry.Name(), "lower_")
		if !ok {
			continue
		}
		hasLowerLink = true
		if canAdd, err := canAddQMAPMux(root, lower); canAdd || err != nil {
			return canAdd, false, err
		}
	}
	if _, mux := readQMAPMuxID(root, ifname); mux || hasLowerLink {
		return false, false, nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "type"))
	if err != nil {
		return false, false, err
	}
	linkType, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return false, false, fmt.Errorf("netcfg: read %s link type: %w", ifname, err)
	}
	return false, linkType == unix.ARPHRD_RAWIP, nil
}

// ClaimUserspaceLink prepares a standalone raw-IP netdev for an exclusive
// userspace PDN. The returned function restores its link state and IPv6 sysctls.
func ClaimUserspaceLink(ifname string) (release func() error, err error) {
	_, rawIP, err := PDNLinkCapabilities(ifname)
	if err != nil {
		return nil, err
	}
	if !rawIP {
		return nil, fmt.Errorf("netcfg: %s is not a standalone raw-IP interface", ifname)
	}
	link, err := net.InterfaceByName(ifname)
	if err != nil {
		return nil, err
	}
	addrs, err := link.Addrs()
	if err != nil {
		return nil, err
	}
	for _, addr := range addrs {
		if ip, _, parseErr := net.ParseCIDR(addr.String()); parseErr == nil && ip.IsGlobalUnicast() {
			return nil, fmt.Errorf("netcfg: %s already has a configured IP address", ifname)
		}
	}

	saved := make(map[string][]byte)
	linkRaised := false
	release = func() error {
		if current, err := net.InterfaceByName(ifname); err != nil || current.Index != link.Index {
			return nil // The claimed interface disappeared.
		}
		var restoreErr error
		if linkRaised {
			restoreErr = BringDown(ifname)
		}
		for path, value := range saved {
			restoreErr = errors.Join(restoreErr, os.WriteFile(path, value, 0))
		}
		return restoreErr
	}
	for _, setting := range userspaceIPv6Settings {
		path := filepath.Join(ipv6InterfaceSysctlRoot, ifname, setting)
		value, readErr := os.ReadFile(path)
		if errors.Is(readErr, os.ErrNotExist) {
			continue
		}
		if readErr != nil {
			return nil, errors.Join(readErr, release())
		}
		saved[path] = value
		if err := os.WriteFile(path, []byte("0\n"), 0); err != nil {
			return nil, errors.Join(err, release())
		}
	}
	if link.Flags&net.FlagUp == 0 {
		if err := BringUp(ifname); err != nil {
			return nil, errors.Join(err, release())
		}
		linkRaised = true
	}
	return release, nil
}
