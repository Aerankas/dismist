package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nicko170/dismist/internal/api"
	"github.com/nicko170/dismist/internal/model"
)

type fakeSteeringBackend struct {
	view       api.SteeringView
	savedCfg   api.SteeringConfigInput
	applyInput api.SteeringApplyInput
	applyDry   bool
	resetMAC   string
	resetAll   bool
}

func (f *fakeSteeringBackend) View(siteID string) (api.SteeringView, error) {
	v := f.view
	v.SiteID = siteID
	return v, nil
}

func (f *fakeSteeringBackend) PutConfig(siteID string, input api.SteeringConfigInput) (api.SteeringConfigView, error) {
	f.savedCfg = input
	now := time.Now().UTC()
	return api.SteeringConfigView{
		Mode: input.Mode, Bands: input.Bands, MaxMovesPerRun: input.MaxMovesPerRun,
		APMinUptimeSec: input.APMinUptimeSec, ClientMinDwellSec: input.ClientMinDwellSec,
		CongestedUtilPct: input.CongestedUtilPct, CongestedOwnBSSPct: input.CongestedOwnBSSPct,
		SustainedCongestionMin: input.SustainedCongestionMin, MinUtilHeadroomPct: input.MinUtilHeadroomPct,
		MinRSSIGainDB: input.MinRSSIGainDB, TargetRSSIFloorDBm: input.TargetRSSIFloorDBm,
		HistoryDays: input.HistoryDays, CooldownStepsMin: input.CooldownStepsMin,
		QuietHours: input.QuietHours, UpdatedAt: &now,
	}, nil
}

func (f *fakeSteeringBackend) Apply(siteID string, input api.SteeringApplyInput, dryRun bool, _ string) (api.SteeringApplyResult, error) {
	f.applyInput = input
	f.applyDry = dryRun
	status := "accepted"
	if dryRun {
		status = "dry_run"
	}
	return api.SteeringApplyResult{
		SiteID: siteID, Mode: "partial", DryRun: dryRun,
		Applied: []api.SteeringApplyItemView{
			{MAC: "1c-53-f9-4f-7a-63", Name: "basement-camera", Category: "AFFINITY", FromAP: "funhouse", TargetAP: "basement", Status: status, ActionID: "act-1"},
		},
	}, nil
}

func (f *fakeSteeringBackend) ResetBackoff(_ string, mac string) error {
	f.resetMAC = mac
	return nil
}

func (f *fakeSteeringBackend) ResetAllBackoffs(string) error {
	f.resetAll = true
	return nil
}

