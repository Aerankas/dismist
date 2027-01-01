package steering

import (
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nicko170/dismist/internal/model"
)

// NormaliseMAC formats a MAC address as lowercase hyphenated bytes.
// Only hex digits and standard separators (:, -, ., space) are accepted.
func NormaliseMAC(mac string) string {
	trimmed := strings.TrimSpace(strings.ToLower(mac))
	var b strings.Builder
	for _, r := range trimmed {
		switch {
		case (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f'):
			b.WriteRune(r)
		case r == ':' || r == '-' || r == '.' || r == ' ':
			continue
		default:
			return strings.ReplaceAll(trimmed, ":", "-")
		}
	}
	hex := b.String()
	if len(hex) != 12 {
		return strings.ReplaceAll(trimmed, ":", "-")
	}
	return hex[0:2] + "-" + hex[2:4] + "-" + hex[4:6] + "-" + hex[6:8] + "-" + hex[8:10] + "-" + hex[10:12]
}

const (
	pendingGrace        = 90 * time.Second
	pendingReturnMinAge = 15 * time.Second
	pendingMaxAge       = 15 * time.Minute
	idleTalkerMaxMillis = 60_000
	mobileRSSISpreadDB  = 20.0
	mobileStepJumpDB    = 12.0
	mobileMinJumps      = 3
	mobileMinSamples    = 5
)

// IsPrivateMAC reports whether mac has the IEEE 802 locally administered bit set.
func IsPrivateMAC(mac string) bool {
	compact := strings.NewReplacer(":", "", "-", "", ".", "", " ", "").Replace(mac)
	if len(compact) < 2 {
		return false
	}
	first, err := hex.DecodeString(compact[:2])
	return err == nil && first[0]&0x02 != 0
}

// DetectMobileClient heuristically identifies phones, tablets, laptops, and
// roving devices so steering avoids interrupting clients that naturally move.
// To avoid falsely flagging stationary devices that were relocated once (or
// experienced a single transient blip), same-AP RSSI detection requires
// repeated oscillation: >=20 dB total spread and >=3 consecutive jumps of
// >=12 dB including at least one jump up and one jump down across 5+ sessions.
func DetectMobileClient(c ClientSnapshot, sessions []SessionRSSI, historyDays int, now time.Time) (bool, string) {
	cutoff := now.Add(-time.Duration(historyDays) * 24 * time.Hour)
	filtered := map[string][]SessionRSSI{}
	all := map[string][]SessionRSSI{}

	for _, s := range sessions {
		if s.APID == "" || s.ConnectedAt.IsZero() {
			continue
		}
		if s.RSSI >= 0 || s.RSSI < -110 {
			continue
		}
		end := s.DisconnectedAt
		if end.IsZero() {
			end = s.LastSeen
		}
		if end.IsZero() {
			end = now
		}
		if end.Before(cutoff) {
			continue
		}
		all[s.APID] = append(all[s.APID], s)
		if end.Sub(s.ConnectedAt) >= 60*time.Second {
			filtered[s.APID] = append(filtered[s.APID], s)
		}
	}

	bestSpread := 0.0
	bestJumps := 0
	bestSamples := 0
	for apID, allVals := range all {
		vals := allVals
		if fv := filtered[apID]; len(fv) >= mobileMinSamples {
			vals = fv
		}
		if len(vals) < mobileMinSamples {
			continue
		}
		sort.Slice(vals, func(i, j int) bool {
			return vals[i].ConnectedAt.Before(vals[j].ConnectedAt)
		})
		minRSSI := float64(vals[0].RSSI)
		maxRSSI := minRSSI
		upJumps := 0
		downJumps := 0
		for i := 1; i < len(vals); i++ {
			curr := float64(vals[i].RSSI)
			prev := float64(vals[i-1].RSSI)
			if curr < minRSSI {
				minRSSI = curr
			}
			if curr > maxRSSI {
				maxRSSI = curr
			}
			delta := curr - prev
			if delta >= mobileStepJumpDB {
				upJumps++
			} else if delta <= -mobileStepJumpDB {
				downJumps++
			}
		}
		spread := maxRSSI - minRSSI
		totalJumps := upJumps + downJumps
		if spread >= mobileRSSISpreadDB && upJumps >= 1 && downJumps >= 1 && totalJumps >= mobileMinJumps {
			if spread > bestSpread || (spread == bestSpread && totalJumps > bestJumps) {
				bestSpread = spread
				bestJumps = totalJumps
				bestSamples = len(vals)
			}
		}
	}
	if bestSpread >= mobileRSSISpreadDB {
		return true, fmt.Sprintf("repeated same-AP RSSI swings (%.0f dB, %d jumps across %d sessions)", bestSpread, bestJumps, bestSamples)
	}
	if IsPrivateMAC(c.MAC) && ((c.Band == "5" && c.Protocol == "") || c.Protocol == "ac" || c.Protocol == "ax" || c.Protocol == "be") {
		return true, fmt.Sprintf("%s GHz randomized (private) MAC", c.Band)
	}
	return false, ""
}

// ClientAirtime holds derived bandwidth and airtime estimates for one client.
type ClientAirtime struct {
	MBPerHr         float64
	DominantPHYMbps float64
	EstAirtimePct   float64
}

// ComputeClientAirtime estimates a client's throughput and airtime share.
// Prefers instantaneous TxBps/RxBps when available and treats clients idle for
// more than 60s as zero-throughput so sleeping devices are not steered.
func ComputeClientAirtime(c ClientSnapshot) ClientAirtime {
	upBytes := float64(c.UpBytes)
	downBytes := float64(c.DownBytes)
	useRx := upBytes >= downBytes
	if c.TxBps > 0 || c.RxBps > 0 {
		useRx = c.RxBps >= c.TxBps
	}

	var phy *float64
	if useRx {
		phy = c.RxRateMbps
		if phy == nil {
			phy = c.TxRateMbps
		}
	} else {
		phy = c.TxRateMbps
		if phy == nil {
			phy = c.RxRateMbps
		}
	}
	domPHY := 12.0
	if phy != nil && *phy > 0 {
		domPHY = *phy
	}

	if c.InactiveMillis > idleTalkerMaxMillis {
		return ClientAirtime{
			MBPerHr:         0,
			DominantPHYMbps: round1(domPHY),
			EstAirtimePct:   0,
		}
	}

	var mbPerHr float64
	if c.TxBps > 0 || c.RxBps > 0 {
		mbPerHr = (float64(c.TxBps+c.RxBps) / 8.0 / 1048576.0) * 3600.0
	} else {
		hrs := float64(c.ConnectedSeconds) / 3600.0
		if hrs < 1.0/60.0 {
			hrs = 1.0 / 60.0
		}
		mbPerHr = ((upBytes + downBytes) / 1048576.0) / hrs
	}

	denom := domPHY * 0.5
	if denom < 1.0 {
		denom = 1.0
	}
	estPct := ((mbPerHr * 8.0 / 3600.0) / denom) * 100.0
	return ClientAirtime{
		MBPerHr:         round2(mbPerHr),
		DominantPHYMbps: round1(domPHY),
		EstAirtimePct:   round2(estPct),
	}
}

// ComputeSessionRSSIHistory calculates per-AP median RSSI from session history
// active within historyDays. Sessions lasting at least 60 s are preferred when
// available; otherwise all valid sessions for that AP are used.
func ComputeSessionRSSIHistory(sessions []SessionRSSI, historyDays int, now time.Time) map[string]RSSIHistory {
	cutoff := now.Add(-time.Duration(historyDays) * 24 * time.Hour)
	filtered := map[string][]float64{}
	all := map[string][]float64{}

	for _, s := range sessions {
		if s.APID == "" || s.ConnectedAt.IsZero() {
			continue
		}
		if s.RSSI >= 0 || s.RSSI < -110 {
			continue
		}
		end := s.DisconnectedAt
		if end.IsZero() {
			end = s.LastSeen
		}
		if end.IsZero() {
			end = now
		}
		if end.Before(cutoff) {
			continue
		}
		all[s.APID] = append(all[s.APID], float64(s.RSSI))
		if end.Sub(s.ConnectedAt) >= 60*time.Second {
			filtered[s.APID] = append(filtered[s.APID], float64(s.RSSI))
		}
	}

	out := make(map[string]RSSIHistory, len(all))
	for apID, allVals := range all {
		vals := allVals
		usedFiltered := false
		if fv := filtered[apID]; len(fv) > 0 {
			vals = fv
			usedFiltered = true
		}
		sort.Float64s(vals)
		med := medianSorted(vals)
		out[apID] = RSSIHistory{
			MedianRSSI:  round1(med),
			MinRSSI:     round1(vals[0]),
			MaxRSSI:     round1(vals[len(vals)-1]),
			Samples:     len(vals),
			Filtered60s: usedFiltered,
		}
	}
	return out
}

func medianSorted(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2.0
}

type congestionEntry struct {
	siteID string
	key    string
	start  time.Time
}

// CongestionTracker remembers when each (AP, band) continuously crossed the
// configured congestion threshold so AIRTIME_BALANCE only fires on sustained
// load rather than brief spikes.
type CongestionTracker struct {
	mu    sync.Mutex
	since map[string]congestionEntry
}

// NewCongestionTracker returns an empty tracker.
func NewCongestionTracker() *CongestionTracker {
	return &CongestionTracker{since: map[string]congestionEntry{}}
}

func congestionKey(apID, band string) string { return apID + "\x00" + band }

func siteCongestionKey(siteID, apBandKey string) string { return siteID + "\x00" + apBandKey }

// Observe records whether (apID, band) is currently congested and returns
// whether it has been congested continuously for at least sustainedMin.
func (t *CongestionTracker) Observe(apID, band string, congested bool, now time.Time, sustainedMin int) bool {
	if t == nil {
		return congested && sustainedMin == 0
	}
	abKey := congestionKey(apID, band)
	fullKey := siteCongestionKey("", abKey)
	t.mu.Lock()
	defer t.mu.Unlock()
	if !congested {
		delete(t.since, fullKey)
		return false
	}
	entry, ok := t.since[fullKey]
	if !ok {
		entry = congestionEntry{siteID: "", key: abKey, start: now}
		t.since[fullKey] = entry
	}
	return now.Sub(entry.start) >= time.Duration(sustainedMin)*time.Minute
}

// ObserveSite updates all congestion entries for siteID, clearing any key not
// present in congestedKeys (so offline APs, disabled bands, and deleted APs
// immediately reset their sustained timer), and returns the keys that have
// remained congested for at least sustainedMin.
func (t *CongestionTracker) ObserveSite(siteID string, congestedKeys map[string]bool, now time.Time, sustainedMin int) map[string]bool {
	sustained := make(map[string]bool, len(congestedKeys))
	dur := time.Duration(sustainedMin) * time.Minute
	if t == nil {
		if sustainedMin == 0 {
			for k := range congestedKeys {
				sustained[k] = true
			}
		}
		return sustained
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for fullKey, entry := range t.since {
		if entry.siteID == siteID && !congestedKeys[entry.key] {
			delete(t.since, fullKey)
		}
	}
	for abKey := range congestedKeys {
		fullKey := siteCongestionKey(siteID, abKey)
		entry, ok := t.since[fullKey]
		if !ok {
			entry = congestionEntry{siteID: siteID, key: abKey, start: now}
			t.since[fullKey] = entry
		}
		if now.Sub(entry.start) >= dur {
			sustained[abKey] = true
		}
	}
	return sustained
}

// CheckSite reads whether keys in congestedKeys have already been congested
// for at least sustainedMin without mutating tracker state.
func (t *CongestionTracker) CheckSite(siteID string, congestedKeys map[string]bool, now time.Time, sustainedMin int) map[string]bool {
	sustained := make(map[string]bool, len(congestedKeys))
	dur := time.Duration(sustainedMin) * time.Minute
	if t == nil {
		if sustainedMin == 0 {
			for k := range congestedKeys {
				sustained[k] = true
			}
		}
		return sustained
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for abKey := range congestedKeys {
		if sustainedMin == 0 {
			sustained[abKey] = true
			continue
		}
		if entry, ok := t.since[siteCongestionKey(siteID, abKey)]; ok && now.Sub(entry.start) >= dur {
			sustained[abKey] = true
		}
	}
	return sustained
}

// PruneSites removes tracked entries belonging to sites not present in valid.
func (t *CongestionTracker) PruneSites(valid map[string]bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for fullKey, entry := range t.since {
		if entry.siteID != "" && !valid[entry.siteID] {
			delete(t.since, fullKey)
		}
	}
}

// InQuietHours reports whether now falls inside qh in the site's timezone.
// Overnight windows (e.g. 22:00 to 07:00) are handled cleanly.
func InQuietHours(qh *model.QuietHours, tzName string, now time.Time) bool {
	if qh == nil || !qh.Enabled {
		return false
	}
	startMin, ok1 := parseHHMM(qh.Start)
	endMin, ok2 := parseHHMM(qh.End)
	if !ok1 || !ok2 || startMin == endMin {
		return false
	}
	loc := time.UTC
	if tzName != "" {
		if loaded, err := time.LoadLocation(tzName); err == nil {
			loc = loaded
		}
	}
	local := now.In(loc)
	curMin := local.Hour()*60 + local.Minute()
	if startMin < endMin {
		return curMin >= startMin && curMin < endMin
	}
	// Overnight wrap: e.g. 22:00 (1320) -> 07:00 (420).
	return curMin >= startMin || curMin < endMin
}

func parseHHMM(s string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// ReconcileBackoffs compares stored backoff records against live associations,
// returning updated records, MACs whose backoff records should be deleted
// (landed on target), and outcome events for metrics.
func ReconcileBackoffs(
	backoffs map[string]model.SteeringBackoff,
	liveByMAC map[string]ClientSnapshot,
	cooldownStepsMin []int,
	now time.Time,
) ([]model.SteeringBackoff, []string, []ReconcileOutcome) {
	if len(cooldownStepsMin) == 0 {
		cooldownStepsMin = model.DefaultSteeringConfig().CooldownStepsMin
	}
	var updated []model.SteeringBackoff
	var deleted []string
	var outcomes []ReconcileOutcome

	for mac, rec := range backoffs {
		mac = NormaliseMAC(mac)
		if rec.LastSteeredAt.IsZero() || rec.TargetAP == "" {
			continue
		}
		mode := rec.LastMode
		if mode == "" {
			mode = "auto"
		}
		live, ok := liveByMAC[mac]
		if !ok {
			if rec.LastResult == "pending" && now.Sub(rec.LastSteeredAt) > pendingMaxAge && !rec.ReconciledFor.Equal(rec.LastSteeredAt) {
				rec.ReconciledFor = rec.LastSteeredAt
				rec.LastResult = "expired_pending"
				updated = append(updated, rec)
			}
			continue
		}
		connAt := now.Add(-time.Duration(live.ConnectedSeconds) * time.Second)
		if live.APID == rec.TargetAP {
			if rec.Attempts != 0 || rec.Sticky || !rec.CooldownUntil.IsZero() || rec.LastResult == "pending" {
				deleted = append(deleted, mac)
				outcomes = append(outcomes, ReconcileOutcome{MAC: mac, SiteID: rec.SiteID, Mode: mode, Category: rec.LastCategory, Result: "landed"})
			}
			continue
		}
		if live.APID == rec.FromAP {
			if rec.ReconciledFor.Equal(rec.LastSteeredAt) {
				continue
			}
			if now.Sub(rec.LastSteeredAt) < pendingReturnMinAge {
				continue
			}
			if !connAt.Before(rec.LastSteeredAt.Add(-5 * time.Second)) {
				rec.Attempts++
				rec.ReconciledFor = rec.LastSteeredAt
				var stepMin int
				if rec.Attempts > len(cooldownStepsMin) {
					stepMin = cooldownStepsMin[len(cooldownStepsMin)-1]
					rec.Sticky = true
				} else {
					stepMin = cooldownStepsMin[rec.Attempts-1]
					rec.Sticky = false
				}
				rec.CooldownUntil = now.Add(time.Duration(stepMin) * time.Minute)
				rec.LastResult = "returned_to_" + rec.FromAP
				updated = append(updated, rec)
				outcomes = append(outcomes, ReconcileOutcome{MAC: mac, SiteID: rec.SiteID, Mode: mode, Category: rec.LastCategory, Result: "returned"})
			}
			continue
		}
		// Client roamed to a 3rd AP (neither FromAP nor TargetAP): settle
		// this steer attempt so a later roam back to FromAP is not penalized.
		if !rec.ReconciledFor.Equal(rec.LastSteeredAt) {
			rec.ReconciledFor = rec.LastSteeredAt
			if rec.LastResult == "pending" {
				rec.LastResult = "roamed_to_" + live.APID
			}
			updated = append(updated, rec)
		}
	}
	return updated, deleted, outcomes
}

// AllowedCategories returns which recommendation categories can be auto-applied
// under mode.
func AllowedCategories(mode string) map[string]bool {
	switch mode {
	case model.SteeringModePartial:
		return map[string]bool{CategoryAffinity: true, CategorySignalWin: true}
	case model.SteeringModeAuto:
		return map[string]bool{CategoryAffinity: true, CategorySignalWin: true, CategoryAirtimeBalance: true}
	default:
		return map[string]bool{}
	}
}

func resolveAP(ref string, byID, byName map[string]APSnapshot) (APSnapshot, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return APSnapshot{}, false
	}
	if ap, ok := byID[ref]; ok {
		return ap, true
	}
	if ap, ok := byID[strings.ToLower(ref)]; ok {
		return ap, true
	}
	if ap, ok := byName[strings.ToLower(ref)]; ok {
		return ap, true
	}
	return APSnapshot{}, false
}

// Evaluate runs the pure DRS ruleset against snap and cfg, updating tracker state.
func Evaluate(
	snap SiteSnapshot,
	cfg model.SteeringConfig,
	tracker *CongestionTracker,
	now time.Time,
) Evaluation {
	return evaluate(snap, cfg, tracker, now, true)
}

// EvaluateReadOnly runs the DRS ruleset without mutating tracker state.
func EvaluateReadOnly(
	snap SiteSnapshot,
	cfg model.SteeringConfig,
	tracker *CongestionTracker,
	now time.Time,
) Evaluation {
	return evaluate(snap, cfg, tracker, now, false)
}

func evaluate(
	snap SiteSnapshot,
	cfg model.SteeringConfig,
	tracker *CongestionTracker,
	now time.Time,
	mutateTracker bool,
) Evaluation {
	cfg = model.NormaliseSteeringConfig(cfg)
	allowedBands := map[string]bool{}
	for _, b := range cfg.Bands {
		allowedBands[b] = true
	}

	apByID := make(map[string]APSnapshot, len(snap.APs))
	apByName := make(map[string]APSnapshot, len(snap.APs))
	congestedKeys := map[string]bool{}
	for _, ap := range snap.APs {
		apByID[ap.ID] = ap
		apByID[strings.ToLower(ap.ID)] = ap
		if ap.Name != "" {
			apByName[strings.ToLower(ap.Name)] = ap
		}
		for band, r := range ap.Radios {
			if !allowedBands[band] {
				continue
			}
			if r.UtilPct >= cfg.CongestedUtilPct || r.OwnBSSPct >= cfg.CongestedOwnBSSPct {
				congestedKeys[congestionKey(ap.ID, band)] = true
			}
		}
	}
	var sustainedCongested map[string]bool
	if mutateTracker {
		sustainedCongested = tracker.ObserveSite(snap.SiteID, congestedKeys, now, cfg.SustainedCongestionMin)
	} else {
		sustainedCongested = tracker.CheckSite(snap.SiteID, congestedKeys, now, cfg.SustainedCongestionMin)
	}

	eval := Evaluation{
		SiteID:          snap.SiteID,
		EvaluatedAt:     now,
		Config:          cfg,
		InQuietHours:    InQuietHours(cfg.QuietHours, snap.Timezone, now),
		Recommendations: []Recommendation{},
		Suppressed:      []SuppressedClient{},
		Sticky:          []model.SteeringBackoff{},
		ClientNames:     make(map[string]string, len(snap.Clients)),
		ClientAPIDs:     make(map[string]string, len(snap.Clients)),
	}

	liveClients := make(map[string]ClientSnapshot, len(snap.Clients))
	for _, c := range snap.Clients {
		mac := NormaliseMAC(c.MAC)
		meta := snap.Meta[mac]
		if meta.Alias == "" && meta.PreferredAP == "" && meta.SteeringPolicy == "" {
			meta = snap.Meta[strings.ReplaceAll(mac, "-", ":")]
		}
		name := c.Name
		if meta.Alias != "" {
			name = meta.Alias
		}
		if name == "" {
			name = mac
		}
		eval.ClientNames[mac] = name
		eval.ClientAPIDs[mac] = c.APID
		liveClients[mac] = c
	}

	for _, b := range snap.Backoffs {
		if b.SiteID == snap.SiteID && (b.Sticky || (!b.CooldownUntil.IsZero() && now.Before(b.CooldownUntil))) {
			mac := NormaliseMAC(b.MAC)
			if live, ok := liveClients[mac]; ok && live.RSSI < 0 && live.RSSI >= -110 {
				b.LastCurrentRSSI = live.RSSI
				hist := ComputeSessionRSSIHistory(snap.Sessions[mac], cfg.HistoryDays, now)
				if th, hasHist := hist[b.TargetAP]; hasHist {
					est := th.MedianRSSI
					gain := round1(est - float64(live.RSSI))
					b.LastTargetRSSIEst = &est
					b.LastRSSIGainDB = &gain
				}
			}
			eval.Sticky = append(eval.Sticky, b)
		}
	}
	sort.Slice(eval.Sticky, func(i, j int) bool { return eval.Sticky[i].MAC < eval.Sticky[j].MAC })

	for _, c := range snap.Clients {
		if !allowedBands[c.Band] {
			continue
		}
		mac := NormaliseMAC(c.MAC)
		meta := snap.Meta[mac]
		if meta.Alias == "" && meta.PreferredAP == "" && meta.SteeringPolicy == "" {
			// Also check colon-keyed map callers.
			meta = snap.Meta[strings.ReplaceAll(mac, "-", ":")]
		}
		name := c.Name
		if meta.Alias != "" {
			name = meta.Alias
		}
		if name == "" {
			name = mac
		}
		policy := strings.ToLower(strings.TrimSpace(meta.SteeringPolicy))
		if policy == "" {
			if strings.TrimSpace(meta.PreferredAP) != "" {
				policy = model.SteeringPolicyPrefer
			} else {
				policy = model.SteeringPolicyAuto
			}
		}

		srcAP, hasSrc := apByID[c.APID]
		srcRadio, hasSrcRadio := srcAP.Radios[c.Band]
		srcName := srcAP.Name
		if srcName == "" {
			srcName = c.APID
		}

		suppress := func(reason, detail string) {
			eval.Suppressed = append(eval.Suppressed, SuppressedClient{
				MAC: mac, ClientName: name, APID: c.APID, APName: srcName, Band: c.Band, Reason: reason, Detail: detail,
			})
		}

		if policy == model.SteeringPolicyExempt {
			suppress("exempt", "client steering policy is exempt")
			continue
		}
		if !hasSrc || !hasSrcRadio {
			suppress("unknown_ap_radio", fmt.Sprintf("missing telemetry for %s %s GHz", srcName, c.Band))
			continue
		}
		if c.RSSI >= 0 || c.RSSI < -110 {
			suppress("missing_rssi", fmt.Sprintf("invalid or missing RSSI (%d dBm)", c.RSSI))
			continue
		}

		// Pending grace / sticky / cooldown check.
		backoff, hasBackoff := snap.Backoffs[mac]
		if hasBackoff && backoff.LastResult == "pending" && !backoff.LastSteeredAt.IsZero() && now.Sub(backoff.LastSteeredAt) < pendingGrace {
			suppress("steering_pending", "disconnect sent; awaiting client roam")
			continue
		}
		if hasBackoff && backoff.Sticky {
			suppress("sticky_backoff", fmt.Sprintf("sticky after %d failed attempts; reset backoff to retry", backoff.Attempts))
			continue
		}
		if hasBackoff && !backoff.CooldownUntil.IsZero() && now.Before(backoff.CooldownUntil) {
			rem := int(backoff.CooldownUntil.Sub(now).Minutes()) + 1
			suppress("cooldown", fmt.Sprintf("%dm remaining (attempts=%d)", rem, backoff.Attempts))
			continue
		}

		hist := ComputeSessionRSSIHistory(snap.Sessions[mac], cfg.HistoryDays, now)
		prefRef := strings.TrimSpace(meta.PreferredAP)
		hasExplicitAffinity := prefRef != "" && (policy == model.SteeringPolicyPrefer || policy == model.SteeringPolicyPreferIfStronger)

		if cfg.SkipMobileClients && !hasExplicitAffinity {
			if isMobile, mobileDetail := DetectMobileClient(c, snap.Sessions[mac], cfg.HistoryDays, now); isMobile {
				suppress("mobile_client", mobileDetail)
				continue
			}
		}

		retryingOnSameAP := hasBackoff && backoff.Attempts >= 1 && backoff.FromAP == c.APID
		if !retryingOnSameAP && int(c.ConnectedSeconds) < cfg.ClientMinDwellSec {
			suppress("client_dwell", fmt.Sprintf("connected %ds < %ds", c.ConnectedSeconds, cfg.ClientMinDwellSec))
			continue
		}

		air := ComputeClientAirtime(c)
		prefAP, hasPref := resolveAP(meta.PreferredAP, apByID, apByName)

		var peers []APSnapshot
		for _, ap := range snap.APs {
			if ap.ID == srcAP.ID || !ap.Healthy(cfg.APMinUptimeSec) {
				continue
			}
			if _, ok := ap.Radios[c.Band]; ok {
				peers = append(peers, ap)
			}
		}

		var rec *Recommendation
		makeRec := func(cat string, prio int, target APSnapshot, targetRadio RadioSnapshot, est *float64, samples int, gain *float64, why string) *Recommendation {
			canApply := srcAP.CanDisconnect
			reason := ""
			if !canApply {
				reason = srcAP.CannotReason
				if reason == "" {
					reason = "source AP does not have ap_cmd enabled"
				}
			}
			tName := target.Name
			if tName == "" {
				tName = target.ID
			}
			return &Recommendation{
				MAC: mac, ClientName: name, IP: c.IP, Band: c.Band,
				Category: cat, Priority: prio,
				SourceAPID: srcAP.ID, SourceAPName: srcName,
				TargetAPID: target.ID, TargetAPName: tName,
				CurrentRSSI: c.RSSI, TargetRSSIEst: est, TargetRSSISamples: samples, RSSIGainDB: gain,
				SourceUtilPct: srcRadio.UtilPct, SourceOwnBSSPct: srcRadio.OwnBSSPct,
				TargetUtilPct: targetRadio.UtilPct,
				MBPerHr: air.MBPerHr, EstAirtimePct: air.EstAirtimePct,
				Why: why, CanApply: canApply, CannotApplyReason: reason,
			}
		}

		// Priority 1: AFFINITY
		prefAppliesHere := hasPref
		if !hasPref && prefRef != "" {
			if snap.APSiteByID == nil {
				prefAppliesHere = true
			} else if ownerSite, exists := snap.APSiteByID[strings.ToLower(prefRef)]; exists && ownerSite == snap.SiteID {
				prefAppliesHere = true
			}
		}
		if prefRef != "" && (policy == model.SteeringPolicyPrefer || policy == model.SteeringPolicyPreferIfStronger) && (!hasPref || prefAP.ID != srcAP.ID) {
			if !prefAppliesHere {
				// Preferred AP belongs to another site or no longer exists;
				// fall through to normal SIGNAL_WIN / AIRTIME_BALANCE here.
			} else if !hasPref || !prefAP.Healthy(cfg.APMinUptimeSec) {
				suppress("preferred_ap_unavailable", fmt.Sprintf("%s offline or not ready (failover active on %s)", meta.PreferredAP, srcName))
				continue
			} else {
				prefRadio, hasPrefRadio := prefAP.Radios[c.Band]
				if !hasPrefRadio {
					suppress("preferred_ap_unavailable", fmt.Sprintf("%s does not have %s GHz active", firstNonEmpty(prefAP.Name, prefAP.ID), c.Band))
					continue
				}
				var estPtr, gainPtr *float64
				samples := 0
				ph, hasHist := hist[prefAP.ID]
				if hasHist {
					est := ph.MedianRSSI
					g := round1(est - float64(c.RSSI))
					estPtr, gainPtr, samples = &est, &g, ph.Samples
				}
				skip := false
				if policy == model.SteeringPolicyPreferIfStronger {
					if !hasHist {
						suppress("insufficient_history", fmt.Sprintf("no session RSSI history on %s for prefer_if_stronger", firstNonEmpty(prefAP.Name, prefAP.ID)))
						continue
					}
					if float64(c.RSSI) >= ph.MedianRSSI+float64(cfg.MinRSSIGainDB) {
						suppress("current_ap_stronger", fmt.Sprintf("%s (%d dBm) beats %s med (%.0f dBm) by >= %d dB", srcName, c.RSSI, firstNonEmpty(prefAP.Name, prefAP.ID), ph.MedianRSSI, cfg.MinRSSIGainDB))
						skip = true
					} else if ph.MedianRSSI < float64(c.RSSI)-2.0 {
						suppress("preferred_ap_weaker", fmt.Sprintf("%s med (%.0f dBm) < %s (%d dBm) - 2 dB", firstNonEmpty(prefAP.Name, prefAP.ID), ph.MedianRSSI, srcName, c.RSSI))
						skip = true
					}
				}
				if !skip {
					why := fmt.Sprintf("preferred AP %s (%s) is healthy", firstNonEmpty(prefAP.Name, prefAP.ID), policy)
					if estPtr != nil && gainPtr != nil {
						why += fmt.Sprintf(", hist med %.1f dBm (%+.1f dB)", *estPtr, *gainPtr)
					} else {
						why += ", no hist RSSI"
					}
					rec = makeRec(CategoryAffinity, PriorityAffinity, prefAP, prefRadio, estPtr, samples, gainPtr, why)
				}
			}
		}

		// Priority 2: SIGNAL_WIN (unpinned / auto / foreign-or-deleted preferred AP)
		// Only chase SIGNAL_WIN when the client's current signal is at or worse than
		// SignalWinRSSIThresholdDBm; AFFINITY and AIRTIME_BALANCE are never gated by this.
		if rec == nil && c.RSSI <= cfg.SignalWinRSSIThresholdDBm && (prefRef == "" || policy == model.SteeringPolicyAuto || !prefAppliesHere) {
			var bestAP APSnapshot
			var bestRadio RadioSnapshot
			var bestHist RSSIHistory
			bestGain := 0.0
			found := false
			for _, peer := range peers {
				ph, ok := hist[peer.ID]
				if !ok {
					continue
				}
				pr := peer.Radios[c.Band]
				gain := ph.MedianRSSI - float64(c.RSSI)
				if gain >= float64(cfg.MinRSSIGainDB) && pr.UtilPct < cfg.CongestedUtilPct {
					if !found || gain > bestGain {
						found, bestAP, bestRadio, bestHist, bestGain = true, peer, pr, ph, gain
					}
				}
			}
			if found {
				est := bestHist.MedianRSSI
				g := round1(bestGain)
				why := fmt.Sprintf("%s hist med %.1f dBm (%+.1f dB vs %d dBm), util %.1f%% vs %.1f%%",
					firstNonEmpty(bestAP.Name, bestAP.ID), est, g, c.RSSI, bestRadio.UtilPct, srcRadio.UtilPct)
				rec = makeRec(CategorySignalWin, PrioritySignalWin, bestAP, bestRadio, &est, bestHist.Samples, &g, why)
			}
		}

		// Priority 3: AIRTIME_BALANCE (requires sustained congestion on source AP)
		pinnedHere := hasPref && prefAP.ID == srcAP.ID && (policy == model.SteeringPolicyPrefer || policy == model.SteeringPolicyPreferIfStronger)
		if rec == nil && !pinnedHere {
			isSustained := sustainedCongested[congestionKey(srcAP.ID, c.Band)]
			isTalker := air.MBPerHr >= 5.0 || air.EstAirtimePct >= 0.5
			if isSustained && isTalker {
				var bestAP APSnapshot
				var bestRadio RadioSnapshot
				var bestHist RSSIHistory
				bestHeadroom := -1.0
				bestGain := -999.0
				found := false
				for _, peer := range peers {
					pr := peer.Radios[c.Band]
					headroom := srcRadio.UtilPct - pr.UtilPct
					if headroom < cfg.MinUtilHeadroomPct {
						continue
					}
					ph, ok := hist[peer.ID]
					if !ok || ph.MedianRSSI < float64(cfg.TargetRSSIFloorDBm) {
						continue
					}
					gain := ph.MedianRSSI - float64(c.RSSI)
					if !found || headroom > bestHeadroom || (headroom == bestHeadroom && gain > bestGain) {
						found, bestAP, bestRadio, bestHist, bestHeadroom, bestGain = true, peer, pr, ph, headroom, gain
					}
				}
				if found {
					est := bestHist.MedianRSSI
					g := round1(bestGain)
					why := fmt.Sprintf("%s sustained congested (util %.1f%%, own %.1f%%), %s headroom (%.1f%%), talker %.1f MB/hr (~%.1f%% airtime), hist med %.1f dBm >= %d",
						srcName, srcRadio.UtilPct, srcRadio.OwnBSSPct, firstNonEmpty(bestAP.Name, bestAP.ID),
						bestRadio.UtilPct, air.MBPerHr, air.EstAirtimePct, est, cfg.TargetRSSIFloorDBm)
					rec = makeRec(CategoryAirtimeBalance, PriorityAirtimeBalance, bestAP, bestRadio, &est, bestHist.Samples, &g, why)
				}
			}
		}

		if rec != nil {
			eval.Recommendations = append(eval.Recommendations, *rec)
		}
	}

	sort.SliceStable(eval.Recommendations, func(i, j int) bool {
		a, b := eval.Recommendations[i], eval.Recommendations[j]
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		if a.EstAirtimePct != b.EstAirtimePct {
			return a.EstAirtimePct > b.EstAirtimePct
		}
		ag, bg := -999.0, -999.0
		if a.RSSIGainDB != nil {
			ag = *a.RSSIGainDB
		}
		if b.RSSIGainDB != nil {
			bg = *b.RSSIGainDB
		}
		return ag > bg
	})
	return eval
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }
