package httpapi

import (
	"testing"
	"time"

	"github.com/nicko170/dismist/internal/api"
	"github.com/nicko170/dismist/internal/model"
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

func TestInactiveVLANDetails(t *testing.T) {
	lldp := []api.LLDPView{
		{Port: "eth0", NativeVLAN: 1, VLANs: []int{1, 20, 25, 40}},
		{Port: "eth1", NativeVLAN: 1, VLANs: []int{35}},
	}
	vaps := []obsVAP{
		{WLANID: "net-kids", Clients: 2},
		{WLANID: "net-guest", Clients: 0},
	}
	networks := []model.Network{
		{ID: "net-kids", SiteID: "s1", SSID: "ebekids", Enabled: true, VLANID: 25},
		{ID: "net-guest", SiteID: "s1", SSID: "ebekiest", Enabled: true, VLANID: 40},
		{ID: "net-other", SiteID: "s1", SSID: "other", Enabled: true, VLANID: 35},
	}
	details := inactiveVLANDetails([]int{25, 35, 40}, lldp, vaps, networks, "s1")
	if len(details) != 3 {
		t.Fatalf("got %d details, want 3", len(details))
	}
	if details[0].VLAN != 25 || details[0].Status != "clients_affected" || details[0].Clients != 2 {
		t.Fatalf("unexpected detail[0]: %+v", details[0])
	}
	if details[1].VLAN != 35 || details[1].Status != "missing_lldp" || details[1].LLDPTagged {
		t.Fatalf("unexpected detail[1] (downstream eth1 ignored): %+v", details[1])
	}
	if details[2].VLAN != 40 || details[2].Status != "idle_lldp" || details[2].Clients != 0 {
		t.Fatalf("unexpected detail[2]: %+v", details[2])
	}
}
