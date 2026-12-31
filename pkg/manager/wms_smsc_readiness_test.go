package manager

import (
	"context"
	"testing"

	"github.com/iniwex5/qmi-go/pkg/qmi"
)

func TestSMSReadinessDoesNotDependOnSMSC(t *testing.T) {
	m := newRecoveryTestManager()
	m.wms = &qmi.WMSService{}
	m.queryWMSRoutes = func(context.Context) (*qmi.WMSRouteConfig, error) {
		return &qmi.WMSRouteConfig{Routes: []qmi.WMSRoute{{MessageType: 0}}}, nil
	}
	m.queryWMSTransportState = func(context.Context) (qmi.WMSTransportNetworkRegistration, error) {
		return qmi.WMSTransportNetworkRegistrationFullService, nil
	}
	ready, fallback, err := m.smsReadyWithContext(context.Background())
	if err != nil {
		t.Fatalf("smsReadyWithContext() error=%v", err)
	}
	if !ready || fallback {
		t.Fatalf("smsReadyWithContext()=(%v,%v), want ready without SMSC", ready, fallback)
	}
}

func TestPreWarmSMSCStoresCurrentIdentityGeneration(t *testing.T) {
	m := newRecoveryTestManager()
	m.queryWMSSMSC = func(context.Context) (string, error) {
		return "+447870002308", nil
	}

	ctx, cancel := m.beginIdentityWarmup()
	defer cancel()
	m.preWarmSMSC(ctx, m.snapshot.IdentityGeneration())

	ids, _ := m.snapshot.Identities()
	if ids.SMSC != "+447870002308" {
		t.Fatalf("identities.SMSC=%q want=%q", ids.SMSC, "+447870002308")
	}
	if got := m.CachedSMSC(); got != ids.SMSC {
		t.Fatalf("CachedSMSC()=%q want=%q", got, ids.SMSC)
	}
}

func TestPreWarmSMSCDropsStaleIdentityGeneration(t *testing.T) {
	m := newRecoveryTestManager()
	m.queryWMSSMSC = func(context.Context) (string, error) {
		return "+447870002308", nil
	}
	staleGeneration := m.snapshot.IdentityGeneration()
	m.snapshot.ResetIdentities(false)

	ctx, cancel := m.beginIdentityWarmup()
	defer cancel()
	m.preWarmSMSC(ctx, staleGeneration)

	ids, _ := m.snapshot.Identities()
	if ids.SMSC != "" {
		t.Fatalf("stale SMSC query repopulated identities: %q", ids.SMSC)
	}
}

func TestIdentityWarmupSupersedesPreviousRead(t *testing.T) {
	m := newRecoveryTestManager()
	generation := m.snapshot.IdentityGeneration()
	oldCtx, cancelOld := m.beginIdentityWarmup()
	defer cancelOld()
	ctx, cancel := m.beginIdentityWarmup()
	defer cancel()

	if oldCtx.Err() != context.Canceled {
		t.Fatalf("previous warmup context = %v, want canceled", oldCtx.Err())
	}
	if m.storeWarmedIdentities(oldCtx, DeviceIdentities{SMSC: "old"}, generation) {
		t.Fatal("superseded warmup wrote identities")
	}
	if !m.storeWarmedIdentities(ctx, DeviceIdentities{SMSC: "new"}, generation) {
		t.Fatal("active warmup could not write identities")
	}
}

func TestGetSIMStatusWithExpiredContextSkipsServiceAllocation(t *testing.T) {
	m := newRecoveryTestManager()
	m.ensureDMSServiceHook = func() (*qmi.DMSService, error) {
		t.Fatal("expired SIM probe tried to allocate DMS service")
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	if _, err := m.GetSIMStatus(ctx); err != context.DeadlineExceeded {
		t.Fatalf("GetSIMStatus() error = %v, want deadline exceeded", err)
	}
}

func TestManagerGetSMSCUsesWMSAndCachesCurrentGeneration(t *testing.T) {
	m := newRecoveryTestManager()
	queries := 0
	m.queryWMSSMSC = func(context.Context) (string, error) {
		queries++
		return " +447870002308 ", nil
	}
	got, err := m.GetSMSC(context.Background())
	if err != nil || got != "+447870002308" {
		t.Fatalf("GetSMSC() = %q, %v", got, err)
	}
	if queries != 1 || m.CachedSMSC() != got {
		t.Fatalf("queries=%d cached=%q", queries, m.CachedSMSC())
	}
}

func TestSMSCDoesNotAffectIdentityOrWMSReadiness(t *testing.T) {
	m := newRecoveryTestManager()
	m.snapshot.UpdateIdentities(DeviceIdentities{ICCID: "iccid", IMSI: "imsi"})
	_, simReady := m.snapshot.IdentityReadiness()
	if !simReady {
		t.Fatal("empty SMSC changed SIM identity readiness")
	}
	var smscOnly DeviceSnapshot
	smscOnly.UpdateIdentities(DeviceIdentities{SMSC: "+447870002308"})
	_, simReady = smscOnly.IdentityReadiness()
	if simReady {
		t.Fatal("SMSC alone must not make SIM identity ready")
	}
	m.wms = &qmi.WMSService{}
	m.queryWMSRoutes = func(context.Context) (*qmi.WMSRouteConfig, error) {
		return &qmi.WMSRouteConfig{Routes: []qmi.WMSRoute{{MessageType: 0}}}, nil
	}
	m.queryWMSTransportState = func(context.Context) (qmi.WMSTransportNetworkRegistration, error) {
		return qmi.WMSTransportNetworkRegistrationFullService, nil
	}
	ready, fallback, err := m.smsReadyWithContext(context.Background())
	if err != nil || !ready || fallback {
		t.Fatalf("smsReadyWithContext() = %v, %v, %v", ready, fallback, err)
	}
}
