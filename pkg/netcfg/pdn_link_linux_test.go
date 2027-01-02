//go:build linux

package netcfg

import (
	"errors"
	"os"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

func TestPDNLinkCapabilitiesUseOnlyTheConfiguredLink(t *testing.T) {
	root := t.TempDir()
	for _, attribute := range []string{"raw_ip", "add_mux", "del_mux"} {
		writeQMAPTopologyFile(t, root, "usb0/qmi/"+attribute, "")
	}
	rawType := strconv.Itoa(unix.ARPHRD_RAWIP)
	writeQMAPTopologyFile(t, root, "wwan0/type", rawType)
	writeQMAPTopologyFile(t, root, "wwan1/type", rawType)
	writeQMAPTopologyFile(t, root, "wwan1/lower_usb0", "")
	writeQMAPTopologyFile(t, root, "eth0/type", "1")
	writeQMAPTopologyFile(t, root, "mux0/type", rawType)
	writeQMAPTopologyFile(t, root, "mux0/lower_missing", "")

	for _, tc := range []struct {
		iface  string
		qmap   bool
		native bool
	}{
		{iface: "usb0", qmap: true},
		{iface: "wwan0", native: true},
		{iface: "wwan1", qmap: true},
		{iface: "eth0"},
		{iface: "mux0"},
	} {
		qmap, native, err := pdnLinkCapabilitiesAt(root, tc.iface)
		if err != nil || qmap != tc.qmap || native != tc.native {
			t.Errorf("%s: QMAP=%t, native=%t, err=%v", tc.iface, qmap, native, err)
		}
	}
	if _, _, err := pdnLinkCapabilitiesAt(root, "missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing netdev: got %v, want os.ErrNotExist", err)
	}
}
