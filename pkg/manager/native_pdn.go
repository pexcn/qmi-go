package manager

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/iniwex5/qmi-go/pkg/qmi"
)

var (
	ErrNativePDNInUse = errors.New("qmi manager: native data interface is reserved for a userspace PDN")
	ErrNativePDNBusy  = errors.New("qmi manager: native data interface already has a data call")
)

// HasNativePDN reports whether an exclusive PDN currently owns the raw-IP link.
func (m *Manager) HasNativePDN() bool {
	m.dataPlane.mu.Lock()
	defer m.dataPlane.mu.Unlock()
	return m.dataPlane.nativeSession != nil
}

// OpenNativePDN opens a userspace PDN on the modem's standalone raw-IP link.
// It uses the default modem data port and requires exclusive use of the link.
func (m *Manager) OpenNativePDN(ctx context.Context, req PDNRequest) (_ PDNSession, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	m.dataOpMu.Lock()
	defer m.dataOpMu.Unlock()
	m.dataPlane.mu.Lock()
	defer m.dataPlane.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	client, ready, stopping := m.client, m.coreReady, m.state == StateStopping
	defaultBusy := m.desiredConnection || m.state == StateConnected || m.state == StateConnecting ||
		m.handleV4 != 0 || m.handleV6 != 0
	m.mu.RUnlock()
	switch {
	case stopping:
		return nil, ErrManagerStopping
	case !ready || m.dataPlaneDisabled() || (client == nil && m.pdnOps.leaseWDS == nil):
		return nil, ErrServiceNotReady("data-plane")
	case defaultBusy:
		return nil, ErrNativePDNBusy
	case m.dataPlane.nativeSession != nil:
		return nil, ErrNativePDNInUse
	case len(m.dataPlane.sessions) != 0:
		return nil, ErrNativePDNBusy
	case !req.UserspaceOnly || req.MuxID != 0:
		return nil, fmt.Errorf("qmi manager: native PDN requires a userspace-only request without a mux ID")
	}

	ops := m.resolvedPDNOps()
	wds, err := ops.leaseWDS(ctx, client)
	if err != nil {
		return nil, fmt.Errorf("qmi manager: lease native PDN WDS: %w", err)
	}
	var releaseLink func() error
	var handle uint32
	committed := false
	defer func() {
		if committed {
			return
		}
		var cleanupErr error
		if handle != 0 {
			stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			cleanupErr = ops.stop(stopCtx, wds, handle)
			cancel()
		}
		cleanupErr = errors.Join(cleanupErr, ops.releaseWDS(wds))
		if releaseLink != nil {
			cleanupErr = errors.Join(cleanupErr, releaseLink())
		}
		if cleanupErr != nil {
			err = fmt.Errorf("qmi manager: rollback native PDN after %v: %w", err, cleanupErr)
		}
	}()
	status, err := m.queryExistingPacketServiceStatus(ctx, wds)
	if err != nil {
		return nil, fmt.Errorf("qmi manager: check native data port: %w", err)
	}
	if status != qmi.StatusDisconnected {
		return nil, fmt.Errorf("%w: WDS status %d", ErrNativePDNBusy, status)
	}
	iface := m.cfg.Device.NetInterface
	var activateLink func() error
	activateLink, releaseLink, err = ops.claimNativeLink(iface)
	if err != nil {
		return nil, fmt.Errorf("qmi manager: claim native PDN link: %w", err)
	}
	if m.wda == nil {
		m.wda, err = m.createWDAService(ctx)
		if err != nil {
			return nil, fmt.Errorf("qmi manager: allocate WDA for native PDN: %w", err)
		}
	}
	if err := m.ensureModemDataFormat(ctx, dataFormatTargetForMux(0)); err != nil {
		return nil, fmt.Errorf("qmi manager: ensure modem data format (native): %w", err)
	}
	handle, err = ops.start(ctx, wds, req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPDNStart, err)
	}
	// Powering up the data link can depend on the modem already having a
	// call. Use the same dial-before-link order as the default Native PDN.
	if err := activateLink(); err != nil {
		return nil, fmt.Errorf("qmi manager: bring native PDN link %s up: %w", iface, err)
	}
	settings, err := ops.settings(ctx, wds, req.IPFamily)
	if err != nil {
		return nil, fmt.Errorf("qmi manager: read native PDN settings: %w", err)
	}
	if settings == nil {
		return nil, errors.New("qmi manager: native PDN settings are empty")
	}

	m.dataPlane.nextSessionID++
	id := m.dataPlane.nextSessionID
	session := &managedPDNSession{
		manager: m, wds: wds, releaseNativeLink: releaseLink, closeDone: make(chan struct{}),
		snapshot: PDNSnapshot{ID: id, InterfaceName: iface, Handle: handle, Settings: *settings},
	}
	if m.dataPlane.sessions == nil {
		m.dataPlane.sessions = make(map[uint64]*managedPDNSession)
	}
	m.dataPlane.sessions[id] = session
	m.dataPlane.nativeSession = session
	committed = true
	return session, nil
}
