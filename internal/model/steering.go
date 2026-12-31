package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Steering modes for a site's client steering (Wi-Fi DRS) engine.
const (
	SteeringModeManual  = "manual"
	SteeringModePartial = "partial"
	SteeringModeAuto    = "auto"
)

// QuietHours suppresses automated background steers during a local time window
// (HH:MM in the site's IANA timezone). Overnight spans (e.g. 22:00 to 07:00)
// are supported.
type QuietHours struct {
	Enabled bool   `json:"enabled"`
	Start   string `json:"start"`
	End     string `json:"end"`
}

// SteeringConfig stores per-site runtime client steering settings in the
// steering BoltDB bucket without touching AP config revisions.
type SteeringConfig struct {
	Mode                   string      `json:"mode"`
	Bands                  []string    `json:"bands"`
	MaxMovesPerRun         int         `json:"max_moves_per_run"`
	APMinUptimeSec         int         `json:"ap_min_uptime_sec"`
	ClientMinDwellSec      int         `json:"client_min_dwell_sec"`
	CongestedUtilPct       float64     `json:"congested_util_pct"`
	CongestedOwnBSSPct     float64     `json:"congested_own_bss_pct"`
	SustainedCongestionMin int         `json:"sustained_congestion_min"`
	MinUtilHeadroomPct     float64     `json:"min_util_headroom_pct"`
	MinRSSIGainDB          int         `json:"min_rssi_gain_db"`
	TargetRSSIFloorDBm     int         `json:"target_rssi_floor_dbm"`
	HistoryDays               int         `json:"history_days"`
	CooldownStepsMin          []int       `json:"cooldown_steps_min"`
	SkipMobileClients         bool        `json:"skip_mobile_clients"`
	SignalWinRSSIThresholdDBm int         `json:"signal_win_rssi_threshold_dbm"`
	SoftFenceEnabled          bool        `json:"soft_fence_enabled"`
	SoftFenceSec              int         `json:"soft_fence_sec"`
	QuietHours                *QuietHours `json:"quiet_hours,omitempty"`
	UpdatedAt                 time.Time   `json:"updated_at,omitzero"`
}

// SteeringBackoff tracks anti-flap state and sticky classification for one
// client MAC after steering attempts.
type SteeringBackoff struct {
	MAC               string    `json:"mac"`
	SiteID            string    `json:"site_id"`
	FromAP            string    `json:"from_ap"`
	TargetAP          string    `json:"target_ap"`
	LastCategory      string    `json:"last_category,omitempty"`
	LastMode          string    `json:"last_mode,omitempty"`
	LastSteeredAt     time.Time `json:"last_steered_at,omitzero"`
	ReconciledFor     time.Time `json:"reconciled_for,omitzero"`
	Attempts          int       `json:"attempts"`
	CooldownUntil     time.Time `json:"cooldown_until,omitzero"`
	Sticky            bool      `json:"sticky"`
	LastResult        string    `json:"last_result,omitempty"`
	LastCurrentRSSI   int       `json:"last_current_rssi,omitempty"`
	LastTargetRSSIEst *float64  `json:"last_target_rssi_est,omitempty"`
	LastRSSIGainDB    *float64  `json:"last_rssi_gain_db,omitempty"`
}

// DefaultSteeringConfig returns safe defaults matching the local Wi-Fi DRS
// prototype: manual mode, 2.4 GHz only, conservative guardrails.
func DefaultSteeringConfig() SteeringConfig {
	return SteeringConfig{
		Mode:                   SteeringModeManual,
		Bands:                  []string{"2.4"},
		MaxMovesPerRun:         2,
		APMinUptimeSec:         300,
		ClientMinDwellSec:      300,
		CongestedUtilPct:       50,
		CongestedOwnBSSPct:     25,
		SustainedCongestionMin: 10,
		MinUtilHeadroomPct:     15,
		MinRSSIGainDB:          6,
		TargetRSSIFloorDBm:     -72,
		HistoryDays:               30,
		CooldownStepsMin:          []int{10, 30, 120, 360},
		SkipMobileClients:         true,
		SignalWinRSSIThresholdDBm: -67,
		SoftFenceEnabled:          true,
		SoftFenceSec:              45,
	}
}

