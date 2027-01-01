package steering

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/nicko170/dismist/internal/model"
)

func f64(v float64) *float64 { return &v }

func baseAPs() []APSnapshot {
	return []APSnapshot{
		{
			ID: "ap-funhouse", Name: "mist-ap33-funhouse", SiteID: "site-1",
			Connected: true, InSync: true, UptimeSeconds: 3600, CanDisconnect: true,
			Radios: map[string]RadioSnapshot{
				"2.4": {Band: "2.4", Channel: 11, UtilPct: 60, OwnBSSPct: 30},
			},
		},
		{
			ID: "ap-basement", Name: "mist-ap33-basement", SiteID: "site-1",
			Connected: true, InSync: true, UptimeSeconds: 3600, CanDisconnect: true,
			Radios: map[string]RadioSnapshot{
				"2.4": {Band: "2.4", Channel: 6, UtilPct: 30, OwnBSSPct: 8},
			},
		},
	}
}

func TestEvaluateAffinityAndFailover(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	cfg := model.DefaultSteeringConfig()

	snap := SiteSnapshot{
		SiteID: "site-1",
		APs:    baseAPs(),
		Clients: []ClientSnapshot{
			{MAC: "1c-53-f9-4f-7a-63", Name: "basement-camera", APID: "ap-funhouse", Band: "2.4", RSSI: -64, ConnectedSeconds: 900, UpBytes: 100 << 20, RxRateMbps: f64(11)},
		},
		Meta: map[string]model.ClientMeta{
			"1c-53-f9-4f-7a-63": {PreferredAP: "mist-ap33-basement", SteeringPolicy: model.SteeringPolicyPrefer},
		},
		Sessions: map[string][]SessionRSSI{
			"1c-53-f9-4f-7a-63": {
				{APID: "ap-basement", ConnectedAt: now.Add(-48 * time.Hour), DisconnectedAt: now.Add(-47 * time.Hour), RSSI: -48},
				{APID: "ap-basement", ConnectedAt: now.Add(-24 * time.Hour), DisconnectedAt: now.Add(-23 * time.Hour), RSSI: -50},
			},
		},
		Backoffs: map[string]model.SteeringBackoff{},
	}

	eval := Evaluate(snap, cfg, nil, now)
	if len(eval.Recommendations) != 1 {
		t.Fatalf("want 1 recommendation, got %+v", eval.Recommendations)
	}
	rec := eval.Recommendations[0]
	if rec.Category != CategoryAffinity || rec.TargetAPID != "ap-basement" || rec.RSSIGainDB == nil || *rec.RSSIGainDB != 15 {
		t.Fatalf("unexpected affinity rec: %+v", rec)
	}

	// Failover: preferred AP offline -> suppressed, never disconnect.
	snap.APs[1].Connected = false
	eval = Evaluate(snap, cfg, nil, now)
	if len(eval.Recommendations) != 0 || len(eval.Suppressed) != 1 || eval.Suppressed[0].Reason != "preferred_ap_unavailable" {
		t.Fatalf("expected failover suppression, got recs=%+v sup=%+v", eval.Recommendations, eval.Suppressed)
	}
}

func TestEvaluatePreferIfStronger(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	cfg := model.DefaultSteeringConfig()
	snap := SiteSnapshot{
		SiteID: "site-1",
		APs:    baseAPs(),
		Clients: []ClientSnapshot{
			{MAC: "aa-bb-cc-dd-ee-01", Name: "plug", APID: "ap-funhouse", Band: "2.4", RSSI: -55, ConnectedSeconds: 900},
		},
		Meta: map[string]model.ClientMeta{
			"aa-bb-cc-dd-ee-01": {PreferredAP: "ap-basement", SteeringPolicy: model.SteeringPolicyPreferIfStronger},
		},
		Sessions: map[string][]SessionRSSI{
			"aa-bb-cc-dd-ee-01": {
				{APID: "ap-basement", ConnectedAt: now.Add(-10 * time.Hour), DisconnectedAt: now.Add(-9 * time.Hour), RSSI: -70},
			},
		},
		Backoffs: map[string]model.SteeringBackoff{},
	}
	eval := Evaluate(snap, cfg, nil, now)
	if len(eval.Recommendations) != 0 || len(eval.Suppressed) != 1 || eval.Suppressed[0].Reason != "current_ap_stronger" {
		t.Fatalf("expected current_ap_stronger suppression, got recs=%+v sup=%+v", eval.Recommendations, eval.Suppressed)
	}
}

