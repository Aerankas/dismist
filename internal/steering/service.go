package steering

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nicko170/dismist/internal/model"
)

// Observer supplies live site state to the steering Service.
type Observer interface {
	SnapshotSite(siteID string, historyDays int, now time.Time) (SiteSnapshot, bool, error)
	SiteIDs() []string
}

// Dispatcher executes a live client disconnect on an AP.
type Dispatcher interface {
	Disconnect(apID, mac, reason string) (actionID string, err error)
}

// Fencer is optionally implemented by Dispatchers that support temporary
// per-AP BannedUpdate ("soft fence") escalation for sticky clients.
type Fencer interface {
	Fence(apID, mac string, duration time.Duration, reason string) error
	Unfence(apID, mac string) error
}

// ActionRecorder records steering counter increments for Prometheus.
type ActionRecorder func(siteID, mode, category, result string)

// Service orchestrates periodic evaluation, backoff reconciliation, manual and
// automated steering, Events2 emission, and cached Prometheus snapshots.
type Service struct {
	Store    *model.BoltStore
	Observer Observer
	Dispatch Dispatcher
	OnAction ActionRecorder
	Now      func() time.Time

	tracker *CongestionTracker

	opMu      sync.Mutex // serializes mutating Tick / Apply / EvaluateSite / Reset* operations
	mu        sync.RWMutex
	lastEval  map[string]Evaluation
	interval  time.Duration
	lastRunAt time.Time
	nextRunAt time.Time
}

// NewService creates a steering Service.
func NewService(store *model.BoltStore, observer Observer, dispatch Dispatcher) *Service {
	return &Service{
		Store:    store,
		Observer: observer,
		Dispatch: dispatch,
		Now:      time.Now,
		tracker:  NewCongestionTracker(),
		lastEval: map[string]Evaluation{},
	}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) recordAction(siteID, mode, category, result string) {
	if s.OnAction != nil {
		s.OnAction(siteID, mode, category, result)
	}
}

// PreviewSite evaluates one site strictly read-only: no BoltDB writes, no
// CongestionTracker mutations, no Prometheus action increments, and no cache
// overwrite. Safe for GET endpoints reachable by read-scoped tokens.
func (s *Service) PreviewSite(siteID string, now time.Time) (Evaluation, error) {
	if s.Store == nil || s.Observer == nil {
		return Evaluation{}, fmt.Errorf("steering service not configured")
	}
	cfg, err := s.Store.Steering().GetConfig(siteID)
	if err != nil {
		return Evaluation{}, err
	}
	snap, found, err := s.Observer.SnapshotSite(siteID, cfg.HistoryDays, now)
	if err != nil {
		return Evaluation{}, err
	}
	if !found {
		return Evaluation{}, model.ErrNotFound
	}
	backoffs, err := s.Store.Steering().ListBackoffs(siteID)
	if err != nil {
		return Evaluation{}, err
	}
	backoffMap := make(map[string]model.SteeringBackoff, len(backoffs))
	for _, b := range backoffs {
		backoffMap[NormaliseMAC(b.MAC)] = b
	}
	liveByMAC := make(map[string]ClientSnapshot, len(snap.Clients))
	for _, c := range snap.Clients {
		liveByMAC[NormaliseMAC(c.MAC)] = c
	}
	updated, deleted, _ := ReconcileBackoffs(backoffMap, liveByMAC, cfg.CooldownStepsMin, now)
	for _, mac := range deleted {
		delete(backoffMap, NormaliseMAC(mac))
	}
	for _, b := range updated {
		backoffMap[NormaliseMAC(b.MAC)] = b
	}
	snap.Backoffs = backoffMap
	return EvaluateReadOnly(snap, cfg, s.tracker, now), nil
}

// EvaluateSite evaluates one site, reconciles backoff state, and caches the
// result for Prometheus scrapes.
func (s *Service) EvaluateSite(siteID string, now time.Time) (Evaluation, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	return s.evaluateSiteLocked(siteID, now)
}