var hhmmPattern = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// NormaliseSteeringConfig fills zeroed slices/fields with safe defaults and
// deduplicates bands.
func NormaliseSteeringConfig(cfg SteeringConfig) SteeringConfig {
	def := DefaultSteeringConfig()
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode == "" {
		cfg.Mode = def.Mode
	}
	if len(cfg.Bands) == 0 {
		cfg.Bands = append([]string(nil), def.Bands...)
	} else {
		seen := map[string]bool{}
		clean := make([]string, 0, len(cfg.Bands))
		for _, band := range cfg.Bands {
			b := strings.TrimSpace(band)
			if b != "" && !seen[b] {
				seen[b] = true
				clean = append(clean, b)
			}
		}
		sort.Strings(clean)
		cfg.Bands = clean
	}
	if len(cfg.CooldownStepsMin) == 0 {
		cfg.CooldownStepsMin = append([]int(nil), def.CooldownStepsMin...)
	} else {
		cfg.CooldownStepsMin = append([]int(nil), cfg.CooldownStepsMin...)
	}
	if cfg.SignalWinRSSIThresholdDBm == 0 {
		cfg.SignalWinRSSIThresholdDBm = def.SignalWinRSSIThresholdDBm
	}
	if cfg.SoftFenceSec == 0 {
		cfg.SoftFenceSec = def.SoftFenceSec
	}
	if cfg.QuietHours != nil {
		qh := *cfg.QuietHours
		qh.Start = strings.TrimSpace(qh.Start)
		qh.End = strings.TrimSpace(qh.End)
		cfg.QuietHours = &qh
	}
	return cfg
}

// ValidateSteeringConfig validates a site's SteeringConfig.
func ValidateSteeringConfig(cfg SteeringConfig) error {
	switch cfg.Mode {
	case SteeringModeManual, SteeringModePartial, SteeringModeAuto:
	default:
		return fmt.Errorf("steering mode must be manual, partial, or auto (got %q)", cfg.Mode)
	}
	if len(cfg.Bands) == 0 {
		return errors.New("at least one band is required")
	}
	for _, b := range cfg.Bands {
		if b != "2.4" && b != "5" {
			return fmt.Errorf("unsupported steering band %q (want 2.4 or 5)", b)
		}
	}
	if cfg.MaxMovesPerRun < 1 || cfg.MaxMovesPerRun > 20 {
		return errors.New("max_moves_per_run must be between 1 and 20")
	}
	if cfg.APMinUptimeSec < 0 || cfg.APMinUptimeSec > 86400 {
		return errors.New("ap_min_uptime_sec must be between 0 and 86400")
	}
	if cfg.ClientMinDwellSec < 0 || cfg.ClientMinDwellSec > 86400 {
		return errors.New("client_min_dwell_sec must be between 0 and 86400")
	}
	if math.IsNaN(cfg.CongestedUtilPct) || math.IsInf(cfg.CongestedUtilPct, 0) || cfg.CongestedUtilPct < 1 || cfg.CongestedUtilPct > 100 {
		return errors.New("congested_util_pct must be between 1 and 100")
	}
	if math.IsNaN(cfg.CongestedOwnBSSPct) || math.IsInf(cfg.CongestedOwnBSSPct, 0) || cfg.CongestedOwnBSSPct < 1 || cfg.CongestedOwnBSSPct > 100 {
		return errors.New("congested_own_bss_pct must be between 1 and 100")
	}
	if cfg.SustainedCongestionMin < 0 || cfg.SustainedCongestionMin > 120 {
		return errors.New("sustained_congestion_min must be between 0 and 120")
	}
	if math.IsNaN(cfg.MinUtilHeadroomPct) || math.IsInf(cfg.MinUtilHeadroomPct, 0) || cfg.MinUtilHeadroomPct < 0 || cfg.MinUtilHeadroomPct > 100 {
		return errors.New("min_util_headroom_pct must be between 0 and 100")
	}
	if cfg.MinRSSIGainDB < 1 || cfg.MinRSSIGainDB > 40 {
		return errors.New("min_rssi_gain_db must be between 1 and 40")
	}
	if cfg.TargetRSSIFloorDBm < -95 || cfg.TargetRSSIFloorDBm > -30 {
		return errors.New("target_rssi_floor_dbm must be between -95 and -30")
	}
	if cfg.SignalWinRSSIThresholdDBm < -95 || cfg.SignalWinRSSIThresholdDBm > -30 {
		return errors.New("signal_win_rssi_threshold_dbm must be between -95 and -30")
	}
	if cfg.SoftFenceSec < 15 || cfg.SoftFenceSec > 120 {
		return errors.New("soft_fence_sec must be between 15 and 120")
	}
	if cfg.HistoryDays < 1 || cfg.HistoryDays > 365 {
		return errors.New("history_days must be between 1 and 365")
	}
	if len(cfg.CooldownStepsMin) == 0 || len(cfg.CooldownStepsMin) > 10 {
		return errors.New("cooldown_steps_min must contain between 1 and 10 entries")
	}
	for _, step := range cfg.CooldownStepsMin {
		if step < 1 || step > 10080 {
			return errors.New("cooldown_steps_min entries must be between 1 and 10080 minutes")
		}
	}
	if cfg.QuietHours != nil {
		if cfg.QuietHours.Start != "" && !hhmmPattern.MatchString(cfg.QuietHours.Start) {
			return errors.New("quiet_hours start must use HH:MM 24-hour format")
		}
		if cfg.QuietHours.End != "" && !hhmmPattern.MatchString(cfg.QuietHours.End) {
			return errors.New("quiet_hours end must use HH:MM 24-hour format")
		}
		if cfg.QuietHours.Enabled {
			if !hhmmPattern.MatchString(cfg.QuietHours.Start) || !hhmmPattern.MatchString(cfg.QuietHours.End) {
				return errors.New("quiet_hours start and end must use HH:MM 24-hour format")
			}
			if cfg.QuietHours.Start == cfg.QuietHours.End {
				return errors.New("quiet_hours start and end must differ")
			}
		}
	}
	return nil
}