func TestEvaluateSignalWinAndAirtimeSustained(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	cfg := model.DefaultSteeringConfig()
	cfg.SustainedCongestionMin = 10
	tracker := NewCongestionTracker()

	snap := SiteSnapshot{
		SiteID: "site-1",
		APs:    baseAPs(),
		Clients: []ClientSnapshot{
			// Heavy talker with slightly weaker RSSI on target (-68 vs -66) -> only AIRTIME_BALANCE qualifies.
			{MAC: "02-00-00-00-00-01", Name: "cam-a", APID: "ap-funhouse", Band: "2.4", RSSI: -66, ConnectedSeconds: 3600, UpBytes: 150 << 20, RxRateMbps: f64(24)},
			// Weak client with strong peer history -> SIGNAL_WIN qualifies immediately.
			{MAC: "02-00-00-00-00-02", Name: "dimmer", APID: "ap-funhouse", Band: "2.4", RSSI: -75, ConnectedSeconds: 3600, UpBytes: 1 << 20, RxRateMbps: f64(13)},
			// Heavy talker with peer RSSI below floor (-78 < -72) -> must NOT trigger AIRTIME_BALANCE.
			{MAC: "02-00-00-00-00-03", Name: "cam-edge", APID: "ap-funhouse", Band: "2.4", RSSI: -68, ConnectedSeconds: 3600, UpBytes: 150 << 20, RxRateMbps: f64(24)},
		},
		Meta: map[string]model.ClientMeta{},
		Sessions: map[string][]SessionRSSI{
			"02-00-00-00-00-01": {{APID: "ap-basement", ConnectedAt: now.Add(-5 * time.Hour), DisconnectedAt: now.Add(-4 * time.Hour), RSSI: -68}},
			"02-00-00-00-00-02": {{APID: "ap-basement", ConnectedAt: now.Add(-5 * time.Hour), DisconnectedAt: now.Add(-4 * time.Hour), RSSI: -60}},
			"02-00-00-00-00-03": {{APID: "ap-basement", ConnectedAt: now.Add(-5 * time.Hour), DisconnectedAt: now.Add(-4 * time.Hour), RSSI: -78}},
		},
		Backoffs: map[string]model.SteeringBackoff{},
	}

	// First tick: congestion started now (0m < 10m) -> only SIGNAL_WIN fires.
	eval1 := Evaluate(snap, cfg, tracker, now)
	if len(eval1.Recommendations) != 1 || eval1.Recommendations[0].Category != CategorySignalWin || eval1.Recommendations[0].MAC != "02-00-00-00-00-02" {
		t.Fatalf("tick 1 unexpected recs: %+v", eval1.Recommendations)
	}

	// After 10 minutes of sustained congestion -> AIRTIME_BALANCE fires for cam-a, NOT cam-edge.
	eval2 := Evaluate(snap, cfg, tracker, now.Add(10*time.Minute))
	if len(eval2.Recommendations) != 2 {
		t.Fatalf("tick 2 expected 2 recs, got %+v", eval2.Recommendations)
	}
	if eval2.Recommendations[0].Category != CategorySignalWin || eval2.Recommendations[1].Category != CategoryAirtimeBalance || eval2.Recommendations[1].MAC != "02-00-00-00-00-01" {
		t.Fatalf("tick 2 unexpected order/recs: %+v", eval2.Recommendations)
	}
}

func TestQuietHoursOvernight(t *testing.T) {
	qh := &model.QuietHours{Enabled: true, Start: "22:00", End: "07:00"}
	// 2026-12-30 23:30 EST == 2026-12-31 04:30 UTC -> quiet.
	if !InQuietHours(qh, "America/Toronto", time.Date(2026, 12, 31, 4, 30, 0, 0, time.UTC)) {
		t.Fatal("expected 23:30 EST to be in quiet hours")
	}
	// 2026-12-31 06:59 EST == 11:59 UTC -> quiet.
	if !InQuietHours(qh, "America/Toronto", time.Date(2026, 12, 31, 11, 59, 0, 0, time.UTC)) {
		t.Fatal("expected 06:59 EST to be in quiet hours")
	}
	// 2026-12-31 12:00 EST == 17:00 UTC -> active.
	if InQuietHours(qh, "America/Toronto", time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC)) {
		t.Fatal("expected 12:00 EST to be outside quiet hours")
	}
}

func TestReconcileBackoffEscalationAndReset(t *testing.T) {
	steps := []int{10, 30}
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	mac := "02-aa-00-00-00-01"

	// Steered at t0, client returned to from_ap -> attempt 1 (10m cooldown).
	backoffs := map[string]model.SteeringBackoff{
		mac: {MAC: mac, SiteID: "site-1", FromAP: "ap-a", TargetAP: "ap-b", LastCategory: CategoryAffinity, LastSteeredAt: t0, LastResult: "pending"},
	}
	liveBack := map[string]ClientSnapshot{
		mac: {MAC: mac, APID: "ap-a", ConnectedSeconds: 30},
	}
	updated, deleted, out := ReconcileBackoffs(backoffs, liveBack, steps, t0.Add(60*time.Second))
	if len(updated) != 1 || len(deleted) != 0 || updated[0].Attempts != 1 || updated[0].Sticky || len(out) != 1 || out[0].Result != "returned" || out[0].Mode != "auto" {
		t.Fatalf("attempt 1 unexpected: updated=%+v deleted=%v out=%+v", updated, deleted, out)
	}

	// Second steer fails -> attempt 2 (30m cooldown).
	b := updated[0]
	b.LastSteeredAt = t0.Add(15 * time.Minute)
	b.LastMode = "manual"
	backoffs[mac] = b
	updated, deleted, out = ReconcileBackoffs(backoffs, liveBack, steps, t0.Add(16*time.Minute))
	if len(updated) != 1 || len(deleted) != 0 || updated[0].Attempts != 2 || updated[0].Sticky || out[0].Mode != "manual" {
		t.Fatalf("attempt 2 unexpected: %+v %+v", updated, out)
	}

	// Third steer fails -> exceeds steps, marked sticky.
	b = updated[0]
	b.LastSteeredAt = t0.Add(50 * time.Minute)
	backoffs[mac] = b
	updated, _, _ = ReconcileBackoffs(backoffs, liveBack, steps, t0.Add(51*time.Minute))
	if len(updated) != 1 || updated[0].Attempts != 3 || !updated[0].Sticky {
		t.Fatalf("attempt 3 expected sticky: %+v", updated)
	}

	// Finally lands on target -> deleted cleanly with last mode preserved in metric outcome.
	backoffs[mac] = updated[0]
	liveLanded := map[string]ClientSnapshot{
		mac: {MAC: mac, APID: "ap-b", ConnectedSeconds: 30},
	}
	updated, deleted, out = ReconcileBackoffs(backoffs, liveLanded, steps, t0.Add(60*time.Minute))
	if len(updated) != 0 || len(deleted) != 1 || deleted[0] != mac || out[0].Result != "landed" || out[0].Mode != "manual" {
		t.Fatalf("landed reset unexpected: updated=%+v deleted=%v out=%+v", updated, deleted, out)
	}
}

