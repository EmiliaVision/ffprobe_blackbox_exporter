// Copyright 2024 Emilia Vision
// Licensed under the Apache License, Version 2.0

package prober

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/EmiliaVision/ffprobe_blackbox_exporter/config"
)

// Handler handles probe requests
func Handler(w http.ResponseWriter, r *http.Request, c *config.Config, logger *slog.Logger, timeoutOffset float64, params url.Values) {
	if params == nil {
		params = r.URL.Query()
	}

	// Get module name
	moduleName := params.Get("module")
	if moduleName == "" {
		moduleName = "rtsp_tcp"
	}

	module, ok := c.Modules[moduleName]
	if !ok {
		http.Error(w, fmt.Sprintf("Unknown module %q", moduleName), http.StatusBadRequest)
		logger.Debug("Unknown module requested", "module", moduleName)
		return
	}

	// Get target
	target := params.Get("target")
	if target == "" {
		http.Error(w, "Target parameter is missing", http.StatusBadRequest)
		return
	}

	// Calculate timeout
	timeoutSeconds, err := getTimeout(r, module, timeoutOffset)
	if err != nil {
		http.Error(w, fmt.Sprintf("Failed to parse timeout: %s", err), http.StatusInternalServerError)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(timeoutSeconds*float64(time.Second)))
	defer cancel()

	// Get prober function
	prober, ok := Probers[module.Prober]
	if !ok {
		http.Error(w, fmt.Sprintf("Unknown prober %q", module.Prober), http.StatusBadRequest)
		return
	}

	// Create per-request registry
	registry := prometheus.NewRegistry()

	// Create success gauge
	probeSuccessGauge := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_success",
		Help: "Displays whether or not the probe was successful",
	})
	registry.MustRegister(probeSuccessGauge)

	// Execute probe
	logger.Debug("Beginning probe", "module", moduleName, "target", target, "timeout", timeoutSeconds)
	start := time.Now()
	success := prober(ctx, target, module, c.RTSP, c.Defaults.FFprobePath, registry, logger)
	duration := time.Since(start)

	if success {
		probeSuccessGauge.Set(1)
		logger.Debug("Probe succeeded", "target", target, "duration", duration)
	} else {
		probeSuccessGauge.Set(0)
		logger.Error("Probe failed", "target", target, "duration", duration)
	}

	// Serve metrics
	h := promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
	h.ServeHTTP(w, r)
}

// getTimeout calculates the timeout from Prometheus header or module config
func getTimeout(r *http.Request, module config.Module, offset float64) (float64, error) {
	var timeoutSeconds float64

	// Check Prometheus header
	if v := r.Header.Get("X-Prometheus-Scrape-Timeout-Seconds"); v != "" {
		var err error
		timeoutSeconds, err = strconv.ParseFloat(v, 64)
		if err != nil {
			return 0, err
		}
	}

	// Default timeout
	if timeoutSeconds == 0 {
		timeoutSeconds = 120
	}

	// Apply offset and module timeout
	maxTimeoutSeconds := timeoutSeconds - offset
	if module.Timeout.Seconds() < maxTimeoutSeconds && module.Timeout.Seconds() > 0 || maxTimeoutSeconds < 0 {
		timeoutSeconds = module.Timeout.Seconds()
	} else {
		timeoutSeconds = maxTimeoutSeconds
	}

	return timeoutSeconds, nil
}
