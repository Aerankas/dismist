package api

import "time"

// QuietHoursView configures an optional local-time window during which
// automated background steering is paused.
type QuietHoursView struct {
	Enabled bool   `json:"enabled"`
	Start   string `json:"start"`
	End     string `json:"end"`
}

// SteeringConfigView is a site's client steering (Wi-Fi DRS) configuration.
type SteeringConfigView struct {
	Mode                   string          `json:"mode"`
	Bands                  []string        `json:"bands"`
	MaxMovesPerRun         int             `json:"max_moves_per_run"`
	APMinUptimeSec         int             `json:"ap_min_uptime_sec"`
	ClientMinDwellSec      int             `json:"client_min_dwell_sec"`
	CongestedUtilPct       float64         `json:"congested_util_pct"`
	CongestedOwnBSSPct     float64         `json:"congested_own_bss_pct"`
	SustainedCongestionMin int             `json:"sustained_congestion_min"`
	MinUtilHeadroomPct     float64         `json:"min_util_headroom_pct"`
	MinRSSIGainDB          int             `json:"min_rssi_gain_db"`
	TargetRSSIFloorDBm     int             `json:"target_rssi_floor_dbm"`
	HistoryDays               int             `json:"history_days"`
	CooldownStepsMin          []int           `json:"cooldown_steps_min"`
	SkipMobileClients         bool            `json:"skip_mobile_clients"`
	SignalWinRSSIThresholdDBm int             `json:"signal_win_rssi_threshold_dbm"`
	SoftFenceEnabled          bool            `json:"soft_fence_enabled"`
	SoftFenceSec              int             `json:"soft_fence_sec"`
	QuietHours                *QuietHoursView `json:"quiet_hours" tstype:"QuietHoursView | null,required"`
	UpdatedAt                 *time.Time      `json:"updated_at,omitempty"`
}

// SteeringConfigInput is the request body for PUT /api/sites/$id/steering.
type SteeringConfigInput struct {
	Mode                      string          `json:"mode"`
	Bands                     []string        `json:"bands"`
	MaxMovesPerRun            int             `json:"max_moves_per_run"`
	APMinUptimeSec            int             `json:"ap_min_uptime_sec"`
	ClientMinDwellSec         int             `json:"client_min_dwell_sec"`
	CongestedUtilPct          float64         `json:"congested_util_pct"`
	CongestedOwnBSSPct        float64         `json:"congested_own_bss_pct"`
	SustainedCongestionMin    int             `json:"sustained_congestion_min"`
	MinUtilHeadroomPct        float64         `json:"min_util_headroom_pct"`
	MinRSSIGainDB             int             `json:"min_rssi_gain_db"`
	TargetRSSIFloorDBm        int             `json:"target_rssi_floor_dbm"`
	HistoryDays               int             `json:"history_days"`
	CooldownStepsMin          []int           `json:"cooldown_steps_min"`
	SkipMobileClients         bool            `json:"skip_mobile_clients"`
	SignalWinRSSIThresholdDBm int             `json:"signal_win_rssi_threshold_dbm"`
	SoftFenceEnabled          bool            `json:"soft_fence_enabled"`
	SoftFenceSec              int             `json:"soft_fence_sec"`
	QuietHours                *QuietHoursView `json:"quiet_hours,omitempty"`
}

// SteeringRecommendationView is one evaluated client steering move.
type SteeringRecommendationView struct {
	MAC               string   `json:"mac"`
	ClientName        string   `json:"client_name"`
	IP                string   `json:"ip"`
	Band              string   `json:"band"`
	Category          string   `json:"category"`
	Priority          int      `json:"priority"`
	SourceAPID        string   `json:"source_ap_id"`
	SourceAPName      string   `json:"source_ap_name"`
	TargetAPID        string   `json:"target_ap_id"`
	TargetAPName      string   `json:"target_ap_name"`
	CurrentRSSI       int      `json:"current_rssi"`
	TargetRSSIEst     *float64 `json:"target_rssi_est" tstype:"number | null,required"`
	TargetRSSISamples int      `json:"target_rssi_samples"`
	RSSIGainDB        *float64 `json:"rssi_gain_db" tstype:"number | null,required"`
	SourceUtilPct     float64  `json:"source_util_pct"`
	SourceOwnBSSPct   float64  `json:"source_own_bss_pct"`
	TargetUtilPct     float64  `json:"target_util_pct"`
	MBPerHr           float64  `json:"mb_per_hr"`
	EstAirtimePct     float64  `json:"est_airtime_pct"`
	Why               string   `json:"why"`
	CanApply          bool     `json:"can_apply"`
	CannotApplyReason string   `json:"cannot_apply_reason,omitempty"`
}

