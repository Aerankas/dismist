package model

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"
)

func TestClientMetaSteeringFields(t *testing.T) {
	store, err := OpenBolt(filepath.Join(t.TempDir(), "controller.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Affinity-only record must NOT be deleted when alias and notes are empty.
	if err := store.ClientMeta().Put("02:aa:00:00:00:11", ClientMeta{
		PreferredAP:    "ac-23-16-43-3e-f0",
		SteeringPolicy: SteeringPolicyPrefer,
	}); err != nil {
		t.Fatalf("put affinity-only meta: %v", err)
	}
	got, found, err := store.ClientMeta().Get("02-AA-00-00-00-11")
	if err != nil || !found {
		t.Fatalf("get affinity meta: found=%v err=%v", found, err)
	}
	if got.PreferredAP != "ac-23-16-43-3e-f0" || got.SteeringPolicy != SteeringPolicyPrefer {
		t.Fatalf("unexpected meta: %+v", got)
	}

	// Clearing all four fields deletes the record.
	if err := store.ClientMeta().Put("02:aa:00:00:00:11", ClientMeta{}); err != nil {
		t.Fatalf("clear meta: %v", err)
	}
	if _, found, _ := store.ClientMeta().Get("02:aa:00:00:00:11"); found {
		t.Fatal("expected empty meta record to be deleted")
	}

	// Invalid policy is rejected.
	if err := store.ClientMeta().Put("02:aa:00:00:00:11", ClientMeta{SteeringPolicy: "bogus"}); err == nil {
		t.Fatal("expected invalid steering policy to fail")
	}
}

func TestSteeringStoreConfigAndBackoffs(t *testing.T) {
	store, err := OpenBolt(filepath.Join(t.TempDir(), "controller.db"), "")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// Default config when nothing is stored.
	cfg, err := store.Steering().GetConfig("site-1")
	if err != nil {
		t.Fatalf("default get: %v", err)
	}
	if cfg.Mode != SteeringModeManual || len(cfg.Bands) != 1 || cfg.Bands[0] != "2.4" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// Save custom config including overnight quiet hours.
	cfg.Mode = SteeringModePartial
	cfg.Bands = []string{"5", "2.4", "2.4"}
	cfg.QuietHours = &QuietHours{Enabled: true, Start: "22:00", End: "07:00"}
	if err := store.Steering().PutConfig("site-1", cfg); err != nil {
		t.Fatalf("put config: %v", err)
	}
	loaded, err := store.Steering().GetConfig("site-1")
	if err != nil {
		t.Fatalf("get config: %v", err)
	}
	if loaded.Mode != SteeringModePartial || len(loaded.Bands) != 2 || loaded.Bands[0] != "2.4" || loaded.Bands[1] != "5" {
		t.Fatalf("unexpected loaded config: %+v", loaded)
	}
	if loaded.QuietHours == nil || !loaded.QuietHours.Enabled || loaded.QuietHours.Start != "22:00" {
		t.Fatalf("unexpected quiet hours: %+v", loaded.QuietHours)
	}

	// Reject invalid quiet hours (both enabled and disabled).
	bad := DefaultSteeringConfig()
	bad.QuietHours = &QuietHours{Enabled: true, Start: "22:00", End: "22:00"}
	if err := store.Steering().PutConfig("site-1", bad); err == nil {
		t.Fatal("expected equal quiet hours start/end to fail")
	}
	bad.QuietHours = &QuietHours{Enabled: false, Start: "not-a-time", End: "07:00"}
	if err := store.Steering().PutConfig("site-1", bad); err == nil {
		t.Fatal("expected malformed disabled quiet hours to fail")
	}
	// Reject NaN/Inf floats and values < 1 where error says 1..100.
	bad = DefaultSteeringConfig()
	bad.CongestedUtilPct = math.NaN()
	if err := store.Steering().PutConfig("site-1", bad); err == nil {
		t.Fatal("expected NaN congested_util_pct to fail")
	}
	bad = DefaultSteeringConfig()
	bad.CongestedUtilPct = 0.5
	if err := store.Steering().PutConfig("site-1", bad); err == nil {
		t.Fatal("expected congested_util_pct < 1 to fail")
	}
	bad = DefaultSteeringConfig()
	bad.MinUtilHeadroomPct = math.Inf(1)
	if err := store.Steering().PutConfig("site-1", bad); err == nil {
		t.Fatal("expected Inf min_util_headroom_pct to fail")
	}

	// Backoff CRUD and per-site reset.
	now := time.Now().UTC().Truncate(time.Second)
	if err := store.Steering().PutBackoff(SteeringBackoff{
		MAC: "02:aa:00:00:00:01", SiteID: "site-1", FromAP: "ap-1", TargetAP: "ap-2",
		Attempts: 2, CooldownUntil: now.Add(30 * time.Minute), LastSteeredAt: now,
	}); err != nil {
		t.Fatalf("put backoff 1: %v", err)
	}
	if err := store.Steering().PutBackoff(SteeringBackoff{
		MAC: "02-aa-00-00-00-02", SiteID: "site-2", FromAP: "ap-3", TargetAP: "ap-4",
		Attempts: 1, LastSteeredAt: now,
	}); err != nil {
		t.Fatalf("put backoff 2: %v", err)
	}

	rec, found, err := store.Steering().GetBackoff("02-AA-00-00-00-01")
	if err != nil || !found || rec.MAC != "02-aa-00-00-00-01" || rec.Attempts != 2 {
		t.Fatalf("get backoff: found=%v err=%v rec=%+v", found, err, rec)
	}

	list1, err := store.Steering().ListBackoffs("site-1")
	if err != nil || len(list1) != 1 {
		t.Fatalf("list site-1: %+v %v", list1, err)
	}
	if err := store.Steering().ResetSiteBackoffs("site-1"); err != nil {
		t.Fatalf("reset site-1: %v", err)
	}
	if list1, _ = store.Steering().ListBackoffs("site-1"); len(list1) != 0 {
		t.Fatalf("expected site-1 backoffs cleared, got %+v", list1)
	}
	if list2, _ := store.Steering().ListBackoffs("site-2"); len(list2) != 1 {
		t.Fatalf("expected site-2 backoff untouched, got %+v", list2)
	}
	// Cross-site DeleteBackoff must NOT delete site-2's record.
	if err := store.Steering().DeleteBackoff("site-1", "02:aa:00:00:00:02"); err != nil {
		t.Fatalf("cross-site delete backoff: %v", err)
	}
	if list2, _ := store.Steering().ListBackoffs("site-2"); len(list2) != 1 {
		t.Fatalf("expected site-2 backoff preserved on cross-site delete, got %+v", list2)
	}
	if err := store.Steering().DeleteBackoff("site-2", "02:aa:00:00:00:02"); err != nil {
		t.Fatalf("delete backoff: %v", err)
	}
	if all, _ := store.Steering().ListBackoffs(""); len(all) != 0 {
		t.Fatalf("expected all backoffs deleted, got %+v", all)
	}

	// PurgeSiteHistory also deletes site steering config and backoffs.
	if err := store.Steering().PutConfig("site-3", DefaultSteeringConfig()); err != nil {
		t.Fatal(err)
	}
	if err := store.Steering().PutBackoff(SteeringBackoff{
		MAC: "02:aa:00:00:00:03", SiteID: "site-3", FromAP: "ap-a", TargetAP: "ap-b", LastSteeredAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PurgeSiteHistory(context.Background(), "site-3", 0); err != nil {
		t.Fatalf("purge site-3: %v", err)
	}
	if cfg3, _ := store.Steering().GetConfig("site-3"); !cfg3.UpdatedAt.IsZero() {
		t.Fatalf("expected site-3 steering config purged, got %+v", cfg3)
	}
	if list3, _ := store.Steering().ListBackoffs("site-3"); len(list3) != 0 {
		t.Fatalf("expected site-3 backoffs purged, got %+v", list3)
	}
	// site-1 config must remain untouched.
	if cfg1, _ := store.Steering().GetConfig("site-1"); cfg1.UpdatedAt.IsZero() {
		t.Fatalf("expected site-1 steering config untouched, got %+v", cfg1)
	}
}
