package api

import (
	"net/http"
	"strings"

	"github.com/liuzhaojun/print-portal/internal/maintenance"
)

// handlePrinterMaintenance returns driver-declared maintenance actions and
// executes one of them.
func (s *Server) handlePrinterMaintenance(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	p, err := s.store.GetPrinterByName(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", err.Error())
		return
	}
	if p == nil {
		writeError(w, http.StatusNotFound, "not_found", "printer not found")
		return
	}
	action := r.PathValue("action")
	if action == "" {
		caps := s.drivers.MaintenanceCapabilities(r.Context(), p.Model)
		if caps.Status == "parsing" {
			s.parseCapabilitiesAsync(p.Model)
		}
		writeJSON(w, http.StatusOK, caps)
		return
	}
	output, err := s.drivers.RunMaintenance(r.Context(), p.Model, action)
	if err != nil {
		writeError(w, http.StatusBadRequest, "maintenance_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "output": output})
}

// handlePrinterAntiClogConfig 更新指定打印机的智能防堵头定时维护策略。
func (s *Server) handlePrinterAntiClogConfig(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	p, err := s.store.GetPrinterByName(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", err.Error())
		return
	}
	if p == nil {
		writeError(w, http.StatusNotFound, "not_found", "printer not found")
		return
	}
	var body struct {
		Enabled  bool   `json:"enabled"`
		IdleDays int    `json:"idle_days"`
		Window   string `json:"window"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	idleDays := body.IdleDays
	if idleDays <= 0 {
		idleDays = 5
	}
	if idleDays > 30 {
		writeError(w, http.StatusUnprocessableEntity, "invalid_idle_days", "闲置天数须在 1 至 30 天之间")
		return
	}
	window := strings.TrimSpace(body.Window)
	if window == "" {
		window = "09:00-21:00"
	}
	if _, _, err := maintenance.ParseWindow(window); err != nil {
		writeError(w, http.StatusUnprocessableEntity, "invalid_window", err.Error())
		return
	}
	if err := s.store.UpdatePrinterAntiClog(p.ID, body.Enabled, idleDays, window); err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", err.Error())
		return
	}
	updated, err := s.store.GetPrinter(p.ID)
	if err != nil || updated == nil {
		writeError(w, http.StatusInternalServerError, "storage_error", "failed to reload printer")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// handlePrinterAntiClogRun 立即为指定打印机提交一张极简 CMYK 喷头防堵维护页。
func (s *Server) handlePrinterAntiClogRun(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	p, err := s.store.GetPrinterByName(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "storage_error", err.Error())
		return
	}
	if p == nil {
		writeError(w, http.StatusNotFound, "not_found", "printer not found")
		return
	}
	j, err := s.antiClog.Trigger(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusConflict, "anti_clog_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id":  j.ID,
		"status":  j.Status,
		"printer": p.Name,
	})
}
