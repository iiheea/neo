package client

import (
	"context"
	"errors"
	"testing"

	"rain/internal/kernel"
)

func TestMaintenanceProtectsOnlyExecutablesInUse(t *testing.T) {
	for _, phase := range []kernel.Phase{kernel.Idle, kernel.Starting, kernel.Running, kernel.Stopping} {
		for _, kind := range []string{"app", "xray", "sing", "mihomo"} {
			c := &Controller{status: kernel.Status{Phase: phase}}
			err := c.BeginMaintenance(kind)
			wantBlocked := phase != kernel.Idle && (kind == "app" || kind == "xray")
			if (err != nil) != wantBlocked || c.maintenanceBusy == wantBlocked {
				t.Fatalf("kind=%s phase=%d: blocked=%v locked=%v", kind, phase, err, c.maintenanceBusy)
			}
			if wantBlocked {
				var blocked *MaintenanceBlockedError
				if !errors.As(err, &blocked) || blocked.Reason == "" {
					t.Fatalf("missing installation precondition: %v", err)
				}
			} else {
				if c.BeginMaintenance(kind) == nil {
					t.Fatal("second installation obtained the same lock")
				}
				c.SetMaintenanceBusy(false)
				if c.maintenanceBusy {
					t.Fatal("completed installation leaked its lock")
				}
			}
		}
	}
}

func TestMaintenanceWaitsForTUNAndActiveXrayJobs(t *testing.T) {
	c := &Controller{status: kernel.Status{Phase: kernel.Running}, network: NetworkView{TUN: true}}
	if c.BeginMaintenance("sing") == nil {
		t.Fatal("running TUN helper can be overwritten")
	}
	if err := c.BeginMaintenance("mihomo"); err != nil {
		t.Fatalf("unused optional core blocked by TUN: %v", err)
	}
	c.SetMaintenanceBusy(false)
	c.network = NetworkView{Busy: true}
	if c.BeginMaintenance("sing") == nil {
		t.Fatal("TUN transition can race installation")
	}
	c.network = NetworkView{}
	c.status = kernel.Status{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.probeCancel = cancel
	if c.BeginMaintenance("xray") == nil {
		t.Fatal("active latency probe lost its binary protection")
	}
	if ctx.Err() != nil {
		t.Fatal("maintenance interrupted an existing probe")
	}
	c.probeCancel = nil
	c.health.wantConnected = true
	if c.BeginMaintenance("xray") == nil {
		t.Fatal("pending reconnect lost its binary protection")
	}
	c.health.wantConnected = false
	if c.BeginMaintenance("unknown") == nil {
		t.Fatal("unknown maintenance type was allowed")
	}
}