func (s *Service) evaluateSiteLocked(siteID string, now time.Time) (Evaluation, error) {
	if s.Store == nil || s.Observer == nil {
		return Evaluation{}, fmt.Errorf("steering service not configured")
	}
	cfg, err := s.Store.Steering().GetConfig(siteID)
	if err != nil {
		return Evaluation{}, err
	}
	snap, found, err := s.Observer.SnapshotSite(siteID, cfg.HistoryDays, now)
	if err != nil {
		return Evaluation{}, err
	}
	if !found {
		return Evaluation{}, model.ErrNotFound
	}
	backoffs, err := s.Store.Steering().ListBackoffs(siteID)
	if err != nil {
		return Evaluation{}, err
	}
	backoffMap := make(map[string]model.SteeringBackoff, len(backoffs))
	for _, b := range backoffs {
		backoffMap[NormaliseMAC(b.MAC)] = b
	}

	liveByMAC := make(map[string]ClientSnapshot, len(snap.Clients))
	for _, c := range snap.Clients {
		liveByMAC[NormaliseMAC(c.MAC)] = c
	}
	updated, deleted, outcomes := ReconcileBackoffs(backoffMap, liveByMAC, cfg.CooldownStepsMin, now)
	fencer, hasFencer := s.Dispatch.(Fencer)
	for _, mac := range deleted {
		if hasFencer {
			if prev, ok := backoffMap[NormaliseMAC(mac)]; ok && prev.FromAP != "" {
				_ = fencer.Unfence(prev.FromAP, mac)
			}
		}
		if err := s.Store.Steering().DeleteBackoff(siteID, mac); err != nil {
			log.Printf("steering: delete landed backoff %s: %v", mac, err)
		}
		delete(backoffMap, NormaliseMAC(mac))
	}
	for _, b := range updated {
		if hasFencer && strings.HasPrefix(b.LastResult, "roamed_to_") && b.FromAP != "" {
			_ = fencer.Unfence(b.FromAP, b.MAC)
		}
		if err := s.Store.Steering().PutBackoff(b); err != nil {
			log.Printf("steering: save backoff %s: %v", b.MAC, err)
		}
		backoffMap[NormaliseMAC(b.MAC)] = b
	}
	for _, out := range outcomes {
		mode := out.Mode
		if mode == "" {
			mode = "auto"
		}
		s.recordAction(out.SiteID, mode, out.Category, out.Result)
	}
	snap.Backoffs = backoffMap

	eval := Evaluate(snap, cfg, s.tracker, now)
	s.mu.Lock()
	s.lastEval[siteID] = eval
	s.mu.Unlock()
	return eval, nil
}

// GetConfig returns a site's stored steering configuration.
func (s *Service) GetConfig(siteID string) (model.SteeringConfig, error) {
	return s.Store.Steering().GetConfig(siteID)
}

// PutConfig validates and saves a site's steering configuration.
func (s *Service) PutConfig(siteID string, cfg model.SteeringConfig) (model.SteeringConfig, error) {
	cfg.UpdatedAt = s.now()
	if err := s.Store.Steering().PutConfig(siteID, cfg); err != nil {
		return model.SteeringConfig{}, err
	}
	return s.Store.Steering().GetConfig(siteID)
}

// ResetBackoff clears one client's steering backoff state within siteID.
func (s *Service) ResetBackoff(siteID, mac string) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if fencer, ok := s.Dispatch.(Fencer); ok {
		if rec, found, _ := s.Store.Steering().GetBackoff(mac); found && rec.FromAP != "" && (siteID == "" || rec.SiteID == siteID) {
			_ = fencer.Unfence(rec.FromAP, mac)
		}
	}
	return s.Store.Steering().DeleteBackoff(siteID, mac)
}

// ResetSiteBackoffs clears every steering backoff record for a site.
func (s *Service) ResetSiteBackoffs(siteID string) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if fencer, ok := s.Dispatch.(Fencer); ok {
		if list, err := s.Store.Steering().ListBackoffs(siteID); err == nil {
			for _, rec := range list {
				if rec.FromAP != "" {
					_ = fencer.Unfence(rec.FromAP, rec.MAC)
				}
			}
		}
	}
	return s.Store.Steering().ResetSiteBackoffs(siteID)
}

// Apply executes (or dry-runs) either a single recommended client move (when
// mac != "") or a batch up to cfg.MaxMovesPerRun filtered by effective mode.
func (s *Service) Apply(siteID, mac string, dryRun bool, modeOverride, actorLabel string, automated bool) (ApplyReport, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()
	now := s.now()
	eval, err := s.evaluateSiteLocked(siteID, now)
	if err != nil {
		return ApplyReport{}, err
	}
	return s.applyLocked(eval, mac, dryRun, modeOverride, actorLabel, automated, now)
}