func TestSteeringEndpointsAndAudit(t *testing.T) {
	f := newV1Fixture(t)
	siteID := "home"

	// 501 when Steering backend is nil.
	rec := f.call(t, http.MethodGet, "/api/sites/"+siteID+"/steering", "")
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("expected 501 when Steering nil, got %d: %s", rec.Code, rec.Body.String())
	}

	fake := &fakeSteeringBackend{
		view: api.SteeringView{
			IntervalSec:     60,
			Config:          api.SteeringConfigView{Mode: "manual", Bands: []string{"2.4"}, CooldownStepsMin: []int{10}},
			Recommendations: []api.SteeringRecommendationView{},
			Suppressed:      []api.SteeringSuppressedView{},
			StickyClients:   []api.SteeringBackoffView{},
			Affinities:      []api.SteeringAffinityView{},
		},
	}
	log := &fakeHistory{}
	meta := &fakeClientMeta{}
	f.server.UseConfig(Config{Steering: fake, History: log, ClientMeta: meta})

	// GET steering.
	gotView := decodeInto[api.SteeringView](t, f.call(t, http.MethodGet, "/api/sites/"+siteID+"/steering", ""), http.StatusOK)
	if gotView.SiteID != siteID || gotView.Config.Mode != "manual" {
		t.Fatalf("unexpected view: %+v", gotView)
	}

	// PUT invalid mode -> 400.
	bad := f.call(t, http.MethodPut, "/api/sites/"+siteID+"/steering", `{"mode":"bogus","bands":["2.4"],"max_moves_per_run":2,"congested_util_pct":50,"congested_own_bss_pct":25,"min_rssi_gain_db":6,"target_rssi_floor_dbm":-72,"history_days":30,"cooldown_steps_min":[10]}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid mode, got %d: %s", bad.Code, bad.Body.String())
	}

	// PUT valid config.
	putBody := `{"mode":"partial","bands":["2.4","5"],"max_moves_per_run":2,"ap_min_uptime_sec":300,"client_min_dwell_sec":300,"congested_util_pct":50,"congested_own_bss_pct":25,"sustained_congestion_min":10,"min_util_headroom_pct":15,"min_rssi_gain_db":6,"target_rssi_floor_dbm":-72,"history_days":30,"cooldown_steps_min":[10,30],"quiet_hours":{"enabled":true,"start":"22:00","end":"07:00"}}`
	saved := decodeInto[api.SteeringConfigView](t, f.call(t, http.MethodPut, "/api/sites/"+siteID+"/steering", putBody), http.StatusOK)
	if saved.Mode != "partial" || len(saved.Bands) != 2 || fake.savedCfg.QuietHours == nil || !fake.savedCfg.QuietHours.Enabled {
		t.Fatalf("unexpected saved config: %+v", saved)
	}

	// POST apply dry-run does NOT record a Site Changes action.
	entriesBefore := len(log.entries)
	dryRes := decodeInto[api.SteeringApplyResult](t, f.call(t, http.MethodPost, "/api/sites/"+siteID+"/steering/apply?dry_run=1", `{"mac":"1c:53:f9:4f:7a:63"}`), http.StatusOK)
	if !dryRes.DryRun || fake.applyInput.MAC != "1c-53-f9-4f-7a-63" || len(log.entries) != entriesBefore {
		t.Fatalf("unexpected dry-run apply: %+v entries=%d", dryRes, len(log.entries))
	}

	// POST apply execute records a manual steer action in Site Changes.
	execRes := decodeInto[api.SteeringApplyResult](t, f.call(t, http.MethodPost, "/api/sites/"+siteID+"/steering/apply", `{"mac":"1c:53:f9:4f:7a:63"}`), http.StatusOK)
	if execRes.DryRun || len(execRes.Applied) != 1 || len(log.entries) != entriesBefore+1 {
		t.Fatalf("expected manual apply action recorded: %+v entries=%+v", execRes, log.entries)
	}

	// DELETE backoff and POST backoff reset.
	if rec := f.call(t, http.MethodDelete, "/api/sites/"+siteID+"/steering/backoff/1c:53:f9:4f:7a:63", ""); rec.Code != http.StatusOK || fake.resetMAC != "1c-53-f9-4f-7a-63" {
		t.Fatalf("reset single backoff failed: %d %q", rec.Code, fake.resetMAC)
	}
	if rec := f.call(t, http.MethodPost, "/api/sites/"+siteID+"/steering/backoff/reset", ""); rec.Code != http.StatusOK || !fake.resetAll {
		t.Fatalf("reset all backoffs failed: %d %v", rec.Code, fake.resetAll)
	}

	// POST apply with chunked / unknown ContentLength (-1) must still decode {"mac": ...}
	// instead of silently running a site-wide batch apply.
	fake.applyInput = api.SteeringApplyInput{}
	chunkedReq := httptest.NewRequest(http.MethodPost, "/api/sites/"+siteID+"/steering/apply?dry_run=1", strings.NewReader(`{"mac":"1c:53:f9:4f:7a:63"}`))
	chunkedReq.ContentLength = -1
	chunkedReq.Header.Set("Content-Type", "application/json")
	chunkedRec := httptest.NewRecorder()
	f.server.ServeHTTP(chunkedRec, chunkedReq)
	if chunkedRec.Code != http.StatusOK || fake.applyInput.MAC != "1c-53-f9-4f-7a-63" {
		t.Fatalf("chunked apply failed to decode MAC: code=%d mac=%q body=%s", chunkedRec.Code, fake.applyInput.MAC, chunkedRec.Body.String())
	}

	// PUT client meta canonicalizes AP name -> AP ID and rejects orphan prefer policy.
	apID := homeAP
	state := f.store.Snapshot()
	apName := ""
	for _, ap := range state.APs {
		if ap.ID == apID {
			apName = ap.Name
			break
		}
	}
	savedMeta := decodeInto[api.ClientMeta](t, f.call(t, http.MethodPut, "/api/clients/1c:53:f9:4f:7a:63/meta", `{"alias":"Basement Cam","notes":"","preferred_ap":"`+apName+`","steering_policy":"prefer"}`), http.StatusOK)
	if savedMeta.PreferredAP != apID || savedMeta.SteeringPolicy != model.SteeringPolicyPrefer {
		t.Fatalf("expected canonicalized AP ID %q, got meta: %+v", apID, savedMeta)
	}
	orphanPolicy := f.call(t, http.MethodPut, "/api/clients/1c:53:f9:4f:7a:63/meta", `{"alias":"","notes":"","preferred_ap":"","steering_policy":"prefer"}`)
	if orphanPolicy.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for prefer policy without preferred_ap, got %d: %s", orphanPolicy.Code, orphanPolicy.Body.String())
	}
	// Unknown AP rejected.
	badMeta := f.call(t, http.MethodPut, "/api/clients/1c:53:f9:4f:7a:63/meta", `{"alias":"","notes":"","preferred_ap":"does-not-exist","steering_policy":"prefer"}`)
	if badMeta.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown preferred_ap, got %d: %s", badMeta.Code, badMeta.Body.String())
	}
	var errResp map[string]any
	_ = json.Unmarshal(badMeta.Body.Bytes(), &errResp)
}
