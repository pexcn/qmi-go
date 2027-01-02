//go:build !linux

package netcfg

import "fmt"

func PDNLinkCapabilities(string) (qmap, nativeRawIP bool, err error) {
	return false, false, nil
}

func ClaimUserspaceLink(ifname string) (activate, release func() error, err error) {
	return nil, nil, fmt.Errorf("netcfg: exclusive userspace PDN is unsupported on this platform: %s", ifname)
}
