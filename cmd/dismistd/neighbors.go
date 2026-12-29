package main

import (
	"net"
	"strings"

	"github.com/nicko170/dismist/internal/controller"
	"github.com/nicko170/dismist/internal/model"
	"github.com/nicko170/dismist/internal/telemetry"
)

// neighborLookup returns a callback that collects live VAP candidates from
// APs in the same site broadcasting wlanID, paired with each VAP's access
// radio channel and PHY (matching by RadioIndex and skipping missing radios).
func neighborLookup(store *model.BoltStore, getManager func() *controller.Manager) func(apID, wlanID string) []controller.NeighborReportEntry {
	return func(apID, wlanID string) []controller.NeighborReportEntry {
		manager := getManager()
		if store == nil || manager == nil || wlanID == "" {
			return nil
		}
		state := store.Snapshot()
		return collectNeighbors(state, manager.Servers(), apID, wlanID)
	}
}

func collectNeighbors(state model.State, servers map[string]*controller.Server, apID, wlanID string) []controller.NeighborReportEntry {
	siteID := ""
	siteAPs := make(map[string]bool)
	for _, ap := range state.APs {
		if ap.ID == apID {
			siteID = ap.SiteID
			break
		}
	}
	if siteID == "" {
		return nil
	}
	for _, ap := range state.APs {
		if ap.SiteID == siteID {
			siteAPs[ap.ID] = true
		}
	}
	targetWLAN := strings.ToLower(wlanID)
	fast11r := false
	for _, network := range state.Networks {
		if network.SiteID == siteID && strings.ToLower(network.ID) == targetWLAN {
			if state.Schema >= 2 && !network.Roaming.NeighborReport {
				return nil
			}
			fast11r = network.Roaming.Fast == "11r"
			break
		}
	}
	var entries []controller.NeighborReportEntry
	for id, srv := range servers {
		if !siteAPs[id] || srv == nil {
			continue
		}
		connected, radios, vaps := srv.NeighborVAPs()
		if !connected {
			continue
		}
		radioByIndex := make(map[int]telemetry.RadioStats, len(radios))
		for _, radio := range radios {
			if radio.Role == telemetry.RoleAccess && !radio.Missing {
				radioByIndex[radio.Index] = radio
			}
		}
		for _, vap := range vaps {
			if strings.ToLower(vap.WLANID) != targetWLAN || vap.BSSID == "" {
				continue
			}
			mac, err := net.ParseMAC(vap.BSSID)
			if err != nil || len(mac) != 6 {
				continue
			}
			radio, ok := radioByIndex[vap.RadioIndex]
			if !ok || radio.Channel <= 0 {
				continue
			}
			var bssid [6]byte
			copy(bssid[:], mac)
			entries = append(entries, controller.NeighborReportEntry{
				BSSID:   bssid,
				Band:    radio.Band,
				Channel: radio.Channel,
				PHY:     radio.PHY,
				Fast11r: fast11r,
			})
		}
	}
	return entries
}