type fakeObserver struct{ snap SiteSnapshot }

func (f fakeObserver) SnapshotSite(string, int, time.Time) (SiteSnapshot, bool, error) {
	return f.snap, true, nil
}
func (f fakeObserver) SiteIDs() []string { return []string{f.snap.SiteID} }

type fakeDispatcher struct{ calls []string }

func (f *fakeDispatcher) Disconnect(apID, mac, _ string) (string, error) {
	f.calls = append(f.calls, apID+":"+mac)
	return "act-1", nil
}

func TestServiceAutoTickEmitsEventAndRespectsCapAndAPCmd(t *testing.T) {
	store, err := OpenBoltForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	aps := baseAPs()
	aps[0].CanDisconnect = true
	snap := SiteSnapshot{
		SiteID: "site-1",
		APs:    aps,
		Clients: []ClientSnapshot{
			{MAC: "02-00-00-00-00-01", Name: "cam-1", APID: "ap-funhouse", Band: "2.4", RSSI: -64, ConnectedSeconds: 900},
			{MAC: "02-00-00-00-00-02", Name: "cam-2", APID: "ap-funhouse", Band: "2.4", RSSI: -64, ConnectedSeconds: 900},
		},
		Meta: map[string]model.ClientMeta{
			"02-00-00-00-00-01": {PreferredAP: "ap-basement", SteeringPolicy: model.SteeringPolicyPrefer},
			"02-00-00-00-00-02": {PreferredAP: "ap-basement", SteeringPolicy: model.SteeringPolicyPrefer},
		},
		Sessions: map[string][]SessionRSSI{},
	}

	cfg := model.DefaultSteeringConfig()
	cfg.Mode = model.SteeringModePartial
	cfg.MaxMovesPerRun = 1
	if err := store.Steering().PutConfig("site-1", cfg); err != nil {
		t.Fatal(err)
	}

	disp := &fakeDispatcher{}
	var actions []string
	svc := NewService(store, fakeObserver{snap: snap}, disp)
	svc.Now = func() time.Time { return now }
	svc.OnAction = func(siteID, mode, category, result string) {
		actions = append(actions, mode+":"+category+":"+result)
	}

	svc.Tick()
	if len(disp.calls) != 1 {
		t.Fatalf("expected max_moves_per_run=1, got %v", disp.calls)
	}
	if len(actions) != 1 || actions[0] != "auto:AFFINITY:accepted" {
		t.Fatalf("unexpected actions: %v", actions)
	}
	events, _, err := store.Events2().List(model.EventQuery{SiteID: "site-1", Kind: "steering", Limit: 10})
	if err != nil || len(events) != 1 {
		t.Fatalf("expected 1 steering event in events2, got len=%d err=%v", len(events), err)
	}

	// Verify CanApply=false blocks automatic dispatch, while the just-steered
	// cam-1 remains suppressed as steering_pending during the grace window.
	snap.APs[0].CanDisconnect = false
	snap.APs[0].CannotReason = "ap_cmd feature is off"
	disp.calls = nil
	svc.Observer = fakeObserver{snap: snap}
	eval, err := svc.EvaluateSite("site-1", now)
	if err != nil || len(eval.Recommendations) != 1 || eval.Recommendations[0].MAC != "02-00-00-00-00-02" || eval.Recommendations[0].CanApply {
		t.Fatalf("expected 1 CanApply=false rec for cam-2, got %+v err=%v", eval.Recommendations, err)
	}
	if len(eval.Suppressed) != 1 || eval.Suppressed[0].MAC != "02-00-00-00-00-01" || eval.Suppressed[0].Reason != "steering_pending" {
		t.Fatalf("expected cam-1 suppressed as steering_pending, got %+v", eval.Suppressed)
	}
	svc.Tick()
	if len(disp.calls) != 0 {
		t.Fatalf("expected 0 dispatches when CanDisconnect=false, got %v", disp.calls)
	}

	// Verify Prometheus snapshot populated.
	metrics := svc.SnapshotMetrics()
	if len(metrics) != 1 || metrics[0].Recommendations[CategoryAffinity] != 1 {
		t.Fatalf("unexpected metrics snapshot: %+v", metrics)
	}
}

