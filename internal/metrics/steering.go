package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
)

// SteeringSiteMetrics is the lock-free snapshot of one site's last steering
// evaluation exposed to Prometheus scrapes.
type SteeringSiteMetrics struct {
	SiteID          string
	Recommendations map[string]int
	Suppressed      map[string]int
	StickyClients   int
}

type steeringFamilies struct {
	recommendations *prometheus.Desc
	stickyClients   *prometheus.Desc
	suppressed      *prometheus.Desc
}

func newSteeringFamilies(c *collector) steeringFamilies {
	return steeringFamilies{
		recommendations: c.newDesc("dismist_steering_recommendations", "Pending client steering recommendations by site and category.", "site", "category"),
		stickyClients:   c.newDesc("dismist_steering_sticky_clients", "Clients currently flagged sticky after exhausting steering backoff retries.", "site"),
		suppressed:      c.newDesc("dismist_steering_suppressed", "Clients skipped during client steering evaluation by site and reason.", "site", "reason"),
	}
}

func (c *collector) collectSteering(ch chan<- prometheus.Metric) {
	if c.steering == nil {
		return
	}
	for _, snap := range c.steering() {
		for category, count := range snap.Recommendations {
			gauge(ch, c.steeringFam.recommendations, float64(count), snap.SiteID, category)
		}
		gauge(ch, c.steeringFam.stickyClients, float64(snap.StickyClients), snap.SiteID)
		for reason, count := range snap.Suppressed {
			gauge(ch, c.steeringFam.suppressed, float64(count), snap.SiteID, reason)
		}
	}
}
