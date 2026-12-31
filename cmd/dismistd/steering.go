package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nicko170/dismist/internal/api"
	"github.com/nicko170/dismist/internal/compile"
	"github.com/nicko170/dismist/internal/controller"
	"github.com/nicko170/dismist/internal/httpapi"
	"github.com/nicko170/dismist/internal/metrics"
	"github.com/nicko170/dismist/internal/model"
	"github.com/nicko170/dismist/internal/steering"
)

type steeringObserver struct {
	store   *model.BoltStore
	manager *controller.Manager
}

func (o steeringObserver) SiteIDs() []string {
	state := o.store.Snapshot()
	ids := make([]string, 0, len(state.Sites))
	for _, s := range state.Sites {
		ids = append(ids, s.ID)
	}
	return ids
}

func (o steeringObserver) SnapshotSite(siteID string, historyDays int, now time.Time) (steering.SiteSnapshot, bool, error) {
	state := o.store.Snapshot()
	var site *model.Site
	for i := range state.Sites {
		if state.Sites[i].ID == siteID {
			site = &state.Sites[i]
			break
		}
	}
	if site == nil {
		return steering.SiteSnapshot{}, false, nil
	}
	metaAll, err := o.store.ClientMeta().All()
	if err != nil {
		return steering.SiteSnapshot{}, false, err
	}
	metaNorm := make(map[string]model.ClientMeta, len(metaAll))
	for mac, m := range metaAll {
		metaNorm[steering.NormaliseMAC(mac)] = m
	}

	apSiteByID := make(map[string]string, len(state.APs)*2)
	for _, ap := range state.APs {
		apSiteByID[strings.ToLower(ap.ID)] = ap.SiteID
		if ap.Name != "" {
			apSiteByID[strings.ToLower(ap.Name)] = ap.SiteID
		}
	}

	snap := steering.SiteSnapshot{
		SiteID:     site.ID,
		SiteName:   site.Name,
		Timezone:   site.Timezone,
		APSiteByID: apSiteByID,
		Meta:       metaNorm,
		Sessions:   map[string][]steering.SessionRSSI{},
	}

	servers := o.manager.Servers()
	for _, ap := range state.APs {
		if ap.SiteID != siteID {
			continue
		}
		apSnap := steering.APSnapshot{
			ID:     ap.ID,
			Name:   ap.Name,
			SiteID: ap.SiteID,
			Radios: map[string]steering.RadioSnapshot{},
		}
		srv, ok := servers[ap.ID]
		if !ok || srv == nil {
			apSnap.CannotReason = "AP is not connected"
			snap.APs = append(snap.APs, apSnap)
			continue
		}
		st := srv.Status()
		tel := srv.TelemetrySnapshot()
		desiredRev := compile.ConfigRevision(state, ap)
		appliedRev := st.AppliedRevision
		if appliedRev == 0 {
			appliedRev = ap.AppliedRevision
		}
		configErr := st.CompileError != "" || st.ConfigSource == controller.ConfigSourceDelivered || st.ConfigSource == controller.ConfigSourceNone
		apSnap.Connected = st.Connected
		apSnap.InSync = st.Connected && st.LastError == "" && !configErr && appliedRev == desiredRev
		apSnap.CanDisconnect = st.Connected && srv.FeatureEnabled(controller.FeatureAPCmd)
		if !apSnap.CanDisconnect {
			if !st.Connected {
				apSnap.CannotReason = "AP is not connected"
			} else if controller.APCmdVerified(st.Firmware) {
				apSnap.CannotReason = "enable protocol_features.ap_cmd on this AP to steer"
			} else {
				apSnap.CannotReason = "ap_cmd is not verified or enabled on this AP"
			}
		}

		// Mirror httpapi apObs.fresh so pre-reconnect telemetry is ignored.
		after := st.ConnectedAt
		if ap.ConfigUpdatedAt.After(after) {
			after = ap.ConfigUpdatedAt
		}
		telFresh := st.Connected && (tel.LastFull.After(after) || tel.LastFast.After(after))
		if !telFresh {
			snap.APs = append(snap.APs, apSnap)
			continue
		}
		apSnap.UptimeSeconds = tel.UptimeSeconds

		radioBandByIdx := map[int]string{}
		for _, r := range tel.Radios {
			if r.Role == "scan" || (r.Band != "2.4" && r.Band != "5") {
				continue
			}
			radioBandByIdx[r.Index] = r.Band
			var utilAll, rxInBSS, tx, nonWiFi, otherBSS float64
			// Match internal/httpapi/observe.go: prefer averaged ChanUtil over
			// instantaneous Utilization (Mist AP33 sends zeroed Utilization alongside real ChanUtil).
			if r.ChanUtil != nil {
				utilAll = r.ChanUtil.Mean.All * 100.0
				rxInBSS = r.ChanUtil.Mean.RxInBSS * 100.0
				tx = r.ChanUtil.Mean.Tx * 100.0
				nonWiFi = r.ChanUtil.Mean.NonWifi * 100.0
				otherBSS = r.ChanUtil.Mean.RxOtherBSS * 100.0
			} else if r.Utilization != nil {
				utilAll = r.Utilization.All * 100.0
				rxInBSS = r.Utilization.RxInBSS * 100.0
				tx = r.Utilization.Tx * 100.0
				nonWiFi = r.Utilization.NonWifi * 100.0
				otherBSS = r.Utilization.RxOtherBSS * 100.0
			}
			apSnap.Radios[r.Band] = steering.RadioSnapshot{
				Band:        r.Band,
				Channel:     r.Channel,
				NoiseDBm:    r.NoiseFloorDBm,
				Clients:     r.Clients,
				UtilPct:     utilAll,
				OwnBSSPct:   rxInBSS + tx,
				RxInBSSPct:  rxInBSS,
				TxPct:       tx,
				NonWiFiPct:  nonWiFi,
				OtherBSSPct: otherBSS,
			}
		}
		snap.APs = append(snap.APs, apSnap)

		for _, c := range tel.AssociatedClients {
			band := c.Band
			if band == "" {
				band = radioBandByIdx[c.RadioIndex]
			}
			if band != "2.4" && band != "5" {
				continue
			}
			var txPtr, rxPtr *float64
			if c.TxMbps > 0 {
				v := c.TxMbps
				txPtr = &v
			}
			if c.RxMbps > 0 {
				v := c.RxMbps
				rxPtr = &v
			}
			name := c.Name
			if name == "" {
				name = steering.NormaliseMAC(c.MAC)
			}
			snap.Clients = append(snap.Clients, steering.ClientSnapshot{
				MAC:              steering.NormaliseMAC(c.MAC),
				Name:             name,
				IP:               c.IP,
				APID:             ap.ID,
				APName:           ap.Name,
				Band:             band,
				Protocol:         c.Protocol,
				RSSI:             int(c.RSSI),
				SNR:              c.SNR,
				TxRateMbps:       txPtr,
				RxRateMbps:       rxPtr,
				TxBps:            c.TxBps,
				RxBps:            c.RxBps,
				InactiveMillis:   c.InactiveMillis,
				DownBytes:        c.TxBytes,
				UpBytes:          c.RxBytes,
				ConnectedSeconds: c.ConnectedSeconds,
			})
		}
	}

	// Single site-wide paginated scan over sessions_t instead of N per-client scans.
	wantMAC := make(map[string]bool, len(snap.Clients))
	for _, c := range snap.Clients {
		wantMAC[c.MAC] = true
	}
	if len(wantMAC) > 0 {
		cutoff := now.Add(-time.Duration(historyDays) * 24 * time.Hour)
		var before time.Time
		const maxPages = 10
		for page := 0; page < maxPages; page++ {
			sessions, next, err := o.store.RecentSessions(model.SessionQuery{
				SiteID:      siteID,
				ActiveSince: cutoff,
				Before:      before,
				Limit:       500,
			})
			if err != nil {
				break
			}
			for _, s := range sessions {
				mac := steering.NormaliseMAC(s.MAC)
				if !wantMAC[mac] || len(snap.Sessions[mac]) >= 100 {
					continue
				}
				snap.Sessions[mac] = append(snap.Sessions[mac], steering.SessionRSSI{
					APID:           s.APID,
					ConnectedAt:    s.ConnectedAt,
					DisconnectedAt: s.DisconnectedAt,
					LastSeen:       s.LastSeen,
					RSSI:           int(s.RSSI),
				})
			}
			if next.IsZero() {
				break
			}
			before = next
		}
	}
	return snap, true, nil
}