// SteeringStore reads and writes site steering configs and per-client backoff
// records in BucketSteering.
type SteeringStore struct{ db *bolt.DB }

// Steering returns the client steering store.
func (s *BoltStore) Steering() *SteeringStore { return &SteeringStore{db: s.db} }

func steeringSiteKey(siteID string) []byte {
	return []byte("site:" + strings.TrimSpace(siteID))
}

func steeringBackoffKey(mac string) []byte {
	return []byte("backoff:" + strings.ToLower(strings.ReplaceAll(strings.TrimSpace(mac), "-", ":")))
}

var steeringBackoffPrefix = []byte("backoff:")

// GetConfig returns a site's steering config, or DefaultSteeringConfig if none
// is stored yet.
func (st *SteeringStore) GetConfig(siteID string) (SteeringConfig, error) {
	siteID = strings.TrimSpace(siteID)
	if siteID == "" {
		return DefaultSteeringConfig(), errors.New("site ID required")
	}
	cfg := DefaultSteeringConfig()
	err := st.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(BucketSteering))
		if bucket == nil {
			return nil
		}
		raw := bucket.Get(steeringSiteKey(siteID))
		if raw == nil {
			return nil
		}
		if err := json.Unmarshal(raw, &cfg); err != nil {
			return err
		}
		cfg = NormaliseSteeringConfig(cfg)
		return nil
	})
	return cfg, err
}

// PutConfig validates and saves a site's steering config.
func (st *SteeringStore) PutConfig(siteID string, cfg SteeringConfig) error {
	siteID = strings.TrimSpace(siteID)
	if siteID == "" {
		return errors.New("site ID required")
	}
	cfg = NormaliseSteeringConfig(cfg)
	if err := ValidateSteeringConfig(cfg); err != nil {
		return err
	}
	if cfg.UpdatedAt.IsZero() {
		cfg.UpdatedAt = time.Now().UTC()
	}
	return st.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(BucketSteering))
		if bucket == nil {
			return errors.New("steering bucket missing")
		}
		return putJSON(bucket, steeringSiteKey(siteID), cfg)
	})
}

// GetBackoff returns the stored backoff state for a client MAC.
func (st *SteeringStore) GetBackoff(mac string) (SteeringBackoff, bool, error) {
	var rec SteeringBackoff
	found := false
	err := st.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(BucketSteering))
		if bucket == nil {
			return nil
		}
		raw := bucket.Get(steeringBackoffKey(mac))
		if raw == nil {
			return nil
		}
		found = true
		return json.Unmarshal(raw, &rec)
	})
	return rec, found, err
}

