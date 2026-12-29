package controller

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nicko170/dismist/internal/aptemplate"
	"github.com/nicko170/dismist/internal/telemetry"
)

func multiWLANTestConfig(t *testing.T, timestamp float64) []byte {
	t.Helper()
	var config map[string]any
	if err := json.Unmarshal(aptemplate.Default(), &config); err != nil {
		t.Fatal(err)
	}
	config["Timestamp"] = timestamp
	config["Country"] = "AU"
	for _, raw := range config["Radios"].([]any) {
		radio := raw.(map[string]any)
		radio["CCRev"] = "AU/890"
		rrm := radio["RRM"].(map[string]any)
		switch radio["Band"] {
		case "5":
			radio["Channel"], radio["Width"], radio["Power"] = 36, 80, 10
			rrm["Channel"], rrm["Width"], rrm["Power"] = 36, 80, 10
		case "2.4":
			radio["Channel"], radio["Width"], radio["Power"] = 11, 20, 6
			rrm["Channel"], rrm["Width"], rrm["Power"] = 11, 20, 6
		}
	}
	templateBytes, err := json.Marshal(config["WLANs"].([]any)[0])
	if err != nil {
		t.Fatal(err)
	}
	makeWLAN := func(id, ssid string, bands []string, index int) map[string]any {
		var wlan map[string]any
		if err := json.Unmarshal(templateBytes, &wlan); err != nil {
			t.Fatal(err)
		}
		wlan["ID"] = id
		wlan["SSID"] = ssid
		wlan["Enabled"] = true
		wlan["Bands"] = bands
		wlan["Vlans"] = []any{"1"}
		wlan["Auth"].(map[string]any)["PSK"] = "example-passphrase"
		bandConfigs := make([]any, 0, len(bands))
		for _, band := range bands {
			bandConfigs = append(bandConfigs, map[string]any{
				"Band":       band,
				"BSSIDIndex": index,
			})
		}
		wlan["BandConfigs"] = bandConfigs
		return wlan
	}
	config["WLANs"] = []any{
		makeWLAN("00000000-0000-4000-8000-000000000001", "primary", []string{"2.4", "5"}, 1),
		makeWLAN("00000000-0000-4000-8000-000000000002", "secondary", []string{"5"}, 2),
		makeWLAN("00000000-0000-4000-8000-000000000004", "iot", []string{"2.4"}, 4),
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func baseVerifySnapshot(ts float64, at time.Time, vaps []telemetry.VAP) TelemetrySnapshot {
	return TelemetrySnapshot{
		LastFull:        at,
		ConfigTimestamp: ts,
		Health:          telemetry.Health{Country: "AU"},
		Radios: []telemetry.RadioStats{
			{Role: telemetry.RoleAccess, Band: telemetry.Band5, Channel: 36, WidthMHz: 80, MaxTxPowerDBm: 10},
			{Role: telemetry.RoleAccess, Band: telemetry.Band24, Channel: 11, WidthMHz: 20, MaxTxPowerDBm: 6},
		},
		VAPs: vaps,
	}
}

func TestVerifyConfigBSSIDIndexOffset012(t *testing.T) {
	const ts = 100.0
	const fw012 = "apfw-0.12.27458-lollys-95b8"
	deliveredAt := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	statsAt := deliveredAt.Add(time.Minute)
	now := deliveredAt.Add(2 * time.Minute)
	pending := pendingVerification{
		delivery: ConfigDelivery{
			Revision:  1,
			Timestamp: ts,
			At:        deliveredAt,
			Config:    multiWLANTestConfig(t, ts),
		},
	}

	matchingVAPs := []telemetry.VAP{
		{WLANID: "00000000-0000-4000-8000-000000000001", SSID: "primary", Band: telemetry.Band24, Interface: "wl1.2"},
		{WLANID: "00000000-0000-4000-8000-000000000001", SSID: "primary", Band: telemetry.Band5, Interface: "wl0.2"},
		{WLANID: "00000000-0000-4000-8000-000000000002", SSID: "secondary", Band: telemetry.Band5, Interface: "wl0.3"},
		{WLANID: "00000000-0000-4000-8000-000000000004", SSID: "iot", Band: telemetry.Band24, Interface: "wl1.5"},
	}
	res := verifyConfig(pending, baseVerifySnapshot(ts, statsAt, matchingVAPs), true, fw012, "none", now)
	if !res.OK || len(res.Mismatches) != 0 {
		t.Fatalf("expected apfw-0.12 matching VAPs to pass, got %+v", res)
	}

	for _, badDev := range []string{"wl0.1", "wl0.3"} {
		badVAPs := append([]telemetry.VAP(nil), matchingVAPs...)
		badVAPs[1].Interface = badDev
		res := verifyConfig(pending, baseVerifySnapshot(ts, statsAt, badVAPs), true, fw012, "none", now)
		if res.OK {
			t.Fatalf("expected %s for BSSIDIndex 1 on %s to fail", badDev, fw012)
		}
		joined := strings.Join(res.Mismatches, "; ")
		want := "expected VAP index 2 (BSSID index 1 + 1 for " + fw012 + ")"
		if !strings.Contains(joined, want) {
			t.Fatalf("expected mismatch containing %q, got %q", want, joined)
		}
	}
}

func TestVerifyConfigBSSIDIndexOffset015(t *testing.T) {
	const ts = 100.0
	const fw015 = "apfw-0.15.35064-noro-84df"
	deliveredAt := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	statsAt := deliveredAt.Add(time.Minute)
	now := deliveredAt.Add(2 * time.Minute)
	pending := pendingVerification{
		delivery: ConfigDelivery{
			Revision:  1,
			Timestamp: ts,
			At:        deliveredAt,
			Config:    labConfig(t, ts),
		},
	}

	okVAPs := []telemetry.VAP{
		{WLANID: "00000000-0000-4000-8000-000000000001", SSID: "Example", Band: telemetry.Band24, Interface: "wl1.1"},
		{WLANID: "00000000-0000-4000-8000-000000000001", SSID: "Example", Band: telemetry.Band5, Interface: "wl0.1"},
	}
	res := verifyConfig(pending, baseVerifySnapshot(ts, statsAt, okVAPs), true, fw015, "none", now)
	if !res.OK || len(res.Mismatches) != 0 {
		t.Fatalf("expected apfw-0.15 wl0.1/wl1.1 to pass, got %+v", res)
	}

	badVAPs := []telemetry.VAP{
		{WLANID: "00000000-0000-4000-8000-000000000001", SSID: "Example", Band: telemetry.Band24, Interface: "wl1.1"},
		{WLANID: "00000000-0000-4000-8000-000000000001", SSID: "Example", Band: telemetry.Band5, Interface: "wl0.2"},
	}
	res = verifyConfig(pending, baseVerifySnapshot(ts, statsAt, badVAPs), true, fw015, "none", now)
	if res.OK {
		t.Fatalf("expected wl0.2 for BSSIDIndex 1 on %s to fail", fw015)
	}
	joined := strings.Join(res.Mismatches, "; ")
	if !strings.Contains(joined, "expected BSSID index 1") {
		t.Fatalf("expected mismatch containing %q, got %q", "expected BSSID index 1", joined)
	}
}