// SteeringSuppressedView describes a client skipped by a steering guardrail.
type SteeringSuppressedView struct {
	MAC        string `json:"mac"`
	ClientName string `json:"client_name"`
	APID       string `json:"ap_id"`
	APName     string `json:"ap_name"`
	Band       string `json:"band"`
	Reason     string `json:"reason"`
	Detail     string `json:"detail"`
}

// SteeringBackoffView describes a client's active cooldown or sticky state.
type SteeringBackoffView struct {
	MAC           string     `json:"mac"`
	ClientName    string     `json:"client_name"`
	FromAP        string     `json:"from_ap"`
	TargetAP      string     `json:"target_ap"`
	LastCategory  string     `json:"last_category,omitempty"`
	LastSteeredAt *time.Time `json:"last_steered_at" tstype:"string | null,required"`
	Attempts      int        `json:"attempts"`
	CooldownUntil *time.Time `json:"cooldown_until" tstype:"string | null,required"`
	Sticky        bool       `json:"sticky"`
	LastResult    string     `json:"last_result,omitempty"`
	CurrentRSSI   *int       `json:"current_rssi" tstype:"number | null,required"`
	TargetRSSIEst *float64   `json:"target_rssi_est" tstype:"number | null,required"`
	RSSIGainDB    *float64   `json:"rssi_gain_db" tstype:"number | null,required"`
}

// SteeringAffinityView describes one client with a configured preferred AP or
// non-default steering policy.
type SteeringAffinityView struct {
	MAC             string `json:"mac"`
	ClientName      string `json:"client_name"`
	Alias           string `json:"alias,omitempty"`
	Notes           string `json:"notes,omitempty"`
	PreferredAPID   string `json:"preferred_ap_id,omitempty"`
	PreferredAPName string `json:"preferred_ap_name,omitempty"`
	SteeringPolicy  string `json:"steering_policy,omitempty"`
	CurrentAPID     string `json:"current_ap_id,omitempty"`
	CurrentAPName   string `json:"current_ap_name,omitempty"`
	Connected       bool   `json:"connected"`
}

// SteeringView is GET /api/sites/$id/steering.
type SteeringView struct {
	SiteID          string                       `json:"site_id"`
	EvaluatedAt     time.Time                    `json:"evaluated_at"`
	InQuietHours    bool                         `json:"in_quiet_hours"`
	IntervalSec     int                          `json:"interval_sec"`
	LastRunAt       *time.Time                   `json:"last_run_at" tstype:"string | null,required"`
	NextRunAt       *time.Time                   `json:"next_run_at" tstype:"string | null,required"`
	Config          SteeringConfigView           `json:"config"`
	Recommendations []SteeringRecommendationView `json:"recommendations"`
	Suppressed      []SteeringSuppressedView     `json:"suppressed"`
	StickyClients   []SteeringBackoffView        `json:"sticky_clients"`
	Affinities      []SteeringAffinityView       `json:"affinities"`
}

// SteeringApplyInput is the request body for POST /api/sites/$id/steering/apply.
type SteeringApplyInput struct {
	MAC  string `json:"mac,omitempty"`
	Mode string `json:"mode,omitempty"`
}

// SteeringApplyItemView describes the result of one steering action.
type SteeringApplyItemView struct {
	MAC      string `json:"mac"`
	Name     string `json:"name"`
	Category string `json:"category"`
	FromAP   string `json:"from_ap"`
	TargetAP string `json:"target_ap"`
	Status   string `json:"status"`
	ActionID string `json:"action_id,omitempty"`
	Error    string `json:"error,omitempty"`
	Why      string `json:"why,omitempty"`
}

// SteeringApplyResult is the response body for POST /api/sites/$id/steering/apply.
type SteeringApplyResult struct {
	SiteID  string                  `json:"site_id"`
	Mode    string                  `json:"mode"`
	DryRun  bool                    `json:"dry_run"`
	Applied []SteeringApplyItemView `json:"applied"`
	Skipped int                     `json:"skipped"`
}