func TestReviewRegressions(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)

	// H4: NormaliseMAC rejects arbitrary garbage characters.
	if got := NormaliseMAC("feed-dead-beef-zzzz"); got == "fe-ed-de-ad-be-ef" {
		t.Fatalf("NormaliseMAC stripped invalid chars: %q", got)
	}
	if got := NormaliseMAC("1C:53:F9:4F:7A:63"); got != "1c-53-f9-4f-7a-63" {
		t.Fatalf("NormaliseMAC failed valid MAC: %q", got)
	}

	// C6: ComputeClientAirtime prefers instantaneous bps and suppresses idle clients.
	idle := ComputeClientAirtime(ClientSnapshot{
		UpBytes: 4 << 30, ConnectedSeconds: 72 * 3600, InactiveMillis: 120_000, RxRateMbps: f64(24),
	})
	if idle.MBPerHr != 0 || idle.EstAirtimePct != 0 {
		t.Fatalf("expected idle client to have 0 throughput, got %+v", idle)
	}
	liveTalker := ComputeClientAirtime(ClientSnapshot{
		UpBytes: 1 << 20, ConnectedSeconds: 7 * 24 * 3600, TxBps: 0, RxBps: 1_048_576 * 8, RxRateMbps: f64(24),
	})
	if liveTalker.MBPerHr < 3000 {
		t.Fatalf("expected live talker bps rate (~3600 MB/hr), got %+v", liveTalker)
	}

	// C5: ComputeSessionRSSIHistory retains long-lived session ended recently and ignores RSSI == 0.
	hist := ComputeSessionRSSIHistory([]SessionRSSI{
		{APID: "ap-home", ConnectedAt: now.Add(-45 * 24 * time.Hour), DisconnectedAt: now.Add(-5 * time.Minute), RSSI: -52},
		{APID: "ap-home", ConnectedAt: now.Add(-1 * time.Hour), DisconnectedAt: now.Add(-30 * time.Minute), RSSI: 0},
	}, 30, now)
	if h, ok := hist["ap-home"]; !ok || h.MedianRSSI != -52 || h.Samples != 1 {
		t.Fatalf("unexpected RSSI history: %+v", hist)
	}

	// C3: CongestionTracker.ObserveSite resets timer when AP disappears / band disabled.
	tracker := NewCongestionTracker()
	_ = tracker.ObserveSite("site-1", map[string]bool{congestionKey("ap-1", "2.4"): true}, now, 10)
	// AP goes offline -> empty congested set resets timer.
	_ = tracker.ObserveSite("site-1", map[string]bool{}, now.Add(5*time.Minute), 10)
	// AP returns at +30m -> must NOT immediately trigger sustained congestion.
	sust := tracker.ObserveSite("site-1", map[string]bool{congestionKey("ap-1", "2.4"): true}, now.Add(30*time.Minute), 10)
	if sust[congestionKey("ap-1", "2.4")] {
		t.Fatal("expected offline AP to reset sustained congestion timer")
	}

	// C2: Pending grace suppresses immediately after steer, and return check waits 15s.
	mac := "02-aa-00-00-00-99"
	cfg := model.DefaultSteeringConfig()
	snap := SiteSnapshot{
		SiteID: "site-1",
		APs:    baseAPs(),
		Clients: []ClientSnapshot{
			{MAC: mac, Name: "cam", APID: "ap-funhouse", Band: "2.4", RSSI: -64, ConnectedSeconds: 2},
		},
		Meta: map[string]model.ClientMeta{
			mac: {PreferredAP: "ap-basement", SteeringPolicy: model.SteeringPolicyPrefer},
		},
		Backoffs: map[string]model.SteeringBackoff{
			mac: {MAC: mac, SiteID: "site-1", FromAP: "ap-funhouse", TargetAP: "ap-basement", LastCategory: CategoryAffinity, LastMode: "manual", LastSteeredAt: now, LastResult: "pending"},
		},
	}
	eval := Evaluate(snap, cfg, nil, now.Add(5*time.Second))
	if len(eval.Recommendations) != 0 || len(eval.Suppressed) != 1 || eval.Suppressed[0].Reason != "steering_pending" {
		t.Fatalf("expected steering_pending suppression, got recs=%+v sup=%+v", eval.Recommendations, eval.Suppressed)
	}
	upd, _, outs := ReconcileBackoffs(snap.Backoffs, map[string]ClientSnapshot{mac: snap.Clients[0]}, []int{10}, now.Add(5*time.Second))
	if len(upd) != 0 || len(outs) != 0 {
		t.Fatalf("expected no premature returned reconciliation at +5s, got %+v %+v", upd, outs)
	}

	// C2: Roam to 3rd AP settles ReconciledFor so later roam back to FromAP is not penalized.
	upd, _, _ = ReconcileBackoffs(snap.Backoffs, map[string]ClientSnapshot{
		mac: {MAC: mac, APID: "ap-third", ConnectedSeconds: 20},
	}, []int{10}, now.Add(60*time.Second))
	if len(upd) != 1 || !upd[0].ReconciledFor.Equal(now) {
		t.Fatalf("expected 3rd-AP roam to settle ReconciledFor, got %+v", upd)
	}
	upd2, _, outs2 := ReconcileBackoffs(map[string]model.SteeringBackoff{mac: upd[0]}, map[string]ClientSnapshot{
		mac: {MAC: mac, APID: "ap-funhouse", ConnectedSeconds: 10},
	}, []int{10}, now.Add(2*time.Hour))
	if len(upd2) != 0 || len(outs2) != 0 {
		t.Fatalf("expected later roam back after 3rd-AP settle not to penalize, got %+v %+v", upd2, outs2)
	}

	// C2: Sticky client stays suppressed even after CooldownUntil expires,
	// and eval.Sticky enriches live signal & expected RSSI gain.
	snap.Backoffs[mac] = model.SteeringBackoff{
		MAC: mac, SiteID: "site-1", FromAP: "ap-funhouse", TargetAP: "ap-basement",
		Attempts: 5, Sticky: true, CooldownUntil: now.Add(-1 * time.Hour),
	}
	snap.Sessions = map[string][]SessionRSSI{
		mac: {{APID: "ap-basement", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -52}},
	}
	eval = Evaluate(snap, cfg, nil, now)
	if len(eval.Recommendations) != 0 || len(eval.Suppressed) != 1 || eval.Suppressed[0].Reason != "sticky_backoff" {
		t.Fatalf("expected sticky client to stay suppressed after cooldown expiry, got recs=%+v sup=%+v", eval.Recommendations, eval.Suppressed)
	}
	if len(eval.Sticky) != 1 || eval.Sticky[0].LastCurrentRSSI != -64 || eval.Sticky[0].LastRSSIGainDB == nil || *eval.Sticky[0].LastRSSIGainDB != 12 {
		t.Fatalf("expected Sticky gain enrichment (+12 dB from -64 to -52), got %+v", eval.Sticky)
	}

	// H5: Cross-site PreferredAP does not freeze steering at this site.
	snapCross := SiteSnapshot{
		SiteID: "site-1",
		APs:    baseAPs(),
		APSiteByID: map[string]string{
			"ap-funhouse":  "site-1",
			"ap-basement":  "site-1",
			"ap-other-site": "site-2",
		},
		Clients: []ClientSnapshot{
			{MAC: mac, Name: "roaming-laptop", APID: "ap-funhouse", Band: "2.4", RSSI: -75, ConnectedSeconds: 900},
		},
		Meta: map[string]model.ClientMeta{
			mac: {PreferredAP: "ap-other-site", SteeringPolicy: model.SteeringPolicyPrefer},
		},
		Sessions: map[string][]SessionRSSI{
			mac: {{APID: "ap-basement", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -58}},
		},
		Backoffs: map[string]model.SteeringBackoff{},
	}
	evalCross := Evaluate(snapCross, cfg, nil, now)
	if len(evalCross.Recommendations) != 1 || evalCross.Recommendations[0].Category != CategorySignalWin {
		t.Fatalf("expected foreign PreferredAP to fall through to SIGNAL_WIN, got recs=%+v sup=%+v", evalCross.Recommendations, evalCross.Suppressed)
	}

	// C3: PreviewSite does not mutate BoltDB, CongestionTracker, or OnAction.
	store, err := OpenBoltForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	_ = store.Steering().PutBackoff(model.SteeringBackoff{
		MAC: mac, SiteID: "site-1", FromAP: "ap-funhouse", TargetAP: "ap-basement",
		LastCategory: CategoryAffinity, LastMode: "manual", LastSteeredAt: now.Add(-5 * time.Minute),
		Attempts: 2, LastResult: "pending",
	})
	landedSnap := SiteSnapshot{
		SiteID:  "site-1",
		APs:     baseAPs(),
		Clients: []ClientSnapshot{{MAC: mac, APID: "ap-basement", Band: "2.4", RSSI: -50, ConnectedSeconds: 60}},
		Meta:    map[string]model.ClientMeta{},
	}
	var actionCalls int
	svc := NewService(store, fakeObserver{snap: landedSnap}, &fakeDispatcher{})
	svc.OnAction = func(_, _, _, _ string) { actionCalls++ }
	if _, err := svc.PreviewSite("site-1", now); err != nil {
		t.Fatalf("preview site: %v", err)
	}
	if actionCalls != 0 {
		t.Fatalf("PreviewSite emitted %d action metrics", actionCalls)
	}
	if _, found, _ := store.Steering().GetBackoff(mac); !found {
		t.Fatal("PreviewSite deleted BoltDB backoff record")
	}
	if len(svc.tracker.since) != 0 {
		t.Fatalf("PreviewSite mutated CongestionTracker: %+v", svc.tracker.since)
	}
	// EvaluateSite DOES delete landed backoff and emits manual mode metric.
	var gotMode, gotResult string
	svc.OnAction = func(_, mode, _, result string) { gotMode, gotResult = mode, result }
	if _, err := svc.EvaluateSite("site-1", now); err != nil {
		t.Fatalf("evaluate site: %v", err)
	}
	if _, found, _ := store.Steering().GetBackoff(mac); found {
		t.Fatal("expected EvaluateSite to delete landed backoff record")
	}
	if gotMode != "manual" || gotResult != "landed" {
		t.Fatalf("expected manual:landed metric, got %s:%s", gotMode, gotResult)
	}
}