// PutBackoff saves a client's backoff state.
func (st *SteeringStore) PutBackoff(rec SteeringBackoff) error {
	rec.MAC = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(rec.MAC), ":", "-"))
	if rec.MAC == "" {
		return errors.New("client MAC required")
	}
	return st.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(BucketSteering))
		if bucket == nil {
			return errors.New("steering bucket missing")
		}
		return putJSON(bucket, steeringBackoffKey(rec.MAC), rec)
	})
}

// DeleteBackoff clears a single client's backoff state. When siteID is
// non-empty, only records owned by that site are deleted.
func (st *SteeringStore) DeleteBackoff(siteID, mac string) error {
	if strings.TrimSpace(mac) == "" {
		return errors.New("client MAC required")
	}
	siteID = strings.TrimSpace(siteID)
	key := steeringBackoffKey(mac)
	return st.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(BucketSteering))
		if bucket == nil {
			return nil
		}
		if siteID != "" {
			raw := bucket.Get(key)
			if raw == nil {
				return nil
			}
			var rec SteeringBackoff
			if err := json.Unmarshal(raw, &rec); err != nil {
				return err
			}
			if rec.SiteID != "" && rec.SiteID != siteID {
				return nil
			}
		}
		return bucket.Delete(key)
	})
}

func purgeSiteSteering(tx *bolt.Tx, siteID string) error {
	siteID = strings.TrimSpace(siteID)
	if siteID == "" {
		return nil
	}
	bucket := tx.Bucket([]byte(BucketSteering))
	if bucket == nil {
		return nil
	}
	if err := bucket.Delete(steeringSiteKey(siteID)); err != nil {
		return err
	}
	var keys [][]byte
	c := bucket.Cursor()
	for k, v := c.Seek(steeringBackoffPrefix); k != nil && bytes.HasPrefix(k, steeringBackoffPrefix); k, v = c.Next() {
		var rec SteeringBackoff
		if err := json.Unmarshal(v, &rec); err != nil {
			continue
		}
		if rec.SiteID == siteID {
			keys = append(keys, append([]byte(nil), k...))
		}
	}
	for _, k := range keys {
		if err := bucket.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

// DeleteSite deletes a site's steering config and all backoff records belonging
// to that site.
func (st *SteeringStore) DeleteSite(siteID string) error {
	siteID = strings.TrimSpace(siteID)
	if siteID == "" {
		return errors.New("site ID required")
	}
	return st.db.Update(func(tx *bolt.Tx) error {
		return purgeSiteSteering(tx, siteID)
	})
}

// ResetSiteBackoffs clears every backoff record belonging to siteID (or all
// backoff records when siteID is empty).
func (st *SteeringStore) ResetSiteBackoffs(siteID string) error {
	return st.db.Update(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(BucketSteering))
		if bucket == nil {
			return nil
		}
		var keys [][]byte
		c := bucket.Cursor()
		for k, v := c.Seek(steeringBackoffPrefix); k != nil && bytes.HasPrefix(k, steeringBackoffPrefix); k, v = c.Next() {
			if siteID == "" {
				keys = append(keys, append([]byte(nil), k...))
				continue
			}
			var rec SteeringBackoff
			if err := json.Unmarshal(v, &rec); err != nil {
				continue
			}
			if rec.SiteID == siteID {
				keys = append(keys, append([]byte(nil), k...))
			}
		}
		for _, k := range keys {
			if err := bucket.Delete(k); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListBackoffs returns stored backoff records for siteID (all sites when
// siteID is empty), sorted by MAC.
func (st *SteeringStore) ListBackoffs(siteID string) ([]SteeringBackoff, error) {
	result := []SteeringBackoff{}
	err := st.db.View(func(tx *bolt.Tx) error {
		bucket := tx.Bucket([]byte(BucketSteering))
		if bucket == nil {
			return nil
		}
		c := bucket.Cursor()
		for k, v := c.Seek(steeringBackoffPrefix); k != nil && bytes.HasPrefix(k, steeringBackoffPrefix); k, v = c.Next() {
			var rec SteeringBackoff
			if err := json.Unmarshal(v, &rec); err != nil {
				continue
			}
			if siteID != "" && rec.SiteID != siteID {
				continue
			}
			result = append(result, rec)
		}
		return nil
	})
	sort.Slice(result, func(i, j int) bool { return result[i].MAC < result[j].MAC })
	return result, err
}
