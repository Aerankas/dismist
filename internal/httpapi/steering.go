package httpapi

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/nicko170/dismist/internal/api"
	"github.com/nicko170/dismist/internal/model"
)

func (s *Server) steeringUnavailable(writer http.ResponseWriter) {
	writeAPIError(writer, newError(http.StatusNotImplemented, api.ErrorCodeUnavailable, "client steering is not available in this build"))
}

// getSteering serves GET /api/sites/$id/steering.
func (s *Server) getSteering(writer http.ResponseWriter, _ *http.Request, p params) {
	if s.config.Steering == nil {
		s.steeringUnavailable(writer)
		return
	}
	siteID := p["site"]
	if findSite(s.store.Snapshot(), siteID) == nil {
		writeAPIError(writer, notFound("site"))
		return
	}
	view, err := s.config.Steering.View(siteID)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			writeAPIError(writer, notFound("site"))
			return
		}
		log.Printf("steering view %s: %v", siteID, err)
		writeAPIError(writer, internalError("cannot evaluate client steering"))
		return
	}
	respond(writer, http.StatusOK, view)
}

// putSteering serves PUT /api/sites/$id/steering.
func (s *Server) putSteering(writer http.ResponseWriter, request *http.Request, p params) {
	if s.config.Steering == nil {
		s.steeringUnavailable(writer)
		return
	}
	siteID := p["site"]
	if findSite(s.store.Snapshot(), siteID) == nil {
		writeAPIError(writer, notFound("site"))
		return
	}
	var input api.SteeringConfigInput
	if err := decodeJSON(request, 16*1024, &input, "steering config"); err != nil {
		writeError(writer, err)
		return
	}
	cfg := model.NormaliseSteeringConfig(model.SteeringConfig{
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
	})
	if input.QuietHours != nil {
		cfg.QuietHours = &model.QuietHours{
			Enabled: input.QuietHours.Enabled,
			Start:   input.QuietHours.Start,
			End:     input.QuietHours.End,
		}
	}
	if err := model.ValidateSteeringConfig(cfg); err != nil {
		writeAPIError(writer, newError(http.StatusBadRequest, api.ErrorCodeInvalid, err.Error()))
		return
	}
	input.Mode = cfg.Mode
	input.Bands = cfg.Bands
	input.CooldownStepsMin = cfg.CooldownStepsMin
	if cfg.QuietHours != nil {
		input.QuietHours = &api.QuietHoursView{
			Enabled: cfg.QuietHours.Enabled,
			Start:   cfg.QuietHours.Start,
			End:     cfg.QuietHours.End,
		}
	}
	saved, err := s.config.Steering.PutConfig(siteID, input)
	if err != nil {
		log.Printf("steering put config %s: %v", siteID, err)
		writeAPIError(writer, internalError("cannot save steering config"))
		return
	}
	s.recordAction(request, siteID, "Updated client steering settings (mode: "+saved.Mode+")")
	respond(writer, http.StatusOK, saved)
}

// applySteering serves POST /api/sites/$id/steering/apply[?dry_run=1].
func (s *Server) applySteering(writer http.ResponseWriter, request *http.Request, p params) {
	if s.config.Steering == nil {
		s.steeringUnavailable(writer)
		return
	}
	siteID := p["site"]
	if findSite(s.store.Snapshot(), siteID) == nil {
		writeAPIError(writer, notFound("site"))
		return
	}
	var input api.SteeringApplyInput
	if request.Body != nil && request.ContentLength != 0 {
		raw, err := io.ReadAll(io.LimitReader(request.Body, 8*1024+1))
		if err != nil {
			writeAPIError(writer, newError(http.StatusBadRequest, api.ErrorCodeInvalid, "cannot read steering apply body"))
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			request.Body = io.NopCloser(bytes.NewReader(raw))
			if err := decodeJSON(request, 8*1024, &input, "steering apply"); err != nil {
				writeError(writer, err)
				return
			}
		}
	}
	if strings.TrimSpace(input.MAC) != "" {
		norm := normaliseMAC(input.MAC)
		if norm == "" {
			writeAPIError(writer, invalidField("mac", "invalid MAC address"))
			return
		}
		input.MAC = norm
	}
	if input.Mode != "" {
		input.Mode = strings.ToLower(strings.TrimSpace(input.Mode))
		if input.Mode != model.SteeringModeManual && input.Mode != model.SteeringModePartial && input.Mode != model.SteeringModeAuto {
			writeAPIError(writer, invalidField("mode", "mode must be manual, partial, or auto"))
			return
		}
	}
	isDryRun := dryRun(request)
	actor := actorOf(request)
	actorLabel := firstNonEmpty(actor.Name, string(actor.Kind))
	result, err := s.config.Steering.Apply(siteID, input, isDryRun, actorLabel)
	if err != nil {
		if errors.Is(err, model.ErrNotFound) {
			writeAPIError(writer, notFound("recommendation"))
			return
		}
		log.Printf("steering apply %s: %v", siteID, err)
		writeAPIError(writer, internalError("cannot apply client steering"))
		return
	}
	if !isDryRun {
		for _, item := range result.Applied {
			if item.Status == "accepted" {
				summary := fmt.Sprintf("Steered %s (%s) from %s to %s (%s)", item.Name, item.MAC, item.FromAP, item.TargetAP, item.Category)
				s.recordAction(request, siteID, summary)
			}
		}
	}
	respond(writer, http.StatusOK, result)
}

// resetSteeringBackoff serves DELETE /api/sites/$id/steering/backoff/$mac.
func (s *Server) resetSteeringBackoff(writer http.ResponseWriter, request *http.Request, p params) {
	if s.config.Steering == nil {
		s.steeringUnavailable(writer)
		return
	}
	siteID := p["site"]
	if findSite(s.store.Snapshot(), siteID) == nil {
		writeAPIError(writer, notFound("site"))
		return
	}
	mac := normaliseMAC(p["mac"])
	if mac == "" {
		writeAPIError(writer, invalidField("mac", "invalid MAC address"))
		return
	}
	if err := s.config.Steering.ResetBackoff(siteID, mac); err != nil {
		log.Printf("steering reset backoff %s/%s: %v", siteID, mac, err)
		writeAPIError(writer, internalError("cannot reset steering backoff"))
		return
	}
	s.recordAction(request, siteID, "Reset steering backoff for "+mac)
	respond(writer, http.StatusOK, map[string]string{"mac": mac, "status": "reset"})
}

// resetAllSteeringBackoffs serves POST /api/sites/$id/steering/backoff/reset.
func (s *Server) resetAllSteeringBackoffs(writer http.ResponseWriter, request *http.Request, p params) {
	if s.config.Steering == nil {
		s.steeringUnavailable(writer)
		return
	}
	siteID := p["site"]
	if findSite(s.store.Snapshot(), siteID) == nil {
		writeAPIError(writer, notFound("site"))
		return
	}
	if err := s.config.Steering.ResetAllBackoffs(siteID); err != nil {
		log.Printf("steering reset all backoffs %s: %v", siteID, err)
		writeAPIError(writer, internalError("cannot reset steering backoffs"))
		return
	}
	s.recordAction(request, siteID, "Reset all steering backoffs")
	respond(writer, http.StatusOK, map[string]string{"site_id": siteID, "status": "reset"})
}