func TestMobileClientAutoSkip(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	cfg := model.DefaultSteeringConfig()
	cfg.Bands = []string{"2.4", "5"}

	if !cfg.SkipMobileClients {
		t.Fatal("expected SkipMobileClients to default to true")
	}

	// Phone with repeated oscillating RSSI swings (>=20 dB spread, >=3 jumps >=12 dB both up and down) -> mobile_client.
	phoneMAC := "a4-11-22-33-44-55"
	// Relocated stationary device (moved once from -52 dBm area to -76 dBm area) -> NOT mobile.
	relocatedMAC := "a4-11-22-33-44-77"
	// Stationary device with a single transient blip -> NOT mobile.
	blipMAC := "a4-11-22-33-44-88"
	// Tablet with 5 GHz private MAC (0x02 bit set) -> suppressed as mobile_client.
	tabletMAC := "ba-df-68-2c-a7-b7"
	// Smart plug / camera with 2.4 GHz private MAC (802.11n) -> NOT mobile.
	iotMAC := "02-aa-00-00-00-77"
	// Mobile phone WITH explicit PreferredAP -> affinity overrides SkipMobileClients.
	pinnedMAC := "a4-11-22-33-44-66"

	aps := baseAPs()
	aps[0].Radios["5"] = RadioSnapshot{Band: "5", Channel: 149, UtilPct: 20}
	aps[1].Radios["5"] = RadioSnapshot{Band: "5", Channel: 36, UtilPct: 20}

	// Oscillates -48 -> -76 (-28), -76 -> -50 (+26), -50 -> -74 (-24), -74 -> -52 (+22) = 4 jumps.
	swingSessions := []SessionRSSI{
		{APID: "ap-funhouse", ConnectedAt: now.Add(-10 * time.Hour), DisconnectedAt: now.Add(-9 * time.Hour), RSSI: -48},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-8 * time.Hour), DisconnectedAt: now.Add(-7 * time.Hour), RSSI: -76},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-6 * time.Hour), DisconnectedAt: now.Add(-5 * time.Hour), RSSI: -50},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-4 * time.Hour), DisconnectedAt: now.Add(-3 * time.Hour), RSSI: -74},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -52},
		{APID: "ap-basement", ConnectedAt: now.Add(-12 * time.Hour), DisconnectedAt: now.Add(-11 * time.Hour), RSSI: -52},
	}

	// Moved once and stayed put: only 1 jump (-51 -> -76).
	relocatedSessions := []SessionRSSI{
		{APID: "ap-funhouse", ConnectedAt: now.Add(-12 * time.Hour), DisconnectedAt: now.Add(-11 * time.Hour), RSSI: -52},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-10 * time.Hour), DisconnectedAt: now.Add(-9 * time.Hour), RSSI: -53},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-8 * time.Hour), DisconnectedAt: now.Add(-7 * time.Hour), RSSI: -51},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-6 * time.Hour), DisconnectedAt: now.Add(-5 * time.Hour), RSSI: -76},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-4 * time.Hour), DisconnectedAt: now.Add(-3 * time.Hour), RSSI: -75},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -77},
		{APID: "ap-basement", ConnectedAt: now.Add(-14 * time.Hour), DisconnectedAt: now.Add(-13 * time.Hour), RSSI: -55},
	}

	// Single transient dip (-66 -> -86 -> -65) = 2 jumps (< 3).
	blipSessions := []SessionRSSI{
		{APID: "ap-funhouse", ConnectedAt: now.Add(-12 * time.Hour), DisconnectedAt: now.Add(-11 * time.Hour), RSSI: -65},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-10 * time.Hour), DisconnectedAt: now.Add(-9 * time.Hour), RSSI: -66},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-8 * time.Hour), DisconnectedAt: now.Add(-7 * time.Hour), RSSI: -86},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-6 * time.Hour), DisconnectedAt: now.Add(-5 * time.Hour), RSSI: -65},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-4 * time.Hour), DisconnectedAt: now.Add(-3 * time.Hour), RSSI: -66},
		{APID: "ap-funhouse", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -65},
		{APID: "ap-basement", ConnectedAt: now.Add(-14 * time.Hour), DisconnectedAt: now.Add(-13 * time.Hour), RSSI: -55},
	}

	snap := SiteSnapshot{
		SiteID: "site-1",
		APs:    aps,
		Clients: []ClientSnapshot{
			{MAC: phoneMAC, Name: "Pixel-8-Pro", APID: "ap-funhouse", Band: "5", Protocol: "ax", RSSI: -74, ConnectedSeconds: 900},
			{MAC: relocatedMAC, Name: "Rae-Nightlight", APID: "ap-funhouse", Band: "2.4", Protocol: "n", RSSI: -76, ConnectedSeconds: 900},
			{MAC: blipMAC, Name: "Hall-Plug", APID: "ap-funhouse", Band: "2.4", Protocol: "n", RSSI: -76, ConnectedSeconds: 900},
			{MAC: tabletMAC, Name: "Galaxy-Tab", APID: "ap-funhouse", Band: "5", Protocol: "ac", RSSI: -75, ConnectedSeconds: 900},
			{MAC: iotMAC, Name: "wyzecam", APID: "ap-funhouse", Band: "2.4", Protocol: "n", RSSI: -75, ConnectedSeconds: 900},
			{MAC: pinnedMAC, Name: "Pinned-Phone", APID: "ap-funhouse", Band: "5", Protocol: "ax", RSSI: -74, ConnectedSeconds: 900},
		},
		Meta: map[string]model.ClientMeta{
			pinnedMAC: {PreferredAP: "ap-basement", SteeringPolicy: model.SteeringPolicyPrefer},
		},
		Sessions: map[string][]SessionRSSI{
			phoneMAC:     swingSessions,
			relocatedMAC: relocatedSessions,
			blipMAC:      blipSessions,
			tabletMAC:    {{APID: "ap-basement", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -55}},
			iotMAC:       {{APID: "ap-basement", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -55}},
			pinnedMAC:    swingSessions,
		},
		Backoffs: map[string]model.SteeringBackoff{},
	}

	eval := Evaluate(snap, cfg, nil, now)
	supByMAC := map[string]string{}
	for _, s := range eval.Suppressed {
		supByMAC[s.MAC] = s.Reason
	}
	if supByMAC[phoneMAC] != "mobile_client" {
		t.Fatalf("expected phone suppressed as mobile_client, got %+v", eval.Suppressed)
	}
	if supByMAC[tabletMAC] != "mobile_client" {
		t.Fatalf("expected 5 GHz private MAC tablet suppressed as mobile_client, got %+v", eval.Suppressed)
	}
	recByMAC := map[string]string{}
	for _, r := range eval.Recommendations {
		recByMAC[r.MAC] = r.Category
	}
	if recByMAC[relocatedMAC] != CategorySignalWin {
		t.Fatalf("expected relocated stationary device to NOT be mobile_client and get SIGNAL_WIN, got recs=%+v sup=%+v", eval.Recommendations, eval.Suppressed)
	}
	if recByMAC[blipMAC] != CategorySignalWin {
		t.Fatalf("expected single-blip stationary device to NOT be mobile_client and get SIGNAL_WIN, got recs=%+v sup=%+v", eval.Recommendations, eval.Suppressed)
	}
	if recByMAC[iotMAC] != CategorySignalWin {
		t.Fatalf("expected 2.4 GHz private MAC IoT client to still be evaluated, got recs=%+v sup=%+v", eval.Recommendations, eval.Suppressed)
	}
	if recByMAC[pinnedMAC] != CategoryAffinity {
		t.Fatalf("expected explicit affinity to override SkipMobileClients, got recs=%+v sup=%+v", eval.Recommendations, eval.Suppressed)
	}

	// Disabling SkipMobileClients allows phone and tablet to be recommended normally.
	cfg.SkipMobileClients = false
	evalOff := Evaluate(snap, cfg, nil, now)
	if len(evalOff.Recommendations) != 6 {
		t.Fatalf("expected all 6 clients recommended when SkipMobileClients=false, got %+v", evalOff.Recommendations)
	}
}