func (s *Service) applyLocked(eval Evaluation, mac string, dryRun bool, modeOverride, actorLabel string, automated bool, now time.Time) (ApplyReport, error) {
	siteID := eval.SiteID
	mode := eval.Config.Mode
	if strings.TrimSpace(modeOverride) != "" {
		mode = strings.ToLower(strings.TrimSpace(modeOverride))
	}
	if mode != model.SteeringModeManual && mode != model.SteeringModePartial && mode != model.SteeringModeAuto {
		return ApplyReport{}, fmt.Errorf("invalid steering mode %q", mode)
	}
	report := ApplyReport{SiteID: siteID, Mode: mode, DryRun: dryRun, Applied: []ApplyOutcome{}}
	auditMode := "manual"
	if automated {
		auditMode = "auto"
	}

	targetMAC := ""
	if strings.TrimSpace(mac) != "" {
		targetMAC = NormaliseMAC(mac)
	}

	var selected []Recommendation
	if targetMAC != "" {
		for _, r := range eval.Recommendations {
			if r.MAC == targetMAC {
				selected = append(selected, r)
				break
			}
		}
		if len(selected) == 0 {
			return report, model.ErrNotFound
		}
	} else {
		allowed := AllowedCategories(mode)
		if len(allowed) == 0 {
			report.Skipped = len(eval.Recommendations)
			return report, nil
		}
		for _, r := range eval.Recommendations {
			if !allowed[r.Category] {
				report.Skipped++
				continue
			}
			if !r.CanApply {
				report.Skipped++
				continue
			}
			if len(selected) >= eval.Config.MaxMovesPerRun {
				report.Skipped++
				continue
			}
			selected = append(selected, r)
		}
	}

	fencer, hasFencer := s.Dispatch.(Fencer)
	for _, r := range selected {
		outcome := ApplyOutcome{
			MAC: r.MAC, Name: r.ClientName, Category: r.Category,
			FromAP: r.SourceAPName, TargetAP: r.TargetAPName, Why: r.Why,
		}
		if !r.CanApply {
			outcome.Status = "error"
			outcome.Error = r.CannotApplyReason
			report.Applied = append(report.Applied, outcome)
			continue
		}
		if dryRun {
			outcome.Status = "dry_run"
			report.Applied = append(report.Applied, outcome)
			continue
		}
		if s.Dispatch == nil {
			outcome.Status = "error"
			outcome.Error = "command dispatcher unavailable"
			report.Applied = append(report.Applied, outcome)
			s.recordAction(siteID, auditMode, r.Category, "error")
			continue
		}
		reason := "dismist steering (" + r.Category + ")"
		if actorLabel != "" {
			reason = actorLabel + ": " + reason
		}
		existing, _, _ := s.Store.Steering().GetBackoff(r.MAC)
		var actionID string
		var err error
		usedFence := false
		if eval.Config.SoftFenceEnabled && existing.Attempts >= 1 && hasFencer {
			dur := time.Duration(eval.Config.SoftFenceSec) * time.Second
			if fenceErr := fencer.Fence(r.SourceAPID, r.MAC, dur, reason); fenceErr == nil {
				usedFence = true
				actionID = "soft-fence"
				outcome.Why = fmt.Sprintf("%s; soft-fenced for %ds", outcome.Why, eval.Config.SoftFenceSec)
			} else {
				log.Printf("steering: soft-fence %s on %s failed (%v); falling back to disconnect", r.MAC, r.SourceAPID, fenceErr)
			}
		}
		if !usedFence {
			actionID, err = s.Dispatch.Disconnect(r.SourceAPID, r.MAC, reason)
		}
		if err != nil {
			outcome.Status = "error"
			outcome.Error = err.Error()
			report.Applied = append(report.Applied, outcome)
			s.recordAction(siteID, auditMode, r.Category, "error")
			continue
		}
		outcome.Status = "accepted"
		outcome.ActionID = actionID
		report.Applied = append(report.Applied, outcome)
		s.recordAction(siteID, auditMode, r.Category, "accepted")

		nextBackoff := model.SteeringBackoff{
			MAC:               r.MAC,
			SiteID:            siteID,
			FromAP:            r.SourceAPID,
			TargetAP:          r.TargetAPID,
			LastCategory:      r.Category,
			LastMode:          auditMode,
			LastSteeredAt:     now,
			Attempts:          existing.Attempts,
			CooldownUntil:     time.Time{},
			Sticky:            existing.Sticky,
			LastResult:        "pending",
			LastCurrentRSSI:   r.CurrentRSSI,
			LastTargetRSSIEst: r.TargetRSSIEst,
			LastRSSIGainDB:    r.RSSIGainDB,
		}
		if err := s.Store.Steering().PutBackoff(nextBackoff); err != nil {
			log.Printf("steering: save backoff %s: %v", r.MAC, err)
		}
		if automated {
			rec := r
			rec.Why = outcome.Why
			s.emitSteeringEvent(siteID, rec, now)
		}
	}
	return report, nil
}

