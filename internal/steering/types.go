package steering

import (
	"time"

	"github.com/nicko170/dismist/internal/model"
)

// Recommendation categories ordered from highest to lowest priority.
const (
	CategoryAffinity       = "AFFINITY"
	CategorySignalWin      = "SIGNAL_WIN"
	CategoryAirtimeBalance = "AIRTIME_BALANCE"
)

// Priority weights for recommendation ordering.
const (
	PriorityAffinity       = 3
	PrioritySignalWin      = 2
	PriorityAirtimeBalance = 1
)

// RadioSnapshot holds live radio telemetry for one AP band.
type RadioSnapshot struct {
	Band          string
	Channel       int
	NoiseDBm      int
	Clients       int
	UtilPct       float64
	OwnBSSPct     float64
	NonWiFiPct    float64
	OtherBSSPct   float64
	RxInBSSPct    float64
	TxPct         float64
}

// APSnapshot captures the live health and radio view of one AP.
type APSnapshot struct {
	ID            string
	Name          string
	SiteID        string
	Connected     bool
	InSync        bool
	UptimeSeconds uint64
	CanDisconnect bool
	CannotReason  string
	Radios        map[string]RadioSnapshot
}

// Healthy reports whether an AP is online, in sync, and past the boot grace.
func (a APSnapshot) Healthy(minUptimeSec int) bool {
	return a.Connected && a.InSync && int(a.UptimeSeconds) >= minUptimeSec
}

// ClientSnapshot captures live telemetry for one associated client.
type ClientSnapshot struct {
	MAC              string
	Name             string
	IP               string
	APID             string
	APName           string
	Band             string
	Protocol         string
	RSSI             int
	SNR              *int
	TxRateMbps       *float64
	RxRateMbps       *float64
	TxBps            uint64
	RxBps            uint64
	InactiveMillis   uint64
	DownBytes        uint64
	UpBytes          uint64
	ConnectedSeconds uint64
}

// SessionRSSI is one historical session sample used for median RSSI estimation.
type SessionRSSI struct {
	APID           string
	ConnectedAt    time.Time
	DisconnectedAt time.Time
	LastSeen       time.Time
	RSSI           int
}

// SiteSnapshot is the complete pure input for evaluating one site.
type SiteSnapshot struct {
	SiteID     string
	SiteName   string
	Timezone   string
	APs        []APSnapshot
	APSiteByID map[string]string // optional lowercase AP ID/name -> site ID for cross-site affinity checks
	Clients    []ClientSnapshot
	Meta       map[string]model.ClientMeta
	Sessions   map[string][]SessionRSSI // keyed by lowercase hyphenated MAC
	Backoffs   map[string]model.SteeringBackoff
}

// RSSIHistory summarizes a client's historical RSSI on one AP.
type RSSIHistory struct {
	MedianRSSI  float64
	MinRSSI     float64
	MaxRSSI     float64
	Samples     int
	Filtered60s bool
}

// Recommendation is one evaluated steering move.
type Recommendation struct {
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
	TargetRSSIEst     *float64 `json:"target_rssi_est,omitempty"`
	TargetRSSISamples int      `json:"target_rssi_samples"`
	RSSIGainDB        *float64 `json:"rssi_gain_db,omitempty"`
	SourceUtilPct     float64  `json:"source_util_pct"`
	SourceOwnBSSPct   float64  `json:"source_own_bss_pct"`
	TargetUtilPct     float64  `json:"target_util_pct"`
	MBPerHr           float64  `json:"mb_per_hr"`
	EstAirtimePct     float64  `json:"est_airtime_pct"`
	Why               string   `json:"why"`
	CanApply          bool     `json:"can_apply"`
	CannotApplyReason string   `json:"cannot_apply_reason,omitempty"`
}

// SuppressedClient describes a client evaluated and skipped by a guardrail.
type SuppressedClient struct {
	MAC        string `json:"mac"`
	ClientName string `json:"client_name"`
	APID       string `json:"ap_id"`
	APName     string `json:"ap_name"`
	Band       string `json:"band"`
	Reason     string `json:"reason"`
	Detail     string `json:"detail"`
}

// Evaluation is the result of evaluating one site at a point in time.
type Evaluation struct {
	SiteID          string
	EvaluatedAt     time.Time
	Config          model.SteeringConfig
	InQuietHours    bool
	Recommendations []Recommendation
	Suppressed      []SuppressedClient
	Sticky          []model.SteeringBackoff
	ClientNames     map[string]string // normalised MAC -> resolved display name (all live clients)
	ClientAPIDs     map[string]string // normalised MAC -> current AP ID (all live clients)
}

// ApplyOutcome reports the outcome of one applied (or dry-run) recommendation.
type ApplyOutcome struct {
	MAC      string `json:"mac"`
	Name     string `json:"name"`
	Category string `json:"category"`
	FromAP   string `json:"from_ap"`
	TargetAP string `json:"target_ap"`
	Status   string `json:"status"` // "dry_run" | "accepted" | "skipped" | "error"
	ActionID string `json:"action_id,omitempty"`
	Error    string `json:"error,omitempty"`
	Why      string `json:"why,omitempty"`
}

// ApplyReport summarizes one Apply invocation.
type ApplyReport struct {
	SiteID  string         `json:"site_id"`
	Mode    string         `json:"mode"`
	DryRun  bool           `json:"dry_run"`
	Applied []ApplyOutcome `json:"applied"`
	Skipped int            `json:"skipped"`
}

// ReconcileOutcome records a single backoff reconciliation state transition
// so the caller can emit Prometheus counters.
type ReconcileOutcome struct {
	MAC      string
	SiteID   string
	Mode     string // "manual" | "auto"
	Category string
	Result   string // "landed" | "returned"
}

// SiteMetricsSnapshot is a lock-free snapshot of the last evaluation of a
// site for Prometheus scrapes.
type SiteMetricsSnapshot struct {
	SiteID          string
	Recommendations map[string]int // category -> count
	Suppressed      map[string]int // reason -> count
	StickyClients   int
}