func TestRetryBypassesClientDwellAfterShortCooldown(t *testing.T) {
	now := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	cfg := model.DefaultSteeringConfig()
	if len(cfg.CooldownStepsMin) == 0 || cfg.CooldownStepsMin[0] != 2 {
		t.Fatalf("expected default first cooldown step to be 2m, got %+v", cfg.CooldownStepsMin)
	}
	cfg.ClientMinDwellSec = 300

	retryMAC := "02-aa-00-00-00-01"
	freshMAC := "02-aa-00-00-00-02"

	snap := SiteSnapshot{
		SiteID: "site-1",
		APs:    baseAPs(),
		Clients: []ClientSnapshot{
			{MAC: retryMAC, Name: "sticky-cam", APID: "ap-funhouse", Band: "2.4", RSSI: -76, ConnectedSeconds: 125},
			{MAC: freshMAC, Name: "fresh-cam", APID: "ap-funhouse", Band: "2.4", RSSI: -76, ConnectedSeconds: 125},
		},
		Sessions: map[string][]SessionRSSI{
			retryMAC: {{APID: "ap-basement", ConnectedAt: now.Add(-1 * time.Hour), DisconnectedAt: now.Add(-10 * time.Minute), RSSI: -55}},
			freshMAC: {{APID: "ap-basement", ConnectedAt: now.Add(-1 * time.Hour), DisconnectedAt: now.Add(-10 * time.Minute), RSSI: -55}},
		},
		Backoffs: map[string]model.SteeringBackoff{
			retryMAC: {
				MAC:           retryMAC,
				SiteID:        "site-1",
				FromAP:        "ap-funhouse",
				TargetAP:      "ap-basement",
				Attempts:      1,
				CooldownUntil: now.Add(-5 * time.Second),
				LastResult:    "returned_to_ap-funhouse",
			},
		},
	}

	eval := Evaluate(snap, cfg, nil, now)
	recByMAC := map[string]string{}
	for _, r := range eval.Recommendations {
		recByMAC[r.MAC] = r.Category
	}
	supByMAC := map[string]string{}
	for _, s := range eval.Suppressed {
		supByMAC[s.MAC] = s.Reason
	}
	if recByMAC[retryMAC] != CategorySignalWin {
		t.Fatalf("expected retry client to bypass client_dwell after short cooldown, got recs=%+v sup=%+v", eval.Recommendations, eval.Suppressed)
	}
	if supByMAC[freshMAC] != "client_dwell" {
		t.Fatalf("expected fresh client to still be suppressed by client_dwell, got recs=%+v sup=%+v", eval.Recommendations, eval.Suppressed)
	}
}