func (s *Service) emitSteeringEvent(siteID string, r Recommendation, at time.Time) {
	if s.Store == nil {
		return
	}
	title := fmt.Sprintf("Steered %s from %s to %s (%s)", r.ClientName, r.SourceAPName, r.TargetAPName, r.Category)
	event := model.EventV2{
		SiteID:    siteID,
		APID:      r.SourceAPID,
		Kind:      "steering",
		Severity:  model.SeverityInfo,
		Title:     title,
		Detail:    r.Why,
		ClientMAC: r.MAC,
		FirstSeen: at,
		LastSeen:  at,
		Count:     1,
	}
	if _, err := s.Store.Events2().AppendController(event); err != nil {
		log.Printf("steering: record event for %s: %v", r.MAC, err)
	}
}

// ScheduleStatus returns the configured tick interval in seconds along with
// the last and next scheduled run timestamps.
func (s *Service) ScheduleStatus() (intervalSec int, lastRunAt, nextRunAt time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.interval > 0 {
		intervalSec = int(s.interval / time.Second)
	} else {
		intervalSec = 60
	}
	return intervalSec, s.lastRunAt, s.nextRunAt
}

// Run executes periodic evaluations across all sites until ctx is cancelled.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	s.mu.Lock()
	s.interval = interval
	s.mu.Unlock()
	s.Tick()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Tick()
		}
	}
}

// Tick evaluates every site once and executes eligible automated steers for
// sites in partial/auto mode outside quiet hours.
func (s *Service) Tick() {
	if s.Observer == nil || s.Store == nil {
		return
	}
	now := s.now()
	s.mu.Lock()
	s.lastRunAt = now
	if s.interval > 0 {
		s.nextRunAt = now.Add(s.interval)
	} else {
		s.nextRunAt = now.Add(time.Minute)
	}
	s.mu.Unlock()
	siteIDs := s.Observer.SiteIDs()
	validSites := make(map[string]bool, len(siteIDs))
	for _, id := range siteIDs {
		validSites[id] = true
	}
	s.mu.Lock()
	for id := range s.lastEval {
		if !validSites[id] {
			delete(s.lastEval, id)
		}
	}
	s.mu.Unlock()
	s.tracker.PruneSites(validSites)

	for _, siteID := range siteIDs {
		s.opMu.Lock()
		eval, err := s.evaluateSiteLocked(siteID, now)
		if err != nil {
			s.opMu.Unlock()
			log.Printf("steering: evaluate site %s: %v", siteID, err)
			continue
		}
		if eval.Config.Mode != model.SteeringModeManual && !eval.InQuietHours && len(eval.Recommendations) > 0 {
			if _, err := s.applyLocked(eval, "", false, eval.Config.Mode, "dismist auto-steering", true, now); err != nil {
				log.Printf("steering: auto apply site %s: %v", siteID, err)
			}
		}
		s.opMu.Unlock()
	}
}

// SnapshotMetrics returns cached evaluation counts per site for Prometheus.
func (s *Service) SnapshotMetrics() []SiteMetricsSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SiteMetricsSnapshot, 0, len(s.lastEval))
	for siteID, eval := range s.lastEval {
		recs := map[string]int{
			CategoryAffinity:       0,
			CategorySignalWin:      0,
			CategoryAirtimeBalance: 0,
		}
		for _, r := range eval.Recommendations {
			recs[r.Category]++
		}
		sup := map[string]int{}
		for _, sc := range eval.Suppressed {
			sup[sc.Reason]++
		}
		sticky := 0
		for _, b := range eval.Sticky {
			if b.Sticky {
				sticky++
			}
		}
		out = append(out, SiteMetricsSnapshot{
			SiteID:          siteID,
			Recommendations: recs,
			Suppressed:      sup,
			StickyClients:   sticky,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SiteID < out[j].SiteID })
	return out
}