type steeringDispatcher struct {
	manager *controller.Manager
}

func (d steeringDispatcher) Disconnect(apID, mac, reason string) (string, error) {
	srv, ok := d.manager.Server(apID)
	if !ok || srv == nil {
		return "", httpapi.ErrCommandUnsupported
	}
	colonMAC := strings.ReplaceAll(steering.NormaliseMAC(mac), "-", ":")
	res, err := srv.DisconnectClients([]string{colonMAC}, 1, reason)
	if err != nil {
		return "", err
	}
	if res.Session != "" {
		return res.Session, nil
	}
	return fmt.Sprintf("disconnect-%d", res.At.UnixNano()), nil
}

func (d steeringDispatcher) Fence(apID, mac string, duration time.Duration, reason string) error {
	srv, ok := d.manager.Server(apID)
	if !ok || srv == nil {
		return httpapi.ErrCommandUnsupported
	}
	return srv.FenceClient(mac, duration, reason)
}

func (d steeringDispatcher) Unfence(apID, mac string) error {
	srv, ok := d.manager.Server(apID)
	if !ok || srv == nil {
		return nil
	}
	srv.UnfenceClient(mac)
	return nil
}

type steeringBackend struct {
	svc *steering.Service
}

func toAPISteeringConfig(cfg model.SteeringConfig) api.SteeringConfigView {
	view := api.SteeringConfigView{
		Mode:                   cfg.Mode,
		Bands:                  append([]string(nil), cfg.Bands...),
		MaxMovesPerRun:         cfg.MaxMovesPerRun,
		APMinUptimeSec:         cfg.APMinUptimeSec,
		ClientMinDwellSec:      cfg.ClientMinDwellSec,
		CongestedUtilPct:       cfg.CongestedUtilPct,
		CongestedOwnBSSPct:     cfg.CongestedOwnBSSPct,
		SustainedCongestionMin: cfg.SustainedCongestionMin,
		MinUtilHeadroomPct:     cfg.MinUtilHeadroomPct,
		MinRSSIGainDB:          cfg.MinRSSIGainDB,
		TargetRSSIFloorDBm:     cfg.TargetRSSIFloorDBm,
		HistoryDays:               cfg.HistoryDays,
		CooldownStepsMin:          append([]int(nil), cfg.CooldownStepsMin...),
		SkipMobileClients:         cfg.SkipMobileClients,
		SignalWinRSSIThresholdDBm: cfg.SignalWinRSSIThresholdDBm,
		SoftFenceEnabled:          cfg.SoftFenceEnabled,
		SoftFenceSec:              cfg.SoftFenceSec,
	}
	if cfg.QuietHours != nil {
		view.QuietHours = &api.QuietHoursView{
			Enabled: cfg.QuietHours.Enabled,
			Start:   cfg.QuietHours.Start,
			End:     cfg.QuietHours.End,
		}
	}
	if !cfg.UpdatedAt.IsZero() {
		t := cfg.UpdatedAt
		view.UpdatedAt = &t
	}
	return view
}

