# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

ffprobe_blackbox_exporter is a Prometheus exporter that probes video streams (RTSP, RTMP, HLS) using ffprobe and exposes metrics about stream health, quality, and availability. It follows the architectural patterns of prometheus/blackbox_exporter.

## Build Commands

```bash
# Build the binary
go build -o ffprobe_blackbox_exporter ./cmd/ffprobe_blackbox_exporter

# Run tests
go test ./...

# Run a single test
go test -run TestFunctionName ./path/to/package

# Build Docker image
docker build -t ffprobe_blackbox_exporter .

# Run with config
./ffprobe_blackbox_exporter --config.file=/etc/ffprobe_blackbox_exporter/config.yaml
```

## Architecture

### Core Design Pattern: Blackbox Exporter Style

- **Stateless probing**: Each HTTP request to `/probe` triggers an independent ffprobe execution
- **Per-request registry**: Each probe creates a new Prometheus registry to avoid metric pollution
- **Target via query param**: `/probe?target=rtsp://...&module=rtsp_tcp`
- **Timeout propagation**: Respects `X-Prometheus-Scrape-Timeout-Seconds` header from Prometheus

### Request Flow

1. Prometheus scrapes `/probe?target=<stream-path>&module=<module-name>`
2. Handler extracts timeout from headers, creates context with deadline
3. Prober builds full RTSP URL from config + target path (if RTSP mode enabled)
4. ffprobe executes with JSON output format against the stream
5. Parser converts ffprobe JSON to ProbeResult struct
6. Metrics are registered to per-request registry and served

### Package Structure

```
cmd/ffprobe_blackbox_exporter/   # Entry point, CLI flags
internal/
  config/                        # YAML config parsing, module definitions
  prober/                        # ffprobe execution and JSON parsing
  handler/                       # HTTP handlers (/probe, /metrics, /health)
  metrics/                       # Prometheus metric definitions
pkg/ffprobe/                     # Shared types for library use
```

### Key Types

- **Module**: Configurable probe behavior (timeout, transport, analyzeduration, probesize)
- **ProbeResult**: Parsed output containing success status, duration, video/audio stream info
- **FFprobeOutput**: Direct mapping of ffprobe JSON structure (streams array, format object)

## Configuration

The exporter uses a module system similar to blackbox_exporter:

- `rtsp_tcp`: TCP transport, recommended for reliability
- `rtsp_udp`: UDP transport, lower latency
- `rtsp_quick`: Fast probe with shorter analysis duration
- `hls`: For HLS streams
- `generic`: Auto-detect protocol

Environment variables for credentials:
- `FFPROBE_RTSP_USER` / `FFPROBE_RTSP_PASSWORD`: RTSP authentication
- `FFPROBE_CONFIG_PATH`: Config file location
- `FFPROBE_LOG_LEVEL`: debug/info/warn/error

## Metrics Exposed

Core metrics per probe:
- `ffprobe_success` (gauge): 1 if probe succeeded
- `ffprobe_duration_seconds` (gauge): Total probe time
- `ffprobe_video_width/height/fps` (gauge): Video stream properties
- `ffprobe_video_codec_info` (gauge): Codec as label
- `ffprobe_audio_present` (gauge): Audio stream exists

Internal exporter metrics on `/metrics`:
- `ffprobe_blackbox_exporter_probes_total` (counter)
- `ffprobe_blackbox_exporter_probe_duration_seconds` (histogram)

## Dependencies

- Go 1.22+
- ffprobe binary (from FFmpeg) must be in PATH
- github.com/prometheus/client_golang for metrics
- gopkg.in/yaml.v3 for config parsing

## Testing Locally

```bash
# Start the exporter
./ffprobe_blackbox_exporter --config.file=config/config.example.yaml

# Test a probe (assumes local RTSP stream)
curl "http://localhost:9117/probe?target=live/test-stream&module=rtsp_tcp"

# Check internal metrics
curl "http://localhost:9117/metrics"

# Health check
curl "http://localhost:9117/health"
```

## Default Port

9117 (registered in Prometheus wiki for this exporter type)