type fakeFencerDispatcher struct {
	disconnects []string
	fences      []string
	unfences    []string
}

func (f *fakeFencerDispatcher) Disconnect(apID, mac, _ string) (string, error) {
	f.disconnects = append(f.disconnects, apID+":"+mac)
	return "disc-1", nil
}

func (f *fakeFencerDispatcher) Fence(apID, mac string, _ time.Duration, _ string) error {
	f.fences = append(f.fences, apID+":"+mac)
	return nil
}

func (f *fakeFencerDispatcher) Unfence(apID, mac string) error {
	f.unfences = append(f.unfences, apID+":"+mac)
	return nil
}

func TestSignalWinCeilingDoesNotBlockAffinityOrAirtime(t *testing.T) {
	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	cfg := model.DefaultSteeringConfig()
	cfg.SignalWinRSSIThresholdDBm = -67
	cfg.SustainedCongestionMin = 0

	aps := baseAPs() // ap-funhouse util=60 (congested), ap-basement util=30 (headroom=30)
	snap := SiteSnapshot{
		SiteID: "site-1",
		APs:    aps,
		Clients: []ClientSnapshot{
			// Healthy signal (-62 > -67), low traffic -> MUST NOT trigger SIGNAL_WIN.
			{MAC: "02-00-00-00-00-10", Name: "idle-healthy", APID: "ap-funhouse", Band: "2.4", RSSI: -62, ConnectedSeconds: 3600, UpBytes: 1 << 20, RxRateMbps: f64(24)},
			// Healthy signal (-62 > -67), HEAVY talker on congested AP -> MUST STILL trigger AIRTIME_BALANCE.
			{MAC: "02-00-00-00-00-11", Name: "cam-heavy", APID: "ap-funhouse", Band: "2.4", RSSI: -62, ConnectedSeconds: 3600, UpBytes: 150 << 20, RxRateMbps: f64(24)},
			// Healthy signal (-62 > -67), pinned -> MUST STILL trigger AFFINITY.
			{MAC: "02-00-00-00-00-12", Name: "pinned-healthy", APID: "ap-funhouse", Band: "2.4", RSSI: -62, ConnectedSeconds: 3600},
			// Weak signal (-72 <= -67) -> triggers SIGNAL_WIN.
			{MAC: "02-00-00-00-00-13", Name: "weak-client", APID: "ap-funhouse", Band: "2.4", RSSI: -72, ConnectedSeconds: 3600, UpBytes: 1 << 20, RxRateMbps: f64(24)},
		},
		Meta: map[string]model.ClientMeta{
			"02-00-00-00-00-12": {PreferredAP: "ap-basement", SteeringPolicy: model.SteeringPolicyPrefer},
		},
		Sessions: map[string][]SessionRSSI{
			"02-00-00-00-00-10": {{APID: "ap-basement", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -50}},
			"02-00-00-00-00-11": {{APID: "ap-basement", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -60}},
			"02-00-00-00-00-13": {{APID: "ap-basement", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -60}},
		},
		Backoffs: map[string]model.SteeringBackoff{},
	}

	eval := Evaluate(snap, cfg, nil, now)
	got := map[string]string{}
	for _, r := range eval.Recommendations {
		got[r.MAC] = r.Category
	}
	if _, ok := got["02-00-00-00-00-10"]; ok {
		t.Fatalf("expected healthy idle client (-62 dBm) skipped by SIGNAL_WIN ceiling, got %+v", got)
	}
	if got["02-00-00-00-00-11"] != CategoryAirtimeBalance {
		t.Fatalf("expected heavy talker at -62 dBm to still trigger AIRTIME_BALANCE, got %+v", got)
	}
	if got["02-00-00-00-00-12"] != CategoryAffinity {
		t.Fatalf("expected pinned client at -62 dBm to still trigger AFFINITY, got %+v", got)
	}
	if got["02-00-00-00-00-13"] != CategorySignalWin {
		t.Fatalf("expected weak client (-72 dBm) to trigger SIGNAL_WIN, got %+v", got)
	}
}