func (b steeringBackend) View(siteID string) (api.SteeringView, error) {
	eval, err := b.svc.PreviewSite(siteID, b.svc.Now().UTC())
	if err != nil {
		return api.SteeringView{}, err
	}
	metaAll, _ := b.svc.Store.ClientMeta().All()
	state := b.svc.Store.Snapshot()
	apNames := map[string]string{}
	apSiteByID := map[string]string{}
	for _, ap := range state.APs {
		apNames[ap.ID] = ap.Name
		apSiteByID[ap.ID] = ap.SiteID
	}
	intervalSec, lastRun, nextRun := b.svc.ScheduleStatus()
	var lastRunPtr, nextRunPtr *time.Time
	if !lastRun.IsZero() {
		t := lastRun
		lastRunPtr = &t
	}
	if !nextRun.IsZero() {
		t := nextRun
		nextRunPtr = &t
	}

	view := api.SteeringView{
		SiteID:          eval.SiteID,
		EvaluatedAt:     eval.EvaluatedAt,
		InQuietHours:    eval.InQuietHours,
		IntervalSec:     intervalSec,
		LastRunAt:       lastRunPtr,
		NextRunAt:       nextRunPtr,
		Config:          toAPISteeringConfig(eval.Config),
		Recommendations: make([]api.SteeringRecommendationView, 0, len(eval.Recommendations)),
		Suppressed:      make([]api.SteeringSuppressedView, 0, len(eval.Suppressed)),
		StickyClients:   make([]api.SteeringBackoffView, 0, len(eval.Sticky)),
		Affinities:      []api.SteeringAffinityView{},
	}
	for _, r := range eval.Recommendations {
		view.Recommendations = append(view.Recommendations, api.SteeringRecommendationView{
			MAC: r.MAC, ClientName: r.ClientName, IP: r.IP, Band: r.Band,
			Category: r.Category, Priority: r.Priority,
			SourceAPID: r.SourceAPID, SourceAPName: r.SourceAPName,
			TargetAPID: r.TargetAPID, TargetAPName: r.TargetAPName,
			CurrentRSSI: r.CurrentRSSI, TargetRSSIEst: r.TargetRSSIEst,
			TargetRSSISamples: r.TargetRSSISamples, RSSIGainDB: r.RSSIGainDB,
			SourceUtilPct: r.SourceUtilPct, SourceOwnBSSPct: r.SourceOwnBSSPct,
			TargetUtilPct: r.TargetUtilPct, MBPerHr: r.MBPerHr,
			EstAirtimePct: r.EstAirtimePct, Why: r.Why,
			CanApply: r.CanApply, CannotApplyReason: r.CannotApplyReason,
		})
	}
	for _, s := range eval.Suppressed {
		view.Suppressed = append(view.Suppressed, api.SteeringSuppressedView{
			MAC: s.MAC, ClientName: s.ClientName, APID: s.APID, APName: s.APName,
			Band: s.Band, Reason: s.Reason, Detail: s.Detail,
		})
	}
	for _, bo := range eval.Sticky {
		normMAC := steering.NormaliseMAC(bo.MAC)
		name := ""
		if m, ok := metaAll[strings.ReplaceAll(normMAC, "-", ":")]; ok && m.Alias != "" {
			name = m.Alias
		}
		if name == "" && eval.ClientNames[normMAC] != "" {
			name = eval.ClientNames[normMAC]
		}
		if name == "" {
			name = normMAC
		}
		fromName := apNames[bo.FromAP]
		if fromName == "" {
			fromName = bo.FromAP
		}
		targetName := apNames[bo.TargetAP]
		if targetName == "" {
			targetName = bo.TargetAP
		}
		var lastSteered, cooldown *time.Time
		if !bo.LastSteeredAt.IsZero() {
			t := bo.LastSteeredAt
			lastSteered = &t
		}
		if !bo.CooldownUntil.IsZero() {
			t := bo.CooldownUntil
			cooldown = &t
		}
		var curRSSI *int
		if bo.LastCurrentRSSI < 0 {
			v := bo.LastCurrentRSSI
			curRSSI = &v
		}
		view.StickyClients = append(view.StickyClients, api.SteeringBackoffView{
			MAC: normMAC, ClientName: name, FromAP: fromName, TargetAP: targetName,
			LastCategory: bo.LastCategory, LastSteeredAt: lastSteered,
			Attempts: bo.Attempts, CooldownUntil: cooldown,
			Sticky: bo.Sticky, LastResult: bo.LastResult,
			CurrentRSSI: curRSSI, TargetRSSIEst: bo.LastTargetRSSIEst, RSSIGainDB: bo.LastRSSIGainDB,
		})
	}
	for mac, m := range metaAll {
		pol := strings.ToLower(strings.TrimSpace(m.SteeringPolicy))
		pref := strings.TrimSpace(m.PreferredAP)
		if pref == "" && (pol == "" || pol == model.SteeringPolicyAuto) {
			continue
		}
		normMAC := steering.NormaliseMAC(mac)
		curAPID := eval.ClientAPIDs[normMAC]
		connected := curAPID != ""
		if !connected && apSiteByID[pref] != siteID {
			continue
		}
		name := m.Alias
		if name == "" {
			name = eval.ClientNames[normMAC]
		}
		if name == "" {
			name = normMAC
		}
		prefName := apNames[pref]
		if prefName == "" {
			prefName = pref
		}
		curAPName := apNames[curAPID]
		if curAPName == "" {
			curAPName = curAPID
		}
		view.Affinities = append(view.Affinities, api.SteeringAffinityView{
			MAC:             normMAC,
			ClientName:      name,
			Alias:           m.Alias,
			Notes:           m.Notes,
			PreferredAPID:   pref,
			PreferredAPName: prefName,
			SteeringPolicy:  pol,
			CurrentAPID:     curAPID,
			CurrentAPName:   curAPName,
			Connected:       connected,
		})
	}
	sort.Slice(view.Affinities, func(i, j int) bool {
		li := strings.ToLower(view.Affinities[i].ClientName)
		lj := strings.ToLower(view.Affinities[j].ClientName)
		if li != lj {
			return li < lj
		}
		return view.Affinities[i].MAC < view.Affinities[j].MAC
	})
	return view, nil
}

