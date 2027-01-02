package manager

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/iniwex5/qmi-go/pkg/qmi"
)

func TestOpenNativePDNOwnershipAndRollback(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       qmi.ConnectionStatus
		dialFail     bool
		linkFail     bool
		settingsFail bool
		want         []string
	}{
		{
			name: "exclusive userspace call", status: qmi.StatusDisconnected,
			want: []string{"lease", "status", "claim", "format", "start", "activate", "settings", "stop", "release WDS", "release link"},
		},
		{
			name: "release after settings failure", status: qmi.StatusDisconnected, settingsFail: true,
			want: []string{"lease", "status", "claim", "format", "start", "activate", "settings", "stop", "release WDS", "release link"},
		},
		{
			name: "link stays down after dial failure", status: qmi.StatusDisconnected, dialFail: true,
			want: []string{"lease", "status", "claim", "format", "start", "release WDS", "release link"},
		},
		{
			name: "stop call after link activation timeout", status: qmi.StatusDisconnected, linkFail: true,
			want: []string{"lease", "status", "claim", "format", "start", "activate", "stop", "release WDS", "release link"},
		},
		{
			name: "existing call keeps the link", status: qmi.StatusConnected,
			want: []string{"lease", "status", "release WDS"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			m := newRecoveryTestManager()
			m.cfg.Device.NetInterface = "wwan0"
			m.coreReady = true
			m.wda = &qmi.WDAService{}
			var events []string
			m.getDataFormatFn = func(context.Context) (*qmi.DataFormat, error) {
				events = append(events, "format")
				format := dataFormatTargetForMux(0)
				return &format, nil
			}
			m.queryExistingPacketServiceState = func(context.Context, *qmi.WDSService) (qmi.ConnectionStatus, error) {
				events = append(events, "status")
				return tc.status, nil
			}
			m.pdnOps = pdnOps{
				leaseWDS: func(context.Context, *qmi.Client) (*qmi.WDSService, error) {
					events = append(events, "lease")
					return &qmi.WDSService{}, nil
				},
				claimNativeLink: func(iface string) (func() error, func() error, error) {
					events = append(events, "claim")
					if iface != "wwan0" {
						t.Fatalf("claimed %s", iface)
					}
					return func() error {
							events = append(events, "activate")
							if tc.linkFail {
								return os.ErrDeadlineExceeded
							}
							return nil
						}, func() error {
							events = append(events, "release link")
							return nil
						}, nil
				},
				start: func(_ context.Context, _ *qmi.WDSService, req PDNRequest) (uint32, error) {
					events = append(events, "start")
					if req.APN != "ims" || req.MuxID != 0 || !req.UserspaceOnly {
						t.Fatalf("request = %+v", req)
					}
					if tc.dialFail {
						return 0, errors.New("dial failed")
					}
					return 42, nil
				},
				settings: func(context.Context, *qmi.WDSService, uint8) (*qmi.RuntimeSettings, error) {
					events = append(events, "settings")
					if tc.settingsFail {
						return nil, errors.New("settings failed")
					}
					return &qmi.RuntimeSettings{}, nil
				},
				stop: func(context.Context, *qmi.WDSService, uint32) error {
					events = append(events, "stop")
					return nil
				},
				releaseWDS: func(*qmi.WDSService) error {
					events = append(events, "release WDS")
					return nil
				},
			}
			req := PDNRequest{APN: "ims", IPFamily: qmi.IpFamilyV4, UserspaceOnly: true}
			session, err := m.OpenNativePDN(ctx, req)
			switch {
			case tc.status == qmi.StatusConnected:
				if !errors.Is(err, ErrNativePDNBusy) {
					t.Fatalf("OpenNativePDN() = %v, want ErrNativePDNBusy", err)
				}
			case tc.dialFail:
				if !errors.Is(err, ErrPDNStart) {
					t.Fatalf("OpenNativePDN() = %v, want ErrPDNStart", err)
				}
			case tc.linkFail:
				if !errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, ErrPDNStart) {
					t.Fatalf("OpenNativePDN() = %v, want link timeout", err)
				}
			case tc.settingsFail:
				if err == nil {
					t.Fatal("OpenNativePDN() succeeded despite settings failure")
				}
			default:
				if err != nil || session.Snapshot().InterfaceName != "wwan0" {
					t.Fatalf("OpenNativePDN() = %v, %v", session, err)
				}
				if _, err := m.OpenNativePDN(ctx, req); !errors.Is(err, ErrNativePDNInUse) {
					t.Fatalf("second native call = %v, want ErrNativePDNInUse", err)
				}
				if err := m.Connect(); !errors.Is(err, ErrNativePDNInUse) {
					t.Fatalf("default data call = %v, want ErrNativePDNInUse", err)
				}
				if _, err := m.ConvergeDataPlane(ctx, DataPlaneSpec{Mode: DataPlaneModeNative}); !errors.Is(err, ErrNativePDNInUse) {
					t.Fatalf("topology change = %v, want ErrNativePDNInUse", err)
				}
				if err := session.Close(ctx); err != nil {
					t.Fatalf("Close() = %v", err)
				}
			}
			if m.HasNativePDN() || !reflect.DeepEqual(events, tc.want) {
				t.Fatalf("native PDN still live=%t, events=%v, want %v", m.HasNativePDN(), events, tc.want)
			}
		})
	}
}
