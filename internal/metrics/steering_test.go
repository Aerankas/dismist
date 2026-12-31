package metrics

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func TestSteeringMetricsExported(t *testing.T) {
	store, sessions := fixture(t)
	inst := NewInstruments()
	inst.SteeringAction("site-1", "auto", "AFFINITY", "accepted")
	inst.SteeringAction("site-1", "manual", "AIRTIME_BALANCE", "landed")

	c := testCollector(store, sessions, Options{
		Steering: func() []SteeringSiteMetrics {
			return []SteeringSiteMetrics{
				{
					SiteID:          "site-1",
					Recommendations: map[string]int{"AFFINITY": 2, "SIGNAL_WIN": 1, "AIRTIME_BALANCE": 0},
					Suppressed:      map[string]int{"exempt": 3},
					StickyClients:   1,
				},
			}
		},
	})
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(c, inst)
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	want := map[string]bool{
		"dismist_steering_recommendations": false,
		"dismist_steering_sticky_clients":  false,
		"dismist_steering_suppressed":      false,
		"dismist_steering_actions_total":   false,
	}
	for _, f := range families {
		if _, ok := want[f.GetName()]; ok {
			want[f.GetName()] = len(f.GetMetric()) > 0
		}
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("expected metric %s to be emitted", name)
		}
	}
}
