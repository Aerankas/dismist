package httpapi

import (
	"testing"
	"time"
)

func TestUplinkViewLLDPPortFallback(t *testing.T) {
	obs := apObs{
		telemetry: obsTelemetry{
			LastFull: time.Now(),
			LLDP: []obsLLDP{
				{APPort: "", SystemName: "sw-empty", PortID: "Gi0/7"},
				{APPort: "eth1", SystemName: "sw-eth1", PortID: "Gi0/8"},
			},
		},
	}
	view := uplinkView(obs)
	if len(view.LLDP) != 2 {
		t.Fatalf("got %d LLDP entries, want 2", len(view.LLDP))
	}
	if view.LLDP[0].Port != "eth0" {
		t.Errorf("empty APPort mapped to %q, want %q", view.LLDP[0].Port, "eth0")
	}
	if view.LLDP[1].Port != "eth1" {
		t.Errorf("explicit APPort mapped to %q, want %q", view.LLDP[1].Port, "eth1")
	}
}