func TestSoftFenceEscalationAndUnfence(t *testing.T) {
	store, err := OpenBoltForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	mac := "02-00-00-00-00-aa"
	cfg := model.DefaultSteeringConfig()
	cfg.SoftFenceEnabled = true
	cfg.SoftFenceSec = 45
	if err := store.Steering().PutConfig("site-1", cfg); err != nil {
		t.Fatal(err)
	}

	snap := SiteSnapshot{
		SiteID:  "site-1",
		APs:     baseAPs(),
		Clients: []ClientSnapshot{{MAC: mac, Name: "sticky-esp", APID: "ap-funhouse", Band: "2.4", RSSI: -74, ConnectedSeconds: 900}},
		Meta:    map[string]model.ClientMeta{mac: {PreferredAP: "ap-basement", SteeringPolicy: model.SteeringPolicyPrefer}},
	}

	disp := &fakeFencerDispatcher{}
	svc := NewService(store, fakeObserver{snap: snap}, disp)
	svc.Now = func() time.Time { return now }

	// Attempt 0 uses plain Disconnect (no fence).
	if _, err := svc.Apply("site-1", mac, false, "manual", "tester", false); err != nil {
		t.Fatal(err)
	}
	if len(disp.disconnects) != 1 || len(disp.fences) != 0 {
		t.Fatalf("expected attempt 0 plain disconnect only, got disc=%v fence=%v", disp.disconnects, disp.fences)
	}

	// Simulate returning once (attempts=1, cooldown expired) -> escalates to Fence.
	if err := store.Steering().PutBackoff(model.SteeringBackoff{
		MAC: mac, SiteID: "site-1", FromAP: "ap-funhouse", TargetAP: "ap-basement",
		Attempts: 1, LastSteeredAt: now.Add(-20 * time.Minute), ReconciledFor: now.Add(-20 * time.Minute),
		CooldownUntil: now.Add(-1 * time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Apply("site-1", mac, false, "manual", "tester", false); err != nil {
		t.Fatal(err)
	}
	if len(disp.fences) != 1 || disp.fences[0] != "ap-funhouse:"+mac {
		t.Fatalf("expected attempt 1 soft fence escalation, got disc=%v fence=%v", disp.disconnects, disp.fences)
	}

	// Client lands on target -> Unfence is called automatically.
	snap.Clients[0].APID = "ap-basement"
	snap.Clients[0].ConnectedSeconds = 30
	svc.Observer = fakeObserver{snap: snap}
	if _, err := svc.EvaluateSite("site-1", now.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(disp.unfences) != 1 || disp.unfences[0] != "ap-funhouse:"+mac {
		t.Fatalf("expected Unfence on landing, got %v", disp.unfences)
	}
}

func TestSignalWinTargetUtilCeiling(t *testing.T) {
	now := time.Date(2026, 12, 31, 14, 0, 0, 0, time.UTC)
	cfg := model.DefaultSteeringConfig()
	cfg.CongestedUtilPct = 50
	cfg.MinRSSIGainDB = 6
	cfg.SignalWinRSSIThresholdDBm = -67

	aps := baseAPs()
	// Source AP at 35% util; target AP at 46% util (> src + 5%, yet < 50% CongestedUtilPct).
	aps[0].Radios["2.4"] = RadioSnapshot{Band: "2.4", Channel: 11, UtilPct: 46, OwnBSSPct: 20}
	aps[1].Radios["2.4"] = RadioSnapshot{Band: "2.4", Channel: 6, UtilPct: 35, OwnBSSPct: 8}

	mac := "02-00-00-00-00-21"
	snap := SiteSnapshot{
		SiteID: "site-1",
		APs:    aps,
		Clients: []ClientSnapshot{
			{MAC: mac, Name: "weak-edge", APID: "ap-basement", Band: "2.4", RSSI: -75, ConnectedSeconds: 900},
		},
		Sessions: map[string][]SessionRSSI{
			mac: {{APID: "ap-funhouse", ConnectedAt: now.Add(-2 * time.Hour), DisconnectedAt: now.Add(-1 * time.Hour), RSSI: -63}},
		},
	}

	eval := Evaluate(snap, cfg, nil, now)
	if len(eval.Recommendations) != 1 || eval.Recommendations[0].Category != CategorySignalWin || eval.Recommendations[0].MAC != mac {
		t.Fatalf("expected SIGNAL_WIN when target util 46%% < 50%% ceiling, got %+v", eval.Recommendations)
	}

	// Raise target AP util to 52% (>= 50% CongestedUtilPct) -> must suppress SIGNAL_WIN.
	snap.APs[0].Radios["2.4"] = RadioSnapshot{Band: "2.4", Channel: 11, UtilPct: 52, OwnBSSPct: 20}
	eval2 := Evaluate(snap, cfg, nil, now)
	if len(eval2.Recommendations) != 0 {
		t.Fatalf("expected no SIGNAL_WIN when target util 52%% >= 50%% ceiling, got %+v", eval2.Recommendations)
	}
}

func OpenBoltForTest(t *testing.T) (*model.BoltStore, error) {
	t.Helper()
	return model.OpenBolt(filepath.Join(t.TempDir(), "controller.db"), "")
}
