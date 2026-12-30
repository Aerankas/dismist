package controller

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nicko170/dismist/internal/telemetry"
)

func testVLANServer(wlanID string) *Server {
	cfg, _ := json.Marshal(map[string]any{
		"WLANs": []map[string]any{
			{"ID": wlanID, "SSID": "ebekids", "Enabled": true, "Vlans": []string{"25"}},
		},
	})
	return &Server{config: cfg, onEvent: func(Event) {}}
}

func TestInactiveVLANsLLDPClassification(t *testing.T) {
	const wlanID = "87cd576b-5042-47db-8c83-1b68be13939f"
	baseTime := time.Date(2026, 12, 29, 15, 0, 0, 0, time.UTC)

	t.Run("LLDP-tagged with zero clients emits info and escalates when client joins", func(t *testing.T) {
		s := testVLANServer(wlanID)
		s.stats.InactiveVLANs = []int{25, 25}
		s.stats.LLDP = []telemetry.LLDPNeighbor{
			{APPort: "eth0", NativeVLAN: 1, VLANs: []telemetry.LLDPVLAN{{ID: 1}, {ID: 25}}},
		}
		s.stats.VAPs = []telemetry.VAP{{WLANID: wlanID, Clients: 0}}

		s.inactiveVLANsLocked(baseTime)
		if len(s.pendingEvents) != 1 {
			t.Fatalf("got %d events, want 1", len(s.pendingEvents))
		}
		infoEv := s.pendingEvents[0]
		if infoEv.Severity != SeverityInfo || !strings.Contains(infoEv.Detail, "tagged on switch via LLDP") {
			t.Fatalf("unexpected idle event: %+v", infoEv)
		}

		// No duplicate event when state is unchanged.
		s.inactiveVLANsLocked(baseTime.Add(time.Minute))
		if len(s.pendingEvents) != 1 {
			t.Fatalf("expected no duplicate event, got %d", len(s.pendingEvents))
		}

		// Escalate to warning when a client associates while VLAN remains inactive.
		s.stats.VAPs = []telemetry.VAP{{WLANID: wlanID, Clients: 2}}
		s.inactiveVLANsLocked(baseTime.Add(2 * time.Minute))
		if len(s.pendingEvents) != 2 {
			t.Fatalf("expected escalation event, got %d", len(s.pendingEvents))
		}
		warnEv := s.pendingEvents[1]
		if warnEv.Severity != SeverityWarning || len(warnEv.Corrects) != 1 || warnEv.Corrects[0] != infoEv.ID {
			t.Fatalf("unexpected escalation event: %+v", warnEv)
		}
		if !strings.Contains(warnEv.Detail, "tagged on switch via LLDP; clients associated") {
			t.Fatalf("expected LLDP + clients context in detail, got %q", warnEv.Detail)
		}

		// Warning stays latched when client disconnects.
		s.stats.VAPs = []telemetry.VAP{{WLANID: wlanID, Clients: 0}}
		s.inactiveVLANsLocked(baseTime.Add(3 * time.Minute))
		if len(s.pendingEvents) != 2 {
			t.Fatalf("expected clients warning to stay latched, got %d events", len(s.pendingEvents))
		}

		// Resolve when VLAN becomes active.
		s.stats.InactiveVLANs = nil
		s.inactiveVLANsLocked(baseTime.Add(4 * time.Minute))
		if len(s.pendingEvents) != 3 {
			t.Fatalf("expected resolve event, got %d", len(s.pendingEvents))
		}
		resEv := s.pendingEvents[2]
		if resEv.Severity != SeverityInfo || len(resEv.Corrects) != 1 || resEv.Corrects[0] != warnEv.ID {
			t.Fatalf("unexpected resolve event: %+v", resEv)
		}
	})

	t.Run("pre-LLDP warning transitions to info once LLDP arrives confirming idle VLAN", func(t *testing.T) {
		s := testVLANServer(wlanID)
		s.stats.InactiveVLANs = []int{25}
		s.inactiveVLANsLocked(baseTime)
		if len(s.pendingEvents) != 1 || s.pendingEvents[0].Severity != SeverityWarning {
			t.Fatalf("expected initial no_lldp warning, got %+v", s.pendingEvents)
		}
		firstID := s.pendingEvents[0].ID
		s.stats.LLDP = []telemetry.LLDPNeighbor{
			{APPort: "", NativeVLAN: 1, VLANs: []telemetry.LLDPVLAN{{ID: 25}}},
		}
		s.inactiveVLANsLocked(baseTime.Add(time.Minute))
		if len(s.pendingEvents) != 2 {
			t.Fatalf("expected transition event, got %d", len(s.pendingEvents))
		}
		ev := s.pendingEvents[1]
		if ev.Severity != SeverityInfo || len(ev.Corrects) != 1 || ev.Corrects[0] != firstID {
			t.Fatalf("expected info event correcting %s, got %+v", firstID, ev)
		}
	})

	t.Run("multi-port LLDP scopes to uplink eth0 and ignores downstream eth1", func(t *testing.T) {
		s := testVLANServer(wlanID)
		s.stats.InactiveVLANs = []int{25}
		s.stats.LLDP = []telemetry.LLDPNeighbor{
			{APPort: "eth0", NativeVLAN: 1, VLANs: []telemetry.LLDPVLAN{{ID: 20}}},
			{APPort: "eth1", NativeVLAN: 1, VLANs: []telemetry.LLDPVLAN{{ID: 25}}},
		}
		s.inactiveVLANsLocked(baseTime)
		if len(s.pendingEvents) != 1 {
			t.Fatalf("got %d events, want 1", len(s.pendingEvents))
		}
		ev := s.pendingEvents[0]
		if ev.Severity != SeverityWarning || !strings.Contains(ev.Detail, "missing from switch LLDP VLAN list") {
			t.Fatalf("expected eth0-scoped missing_lldp warning, got %+v", ev)
		}
	})

	t.Run("native VLAN counts as LLDP-advertised", func(t *testing.T) {
		s := testVLANServer(wlanID)
		s.stats.InactiveVLANs = []int{25}
		s.stats.LLDP = []telemetry.LLDPNeighbor{
			{APPort: "eth0", NativeVLAN: 25},
		}
		s.inactiveVLANsLocked(baseTime)
		if len(s.pendingEvents) != 1 || s.pendingEvents[0].Severity != SeverityInfo {
			t.Fatalf("expected info for LLDP native VLAN, got %+v", s.pendingEvents)
		}
	})

	t.Run("LLDP-tagged idle escalates when LLDP drops the VLAN", func(t *testing.T) {
		s := testVLANServer(wlanID)
		s.stats.InactiveVLANs = []int{25}
		s.stats.LLDP = []telemetry.LLDPNeighbor{
			{NativeVLAN: 1, VLANs: []telemetry.LLDPVLAN{{ID: 1}, {ID: 25}}},
		}
		s.inactiveVLANsLocked(baseTime)
		s.stats.LLDP = []telemetry.LLDPNeighbor{
			{NativeVLAN: 1, VLANs: []telemetry.LLDPVLAN{{ID: 1}}},
		}
		s.inactiveVLANsLocked(baseTime.Add(time.Minute))
		if len(s.pendingEvents) != 2 {
			t.Fatalf("expected escalation event, got %d", len(s.pendingEvents))
		}
		warnEv := s.pendingEvents[1]
		if warnEv.Severity != SeverityWarning || !strings.Contains(warnEv.Detail, "missing from switch LLDP VLAN list") {
			t.Fatalf("unexpected warning event: %+v", warnEv)
		}
	})

	t.Run("no LLDP VLANs keeps warning with default wording", func(t *testing.T) {
		s := testVLANServer(wlanID)
		s.stats.InactiveVLANs = []int{25}
		s.inactiveVLANsLocked(baseTime)
		if len(s.pendingEvents) != 1 {
			t.Fatalf("got %d events, want 1", len(s.pendingEvents))
		}
		ev := s.pendingEvents[0]
		if ev.Severity != SeverityWarning || ev.Detail != "used by ebekids" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	})
}
