package main

import (
	"testing"

	"github.com/nicko170/dismist/internal/controller"
	"github.com/nicko170/dismist/internal/model"
)

func TestCollectNeighborsRespectsSiteAndWLANSetting(t *testing.T) {
	const wlanID = "249ad130-d57c-4af8-9bc9-f39b0a6a2aa2"
	state := model.State{
		Schema: 2,
		APs: []model.APRecord{
			{ID: "ap-1", SiteID: "s1"},
			{ID: "ap-2", SiteID: "s2"},
		},
		Networks: []model.Network{
			{ID: wlanID, SiteID: "s1", Roaming: model.Roaming{NeighborReport: false}},
		},
	}
	// Disabled per-WLAN roaming.neighbor_report returns nil.
	if got := collectNeighbors(state, map[string]*controller.Server{}, "ap-1", wlanID); len(got) != 0 {
		t.Fatalf("expected nil when WLAN neighbor_report is disabled, got %+v", got)
	}
	// Unknown AP returns nil.
	if got := collectNeighbors(state, map[string]*controller.Server{}, "missing", wlanID); len(got) != 0 {
		t.Fatalf("expected nil for unknown AP, got %+v", got)
	}
}