func (b steeringBackend) PutConfig(siteID string, input api.SteeringConfigInput) (api.SteeringConfigView, error) {
	cfg := model.SteeringConfig{
		Mode:                   input.Mode,
		Bands:                  input.Bands,
		MaxMovesPerRun:         input.MaxMovesPerRun,
		APMinUptimeSec:         input.APMinUptimeSec,
		ClientMinDwellSec:      input.ClientMinDwellSec,
		CongestedUtilPct:       input.CongestedUtilPct,
		CongestedOwnBSSPct:     input.CongestedOwnBSSPct,
		SustainedCongestionMin: input.SustainedCongestionMin,
		MinUtilHeadroomPct:     input.MinUtilHeadroomPct,
		MinRSSIGainDB:          input.MinRSSIGainDB,
		TargetRSSIFloorDBm:     input.TargetRSSIFloorDBm,
		HistoryDays:               input.HistoryDays,
		CooldownStepsMin:          input.CooldownStepsMin,
		SkipMobileClients:         input.SkipMobileClients,
		SignalWinRSSIThresholdDBm: input.SignalWinRSSIThresholdDBm,
		SoftFenceEnabled:          input.SoftFenceEnabled,
		SoftFenceSec:              input.SoftFenceSec,
	}
	if input.QuietHours != nil {
		cfg.QuietHours = &model.QuietHours{
			Enabled: input.QuietHours.Enabled,
			Start:   input.QuietHours.Start,
			End:     input.QuietHours.End,
		}
	}
	saved, err := b.svc.PutConfig(siteID, cfg)
	if err != nil {
		return api.SteeringConfigView{}, err
	}
	return toAPISteeringConfig(saved), nil
}

