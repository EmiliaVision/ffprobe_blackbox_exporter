// Copyright 2024 Emilia Vision
// Licensed under the Apache License, Version 2.0

package prober

import (
	"context"
	"log/slog"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/EmiliaVision/ffprobe_blackbox_exporter/config"
)

// ProbeFn is the function signature for all probers
type ProbeFn func(ctx context.Context, target string, cfg config.Module, rtspCfg config.RTSPConfig, ffprobePath string, registry *prometheus.Registry, logger *slog.Logger) bool

// Probers maps prober names to their functions
var Probers = map[string]ProbeFn{
	"ffprobe": ProbeFFprobe,
}
