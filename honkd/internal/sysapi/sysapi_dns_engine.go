package sysapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"honkd/internal/mosdns"
)

func (h *Handler) handleDNSEngineStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is allowed")
		return
	}
	writeJSON(w, http.StatusOK, h.cfg.MosdnsMgr.Status(r.Context()))
}

func (h *Handler) handleDNSEngineEnable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
		return
	}

	var override *mosdns.Config
	var reqCfg mosdns.Config
	dec := json.NewDecoder(io.LimitReader(r.Body, maxFetchReqBytes))
	if err := dec.Decode(&reqCfg); err != nil {
		if !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON request body: "+err.Error())
			return
		}
	} else {
		override = &reqCfg
	}

	st, err := h.cfg.MosdnsMgr.Enable(r.Context(), override)
	if err != nil {
		if errors.Is(err, mosdns.ErrInvalidConfig) {
			writeError(w, http.StatusBadRequest, "invalid_dns_engine_config", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "dns_engine_enable_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *Handler) handleDNSEngineDisable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
		return
	}

	st, err := h.cfg.MosdnsMgr.Disable(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "dns_engine_disable_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *Handler) handleDNSEngineConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
		return
	}

	var reqCfg mosdns.Config
	dec := json.NewDecoder(io.LimitReader(r.Body, maxFetchReqBytes))
	if err := dec.Decode(&reqCfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON request body: "+err.Error())
		return
	}

	st, err := h.cfg.MosdnsMgr.UpdateConfig(r.Context(), reqCfg)
	if err != nil {
		if errors.Is(err, mosdns.ErrInvalidConfig) {
			writeError(w, http.StatusBadRequest, "invalid_dns_engine_config", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "dns_engine_config_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *Handler) handleDNSEngineFlush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
		return
	}

	flushed, err := h.cfg.MosdnsMgr.FlushCache(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "dns_engine_flush_failed", err.Error())
		return
	}
	if flushed == nil {
		flushed = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"flushed": flushed,
	})
}

type dnsEngineWarmupRequest struct {
	Packs         []string `json:"packs"`
	CustomDomains []string `json:"custom_domains"`
}

func (h *Handler) handleDNSEngineWarmup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
		return
	}

	var reqBody dnsEngineWarmupRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, maxFetchReqBytes))
	if err := dec.Decode(&reqBody); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON request body: "+err.Error())
		return
	}

	wctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()

	res, err := h.cfg.MosdnsMgr.Warmup(wctx, reqBody.Packs, reqBody.CustomDomains)
	if err != nil {
		if errors.Is(err, mosdns.ErrInvalidConfig) {
			writeError(w, http.StatusBadRequest, "invalid_dns_engine_config", err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "dns_engine_warmup_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleDNSEngineUpdateCNIP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed")
		return
	}

	uctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	res, err := h.cfg.MosdnsMgr.UpdateCNIP(uctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "dns_engine_update_cn_ip_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}