func (b steeringBackend) Apply(siteID string, input api.SteeringApplyInput, dryRun bool, actorLabel string) (api.SteeringApplyResult, error) {
	rep, err := b.svc.Apply(siteID, input.MAC, dryRun, input.Mode, actorLabel, false)
	if err != nil {
		return api.SteeringApplyResult{}, err
	}
	items := make([]api.SteeringApplyItemView, 0, len(rep.Applied))
	for _, it := range rep.Applied {
		items = append(items, api.SteeringApplyItemView{
			MAC: it.MAC, Name: it.Name, Category: it.Category,
			FromAP: it.FromAP, TargetAP: it.TargetAP,
			Status: it.Status, ActionID: it.ActionID, Error: it.Error, Why: it.Why,
		})
	}
	return api.SteeringApplyResult{
		SiteID: rep.SiteID, Mode: rep.Mode, DryRun: rep.DryRun,
		Applied: items, Skipped: rep.Skipped,
	}, nil
}

func (b steeringBackend) ResetBackoff(siteID string, mac string) error {
	return b.svc.ResetBackoff(siteID, mac)
}

func (b steeringBackend) ResetAllBackoffs(siteID string) error {
	return b.svc.ResetSiteBackoffs(siteID)
}

func steeringMetrics(svc *steering.Service) func() []metrics.SteeringSiteMetrics {
	return func() []metrics.SteeringSiteMetrics {
		snaps := svc.SnapshotMetrics()
		out := make([]metrics.SteeringSiteMetrics, 0, len(snaps))
		for _, s := range snaps {
			out = append(out, metrics.SteeringSiteMetrics{
				SiteID:          s.SiteID,
				Recommendations: s.Recommendations,
				Suppressed:      s.Suppressed,
				StickyClients:   s.StickyClients,
			})
		}
		return out
	}
}
