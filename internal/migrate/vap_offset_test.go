package migrate

import (
	"strings"
	"testing"

	"github.com/nicko170/dismist/internal/model"
)

func TestLiftNetworkBSSIDIndexOffset012(t *testing.T) {
	const (
		netID  = "00000000-0000-4000-8000-000000000001"
		ap012  = "a8-f7-d9-03-d9-b4"
		ap015  = "02-aa-00-00-00-01"
		fw012  = "apfw-0.12.27458-lollys-95b8"
		fw015  = "apfw-0.15.35064-noro-84df"
	)
	eff := map[string]any{
		"WLANs": []any{
			map[string]any{
				"ID":          netID,
				"Auth":        map[string]any{"Type": "psk", "AKM": map[string]any{"WPA2_PSK": true}},
				"BandConfigs": []any{map[string]any{"Band": "5", "BSSIDIndex": float64(1)}},
			},
		},
	}

	t.Run("0.12 shifts wl0.2 down to BSSID index 1", func(t *testing.T) {
		net := model.Network{ID: netID, SiteID: "s1", SSID: "ebekiest"}
		var lift NetworkLift
		err := liftNetwork(&net, eff, []string{ap012},
			map[string][]model.VAPRecord{ap012: {{Dev: "wl0.2", WLANID: netID}, {Dev: "wl1.2", WLANID: netID}}},
			map[string]string{ap012: fw012}, &lift)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if net.BSSIDIndex != 1 || lift.BSSIDSource != "measured" {
			t.Fatalf("got index=%d source=%q, want index=1 source=measured", net.BSSIDIndex, lift.BSSIDSource)
		}
	})

	t.Run("mixed 0.12 and 0.15 APs agree on BSSID index 1", func(t *testing.T) {
		net := model.Network{ID: netID, SiteID: "s1", SSID: "mixed"}
		var lift NetworkLift
		err := liftNetwork(&net, eff, []string{ap012, ap015},
			map[string][]model.VAPRecord{
				ap012: {{Dev: "wl0.2", WLANID: netID}},
				ap015: {{Dev: "wl0.1", WLANID: netID}},
			},
			map[string]string{ap012: fw012, ap015: fw015}, &lift)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if net.BSSIDIndex != 1 {
			t.Fatalf("got index=%d, want 1", net.BSSIDIndex)
		}
	})

	t.Run("0.12 rejects wl0.1 because offset index is 0", func(t *testing.T) {
		net := model.Network{ID: netID, SiteID: "s1", SSID: "invalid"}
		var lift NetworkLift
		err := liftNetwork(&net, eff, []string{ap012},
			map[string][]model.VAPRecord{ap012: {{Dev: "wl0.1", WLANID: netID}}},
			map[string]string{ap012: fw012}, &lift)
		if err == nil || !strings.Contains(err.Error(), "offset 1") {
			t.Fatalf("expected offset-1 refusal error for wl0.1 on apfw-0.12, got %v", err)
		}
	})

	t.Run("rejects non-digit VAP suffix", func(t *testing.T) {
		net := model.Network{ID: netID, SiteID: "s1", SSID: "invalid-suffix"}
		var lift NetworkLift
		err := liftNetwork(&net, eff, []string{ap012},
			map[string][]model.VAPRecord{ap012: {{Dev: "wl0.+2", WLANID: netID}}},
			map[string]string{ap012: fw012}, &lift)
		if err == nil {
			t.Fatal("expected error for non-digit VAP suffix wl0.+2")
		}
	})

	t.Run("rejects predicted BSSID index 15 on 0.12 site", func(t *testing.T) {
		eff15 := map[string]any{
			"WLANs": []any{
				map[string]any{
					"ID":          netID,
					"Auth":        map[string]any{"Type": "psk", "AKM": map[string]any{"WPA2_PSK": true}},
					"BandConfigs": []any{map[string]any{"Band": "5", "BSSIDIndex": float64(15)}},
				},
			},
		}
		net := model.Network{ID: netID, SiteID: "s1", SSID: "too-high"}
		var lift NetworkLift
		err := liftNetwork(&net, eff15, []string{ap012}, nil, map[string]string{ap012: fw012}, &lift)
		if err == nil || !strings.Contains(err.Error(), "exceeds site maximum 14") {
			t.Fatalf("expected max-14 refusal error, got %v", err)
		}
	})
}
