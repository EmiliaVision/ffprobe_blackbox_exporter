# RFC: ffprobe_blackbox_exporter - Video Stream Monitoring Exporter

**Author:** Emilia Vision Team
**Date:** 2025-11-28
**Status:** Draft
**Repository:** `github.com/EmiliaVision/ffprobe_blackbox_exporter`

---

## Executive Summary

A Prometheus exporter that probes video streams (RTSP, RTMP, HLS, etc.) using `ffprobe` and exposes metrics about stream health, quality, and availability. Designed following the same architectural patterns as [prometheus/blackbox_exporter](https://github.com/prometheus/blackbox_exporter).

---

## Table of Contents

1. [Business Context](#business-context)
2. [Problem Statement](#problem-statement)
3. [Solution Overview](#solution-overview)
4. [Architecture](#architecture)
5. [Metrics Specification](#metrics-specification)
6. [API Specification](#api-specification)
7. [Configuration](#configuration)
8. [Implementation Details](#implementation-details)
9. [File Structure](#file-structure)
10. [Deployment](#deployment)
11. [Integration Examples](#integration-examples)
12. [Scope Boundaries](#scope-boundaries)
13. [Success Criteria](#success-criteria)
14. [TL;DR](#tldr)
15. [Team TL;DR](#team-tldr)

---

## Business Context

### What is Emilia Vision?

Emilia Vision is a video analytics platform for restaurants. We process video streams from security cameras to provide business intelligence (table occupancy, customer flow, wait times, etc.).

### Current Infrastructure

```
┌─────────────────┐     ┌─────────────────┐     ┌─────────────────┐
│   DVRs/Cameras  │────▶│    MediaMTX     │────▶│  Processing     │
│  50+ locations  │RTSP │  (proxy/relay)  │RTSP │  (ROI pods)     │
│  Hikvision/Dahua│     │  K8s cluster    │     │  ML inference   │
└─────────────────┘     └─────────────────┘     └─────────────────┘
```

**Locations:** Colombia, Ecuador, Brazil, USA
**DVR Types:** Hikvision, Dahua, Intelbras, custom
**Protocols:** RTSP (primary), RTSPS
**Streams:** ~50 currently, growing to 200+

### Current Monitoring Stack

- **Prometheus** for metrics collection
- **Grafana** for visualization and alerting
- **blackbox_exporter** for ICMP and TCP probes
- **Prometheus Operator** with Probe CRs for orchestration

---

## Problem Statement

### What we can monitor today

| Check | Tool | What it tells us |
|-------|------|------------------|
| ICMP ping | blackbox_exporter | "Is the DVR network reachable?" |
| TCP connect | blackbox_exporter | "Is the RTSP port open?" |

### What we CANNOT monitor today

| Check | Gap |
|-------|-----|
| Stream validity | Is the RTSP stream actually decodable? |
| Video quality | Resolution, FPS, codec, bitrate |
| Stream degradation | Did quality drop from 1080p to 480p? |
| Audio presence | Does the stream have audio? |
| Connection timing | How long to get first frame? |

### Business Impact

- **Reactive incident response:** We learn about stream failures from customer complaints
- **No quality SLAs:** Cannot guarantee video quality to customers
- **Blind troubleshooting:** When streams fail, we don't know if it's network, DVR, or MediaMTX

---

## Solution Overview

### ffprobe_blackbox_exporter

A Prometheus exporter that:

1. Receives probe requests via HTTP (like blackbox_exporter)
2. Executes `ffprobe` against the target stream
3. Parses ffprobe JSON output
4. Returns Prometheus metrics about the stream

### Why ffprobe?

- Industry standard tool for stream analysis
- Supports all major protocols (RTSP, RTMP, HLS, HTTP, etc.)
- Provides detailed codec and format information
- Lightweight probe mode (doesn't decode full video)
- Part of FFmpeg, actively maintained

### Design Philosophy

**Follow blackbox_exporter patterns:**

1. **Stateless probing:** Each request is independent
2. **Per-request registry:** Don't pollute global metrics
3. **Target via query param:** `/probe?target=rtsp://...`
4. **Module system:** Configure different probe behaviors
5. **Timeout propagation:** Respect Prometheus scrape timeout

---

## Architecture

### High-Level Flow

```
┌──────────────────┐      ┌──────────────────┐      ┌──────────────────┐
│    Prometheus    │      │ ffprobe_blackbox_exporter │      │   Video Source   │
│                  │      │                  │      │                  │
│  ┌────────────┐  │ HTTP │  ┌────────────┐  │      │  ┌────────────┐  │
│  │  Probe CR  │──┼──────┼─▶│  /probe    │  │      │  │  MediaMTX  │  │
│  │            │  │      │  │  handler   │  │      │  │  or DVR    │  │
│  └────────────┘  │      │  └─────┬──────┘  │      │  └────────────┘  │
│                  │      │        │         │      │        ▲         │
│  Scrape every    │      │        ▼         │      │        │         │
│  5 minutes       │      │  ┌────────────┐  │ RTSP │        │         │
│                  │      │  │  ffprobe   │──┼──────┼────────┘         │
│                  │      │  │  executor  │  │      │                  │
│  ┌────────────┐  │      │  └─────┬──────┘  │      │                  │
│  │  Store     │◀─┼──────┼────────┘         │      │                  │
│  │  metrics   │  │ Prom │  Parse JSON      │      │                  │
│  └────────────┘  │ fmt  │  Return metrics  │      │                  │
└──────────────────┘      └──────────────────┘      └──────────────────┘
```

### Component Diagram

```
ffprobe_blackbox_exporter/
│
├── HTTP Server (:9117)
│   ├── GET /probe?target=...&module=...
│   ├── GET /metrics (internal metrics)
│   └── GET /health
│
├── Prober Engine
│   ├── Module loader (from config)
│   ├── ffprobe executor
│   ├── JSON parser
│   └── Metric generator
│
└── Configuration
    ├── config.yaml
    └── Environment variables
```

### Sequence Diagram

```
Prometheus          ffprobe_blackbox_exporter              ffprobe              MediaMTX
    │                      │                         │                    │
    │ GET /probe?target=   │                         │                    │
    │ live/no-rec/foo/1/1  │                         │                    │
    │─────────────────────▶│                         │                    │
    │                      │                         │                    │
    │                      │ Build RTSP URL          │                    │
    │                      │ from config + target    │                    │
    │                      │                         │                    │
    │                      │ exec ffprobe            │                    │
    │                      │ -rtsp_transport tcp     │                    │
    │                      │ -print_format json      │                    │
    │                      │────────────────────────▶│                    │
    │                      │                         │                    │
    │                      │                         │ RTSP DESCRIBE      │
    │                      │                         │───────────────────▶│
    │                      │                         │                    │
    │                      │                         │◀───────────────────│
    │                      │                         │ SDP response       │
    │                      │                         │                    │
    │                      │                         │ RTSP SETUP/PLAY    │
    │                      │                         │───────────────────▶│
    │                      │                         │                    │
    │                      │                         │◀───────────────────│
    │                      │                         │ RTP packets        │
    │                      │                         │                    │
    │                      │◀────────────────────────│                    │
    │                      │ JSON output             │                    │
    │                      │                         │                    │
    │                      │ Parse JSON              │                    │
    │                      │ Generate metrics        │                    │
    │                      │                         │                    │
    │◀─────────────────────│                         │                    │
    │ Prometheus metrics   │                         │                    │
    │                      │                         │                    │
```

---

## Metrics Specification

### Connection Metrics

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `ffprobe_success` | Gauge | target, module | 1 if probe succeeded, 0 otherwise |
| `ffprobe_duration_seconds` | Gauge | target, module | Total time for the probe |
| `ffprobe_connect_time_seconds` | Gauge | target, module | Time to establish connection |
| `ffprobe_first_frame_time_seconds` | Gauge | target, module | Time to receive first frame |

### Video Stream Metrics

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `ffprobe_video_present` | Gauge | target | 1 if video stream exists |
| `ffprobe_video_width` | Gauge | target | Video width in pixels |
| `ffprobe_video_height` | Gauge | target | Video height in pixels |
| `ffprobe_video_fps` | Gauge | target | Frames per second |
| `ffprobe_video_bitrate_bps` | Gauge | target | Video bitrate in bits/sec |
| `ffprobe_video_codec_info` | Gauge | target, codec, profile | 1 with codec info as labels |

### Audio Stream Metrics

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `ffprobe_audio_present` | Gauge | target | 1 if audio stream exists |
| `ffprobe_audio_sample_rate_hz` | Gauge | target | Audio sample rate |
| `ffprobe_audio_channels` | Gauge | target | Number of audio channels |
| `ffprobe_audio_bitrate_bps` | Gauge | target | Audio bitrate in bits/sec |
| `ffprobe_audio_codec_info` | Gauge | target, codec | 1 with codec as label |

### Format Metrics

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `ffprobe_format_info` | Gauge | target, format | 1 with format name as label |
| `ffprobe_probe_score` | Gauge | target | ffprobe confidence score 0-100 |
| `ffprobe_stream_count` | Gauge | target | Total number of streams |

### Exporter Internal Metrics

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `ffprobe_blackbox_exporter_build_info` | Gauge | version, revision, goversion | Build information |
| `ffprobe_blackbox_exporter_probes_total` | Counter | module, success | Total probes executed |
| `ffprobe_blackbox_exporter_probe_duration_seconds` | Histogram | module | Probe duration distribution |

### Example Output

```prometheus
# HELP ffprobe_success Displays whether the probe was successful
# TYPE ffprobe_success gauge
ffprobe_success{target="live/no-rec/Parmessano/Parmessano/Strada/1/1/0",module="rtsp_tcp"} 1

# HELP ffprobe_duration_seconds Total probe duration in seconds
# TYPE ffprobe_duration_seconds gauge
ffprobe_duration_seconds{target="live/no-rec/Parmessano/Parmessano/Strada/1/1/0",module="rtsp_tcp"} 2.347

# HELP ffprobe_video_width Video width in pixels
# TYPE ffprobe_video_width gauge
ffprobe_video_width{target="live/no-rec/Parmessano/Parmessano/Strada/1/1/0"} 1920

# HELP ffprobe_video_height Video height in pixels
# TYPE ffprobe_video_height gauge
ffprobe_video_height{target="live/no-rec/Parmessano/Parmessano/Strada/1/1/0"} 1080

# HELP ffprobe_video_fps Video frames per second
# TYPE ffprobe_video_fps gauge
ffprobe_video_fps{target="live/no-rec/Parmessano/Parmessano/Strada/1/1/0"} 25

# HELP ffprobe_video_codec_info Video codec information
# TYPE ffprobe_video_codec_info gauge
ffprobe_video_codec_info{target="live/no-rec/Parmessano/Parmessano/Strada/1/1/0",codec="h264",profile="high"} 1

# HELP ffprobe_audio_present Whether audio stream is present
# TYPE ffprobe_audio_present gauge
ffprobe_audio_present{target="live/no-rec/Parmessano/Parmessano/Strada/1/1/0"} 1

# HELP ffprobe_audio_codec_info Audio codec information
# TYPE ffprobe_audio_codec_info gauge
ffprobe_audio_codec_info{target="live/no-rec/Parmessano/Parmessano/Strada/1/1/0",codec="aac"} 1
```

---

## API Specification

### Probe Endpoint

```
GET /probe
```

**Query Parameters:**

| Parameter | Required | Default | Description |
|-----------|----------|---------|-------------|
| `target` | Yes | - | Stream path or full URL |
| `module` | No | `rtsp_tcp` | Probe module from config |

**Headers:**

| Header | Description |
|--------|-------------|
| `X-Prometheus-Scrape-Timeout-Seconds` | Override default timeout |

**Response:** Prometheus text format metrics

### Metrics Endpoint

```
GET /metrics
```

Returns internal exporter metrics (probes_total, etc.)

### Health Endpoint

```
GET /health
GET /ready
```

Returns 200 OK if service is healthy.

### Example Request

```bash
curl "http://localhost:9117/probe?target=live/no-rec/Parmessano/Parmessano/Strada/1/1/0&module=rtsp_tcp"
```

---

## Configuration

### Configuration File

```yaml
# /etc/ffprobe_blackbox_exporter/config.yaml

# Server configuration
server:
  listen_address: ":9117"
  read_timeout: "30s"
  write_timeout: "30s"

# Default settings for probes
defaults:
  timeout: "10s"
  ffprobe_path: "/usr/bin/ffprobe"

# RTSP URL construction (optional)
# If set, target is treated as a path and URL is constructed
rtsp:
  enabled: true
  scheme: "rtsp"
  host: "localhost"
  port: 8554
  # Credentials from environment: FFPROBE_RTSP_USER, FFPROBE_RTSP_PASSWORD

# Probe modules
modules:
  # TCP transport (reliable, recommended)
  rtsp_tcp:
    prober: ffprobe
    timeout: 10s
    ffprobe:
      transport: tcp
      analyzeduration: "5000000"   # 5 seconds in microseconds
      probesize: "5000000"         # 5MB

  # UDP transport (lower latency, may have packet loss)
  rtsp_udp:
    prober: ffprobe
    timeout: 10s
    ffprobe:
      transport: udp
      analyzeduration: "5000000"
      probesize: "5000000"

  # Quick probe (faster, less accurate)
  rtsp_quick:
    prober: ffprobe
    timeout: 5s
    ffprobe:
      transport: tcp
      analyzeduration: "1000000"   # 1 second
      probesize: "1000000"         # 1MB

  # HLS probe
  hls:
    prober: ffprobe
    timeout: 15s
    ffprobe:
      analyzeduration: "10000000"

  # Generic (auto-detect protocol)
  generic:
    prober: ffprobe
    timeout: 10s
```

### Environment Variables

| Variable | Description | Default |
|----------|-------------|---------|
| `FFPROBE_CONFIG_PATH` | Path to config file | `/etc/ffprobe_blackbox_exporter/config.yaml` |
| `FFPROBE_LISTEN_ADDRESS` | Listen address | `:9117` |
| `FFPROBE_RTSP_USER` | RTSP username | - |
| `FFPROBE_RTSP_PASSWORD` | RTSP password | - |
| `FFPROBE_LOG_LEVEL` | Log level (debug, info, warn, error) | `info` |
| `FFPROBE_LOG_FORMAT` | Log format (json, logfmt) | `logfmt` |

---

## Implementation Details

### ffprobe Execution

```go
func (p *Prober) runFFprobe(ctx context.Context, target string, module Module) (*ProbeResult, error) {
    // Build RTSP URL if rtsp config is enabled
    var streamURL string
    if p.config.RTSP.Enabled {
        streamURL = fmt.Sprintf("%s://%s:%s@%s:%d/%s",
            p.config.RTSP.Scheme,
            p.config.RTSP.User,
            p.config.RTSP.Password,
            p.config.RTSP.Host,
            p.config.RTSP.Port,
            target,
        )
    } else {
        streamURL = target
    }

    args := []string{
        "-v", "error",
        "-print_format", "json",
        "-show_streams",
        "-show_format",
    }

    // Add transport if RTSP
    if strings.HasPrefix(streamURL, "rtsp") {
        args = append(args, "-rtsp_transport", module.FFprobe.Transport)
    }

    // Add analysis options
    if module.FFprobe.AnalyzeDuration != "" {
        args = append(args, "-analyzeduration", module.FFprobe.AnalyzeDuration)
    }
    if module.FFprobe.ProbeSize != "" {
        args = append(args, "-probesize", module.FFprobe.ProbeSize)
    }

    // Add timeout
    timeoutMicro := int64(module.Timeout.Seconds() * 1000000)
    args = append(args, "-timeout", strconv.FormatInt(timeoutMicro, 10))

    // Add target URL (credentials not logged)
    args = append(args, streamURL)

    cmd := exec.CommandContext(ctx, p.config.Defaults.FFprobePath, args...)

    startTime := time.Now()
    output, err := cmd.Output()
    duration := time.Since(startTime)

    if err != nil {
        return &ProbeResult{
            Success:  false,
            Duration: duration,
            Error:    err.Error(),
        }, nil
    }

    return p.parseFFprobeOutput(output, duration)
}
```

### ffprobe JSON Output Structure

```go
type FFprobeOutput struct {
    Streams []FFprobeStream `json:"streams"`
    Format  FFprobeFormat   `json:"format"`
}

type FFprobeStream struct {
    Index          int    `json:"index"`
    CodecName      string `json:"codec_name"`
    CodecLongName  string `json:"codec_long_name"`
    CodecType      string `json:"codec_type"`      // "video" or "audio"
    Profile        string `json:"profile"`
    Width          int    `json:"width,omitempty"`
    Height         int    `json:"height,omitempty"`
    PixFmt         string `json:"pix_fmt,omitempty"`
    RFrameRate     string `json:"r_frame_rate"`    // "25/1"
    AvgFrameRate   string `json:"avg_frame_rate"`
    BitRate        string `json:"bit_rate"`
    SampleRate     string `json:"sample_rate,omitempty"`
    Channels       int    `json:"channels,omitempty"`
    ChannelLayout  string `json:"channel_layout,omitempty"`
}

type FFprobeFormat struct {
    FormatName     string `json:"format_name"`
    FormatLongName string `json:"format_long_name"`
    Duration       string `json:"duration"`
    BitRate        string `json:"bit_rate"`
    ProbeScore     int    `json:"probe_score"`
    NbStreams      int    `json:"nb_streams"`
}
```

### Metric Registration (Per-Request Registry)

```go
func probeHandler(w http.ResponseWriter, r *http.Request) {
    target := r.URL.Query().Get("target")
    moduleName := r.URL.Query().Get("module")
    if moduleName == "" {
        moduleName = "rtsp_tcp"
    }

    // Create new registry for this probe (like blackbox_exporter)
    registry := prometheus.NewRegistry()

    // Execute probe
    result := prober.Probe(r.Context(), target, moduleName)

    // Register metrics with result
    registerMetrics(registry, target, moduleName, result)

    // Serve metrics
    h := promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
    h.ServeHTTP(w, r)
}

func registerMetrics(registry *prometheus.Registry, target, module string, result *ProbeResult) {
    // Success metric
    successGauge := prometheus.NewGauge(prometheus.GaugeOpts{
        Name: "ffprobe_success",
        Help: "Displays whether the probe was successful",
    })
    successGauge.Set(boolToFloat(result.Success))
    registry.MustRegister(successGauge)

    // Duration metric
    durationGauge := prometheus.NewGauge(prometheus.GaugeOpts{
        Name: "ffprobe_duration_seconds",
        Help: "Total probe duration in seconds",
    })
    durationGauge.Set(result.Duration.Seconds())
    registry.MustRegister(durationGauge)

    // Video metrics (if present)
    if result.Video != nil {
        videoWidthGauge := prometheus.NewGauge(prometheus.GaugeOpts{
            Name: "ffprobe_video_width",
            Help: "Video width in pixels",
        })
        videoWidthGauge.Set(float64(result.Video.Width))
        registry.MustRegister(videoWidthGauge)

        // ... more video metrics
    }

    // ... audio metrics, format metrics, etc.
}
```

### Timeout Handling

```go
func probeHandler(w http.ResponseWriter, r *http.Request) {
    // Get timeout from Prometheus header or use default
    timeoutSeconds, err := getTimeout(r, module.Timeout)
    if err != nil {
        http.Error(w, err.Error(), http.StatusBadRequest)
        return
    }

    // Create context with timeout
    ctx, cancel := context.WithTimeout(r.Context(), timeoutSeconds)
    defer cancel()

    // Execute probe with context
    result := prober.Probe(ctx, target, moduleName)

    // ...
}

func getTimeout(r *http.Request, defaultTimeout time.Duration) (time.Duration, error) {
    // Check Prometheus header
    if v := r.Header.Get("X-Prometheus-Scrape-Timeout-Seconds"); v != "" {
        timeoutSeconds, err := strconv.ParseFloat(v, 64)
        if err != nil {
            return 0, err
        }
        // Leave some buffer for response
        return time.Duration(timeoutSeconds*0.9) * time.Second, nil
    }
    return defaultTimeout, nil
}
```

---

## File Structure

```
ffprobe_blackbox_exporter/
├── cmd/
│   └── ffprobe_blackbox_exporter/
│       └── main.go                 # Entry point
├── internal/
│   ├── config/
│   │   └── config.go               # Configuration parsing
│   ├── prober/
│   │   ├── prober.go               # Main prober logic
│   │   ├── ffprobe.go              # ffprobe execution
│   │   └── parser.go               # JSON output parsing
│   ├── handler/
│   │   ├── probe.go                # /probe handler
│   │   ├── metrics.go              # /metrics handler
│   │   └── health.go               # /health handler
│   └── metrics/
│       └── metrics.go              # Metric definitions
├── pkg/
│   └── ffprobe/
│       └── types.go                # Shared types (for library use)
├── config/
│   └── config.example.yaml         # Example configuration
├── Dockerfile
├── Makefile
├── go.mod
├── go.sum
├── README.md
├── LICENSE                         # Apache 2.0
├── CONTRIBUTING.md
└── .github/
    └── workflows/
        ├── build.yaml
        └── release.yaml
```

### Line Count Estimates

| File | Estimated Lines | Description |
|------|-----------------|-------------|
| `cmd/ffprobe_blackbox_exporter/main.go` | ~100 | Entry point, flag parsing |
| `internal/config/config.go` | ~150 | Config struct and loading |
| `internal/prober/prober.go` | ~200 | Main probe orchestration |
| `internal/prober/ffprobe.go` | ~150 | ffprobe command execution |
| `internal/prober/parser.go` | ~200 | JSON parsing and conversion |
| `internal/handler/probe.go` | ~150 | HTTP handler for /probe |
| `internal/handler/metrics.go` | ~50 | Internal metrics handler |
| `internal/handler/health.go` | ~30 | Health check handler |
| `internal/metrics/metrics.go` | ~200 | Metric registration |
| `pkg/ffprobe/types.go` | ~100 | Shared type definitions |
| **Total Go** | **~1330** | |
| `Dockerfile` | ~30 | Multi-stage build |
| `Makefile` | ~80 | Build targets |
| `README.md` | ~300 | Documentation |
| `config.example.yaml` | ~50 | Example config |
| **Total** | **~1790** | |

---

## Deployment

### Dockerfile

```dockerfile
# Build stage
FROM golang:1.22-alpine AS builder

WORKDIR /app

# Install build dependencies
RUN apk add --no-cache git make

# Copy go mod files
COPY go.mod go.sum ./
RUN go mod download

# Copy source
COPY . .

# Build
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /ffprobe_blackbox_exporter ./cmd/ffprobe_blackbox_exporter

# Runtime stage
FROM alpine:3.20

# Install ffmpeg (includes ffprobe)
RUN apk add --no-cache ffmpeg

# Copy binary
COPY --from=builder /ffprobe_blackbox_exporter /usr/local/bin/ffprobe_blackbox_exporter

# Copy default config
COPY config/config.example.yaml /etc/ffprobe_blackbox_exporter/config.yaml

# Create non-root user
RUN adduser -D -H -s /sbin/nologin ffprobe
USER ffprobe

EXPOSE 9117

ENTRYPOINT ["ffprobe_blackbox_exporter"]
CMD ["--config.file=/etc/ffprobe_blackbox_exporter/config.yaml"]
```

### Kubernetes Deployment

```yaml
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: ffprobe-blackbox-exporter-config
  namespace: mediamtx
data:
  config.yaml: |
    server:
      listen_address: ":9117"

    defaults:
      timeout: "10s"
      ffprobe_path: "/usr/bin/ffprobe"

    rtsp:
      enabled: true
      scheme: "rtsp"
      host: "localhost"
      port: 8554

    modules:
      rtsp_tcp:
        prober: ffprobe
        timeout: 10s
        ffprobe:
          transport: tcp
          analyzeduration: "5000000"
          probesize: "5000000"

      rtsp_udp:
        prober: ffprobe
        timeout: 10s
        ffprobe:
          transport: udp
          analyzeduration: "5000000"
          probesize: "5000000"

---
apiVersion: v1
kind: Secret
metadata:
  name: ffprobe-blackbox-exporter-credentials
  namespace: mediamtx
type: Opaque
stringData:
  rtsp-user: "emilia"
  rtsp-password: "your-password-here"

---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ffprobe-blackbox-exporter
  namespace: mediamtx
  labels:
    app: ffprobe-blackbox-exporter
spec:
  replicas: 1
  selector:
    matchLabels:
      app: ffprobe-blackbox-exporter
  template:
    metadata:
      labels:
        app: ffprobe-blackbox-exporter
      annotations:
        prometheus.io/scrape: "true"
        prometheus.io/port: "9117"
        prometheus.io/path: "/metrics"
    spec:
      containers:
        - name: ffprobe-blackbox-exporter
          image: ghcr.io/emiliavision/ffprobe_blackbox_exporter:latest
          args:
            - "--config.file=/etc/ffprobe_blackbox_exporter/config.yaml"
          ports:
            - name: http
              containerPort: 9117
              protocol: TCP
          env:
            - name: FFPROBE_RTSP_USER
              valueFrom:
                secretKeyRef:
                  name: ffprobe-blackbox-exporter-credentials
                  key: rtsp-user
            - name: FFPROBE_RTSP_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: ffprobe-blackbox-exporter-credentials
                  key: rtsp-password
            - name: FFPROBE_LOG_LEVEL
              value: "info"
          volumeMounts:
            - name: config
              mountPath: /etc/ffprobe_blackbox_exporter
          resources:
            requests:
              cpu: 100m
              memory: 64Mi
            limits:
              cpu: 500m
              memory: 256Mi
          livenessProbe:
            httpGet:
              path: /health
              port: http
            initialDelaySeconds: 5
            periodSeconds: 10
          readinessProbe:
            httpGet:
              path: /ready
              port: http
            initialDelaySeconds: 5
            periodSeconds: 10
      volumes:
        - name: config
          configMap:
            name: ffprobe-blackbox-exporter-config

---
apiVersion: v1
kind: Service
metadata:
  name: ffprobe-blackbox-exporter
  namespace: mediamtx
  labels:
    app: ffprobe-blackbox-exporter
spec:
  type: ClusterIP
  ports:
    - name: http
      port: 9117
      targetPort: http
      protocol: TCP
  selector:
    app: ffprobe-blackbox-exporter
```

---

## Integration Examples

### Prometheus Probe CR (Prometheus Operator)

```yaml
apiVersion: monitoring.coreos.com/v1
kind: Probe
metadata:
  name: rtsp-parmessano-strada-1-1
  namespace: mediamtx
  labels:
    release: kube-prometheus-stack
    app: ffprobe-probe
spec:
  jobName: camera-rtsp-probe
  interval: 5m
  scrapeTimeout: 30s
  module: rtsp_tcp
  prober:
    url: ffprobe-blackbox-exporter.mediamtx.svc.cluster.local:9117
    path: /probe
  targets:
    staticConfig:
      labels:
        emilia_client: Parmessano
        emilia_restaurant: Parmessano
        emilia_location: Strada
        emilia_dvr_id: "1"
        emilia_channel: "1"
      static:
        - live/no-rec/Parmessano/Parmessano/Strada/1/1/0
```

### Prometheus Static Config

```yaml
scrape_configs:
  - job_name: 'ffprobe_blackbox_exporter'
    metrics_path: /probe
    params:
      module: [rtsp_tcp]
    static_configs:
      - targets:
          - live/no-rec/Parmessano/Parmessano/Strada/1/1/0
          - live/no-rec/Hot/Hot/Barranquilla/1/1/0
        labels:
          __param_module: rtsp_tcp
    relabel_configs:
      - source_labels: [__address__]
        target_label: __param_target
      - source_labels: [__param_target]
        target_label: instance
      - target_label: __address__
        replacement: ffprobe-blackbox-exporter:9117
```

### Grafana Dashboard Queries

```promql
# Stream availability by client
avg by (emilia_client) (ffprobe_success{job="camera-rtsp-probe"})

# Average probe duration
avg by (emilia_location) (ffprobe_duration_seconds{job="camera-rtsp-probe"})

# Streams with degraded resolution (below 720p)
ffprobe_video_height{job="camera-rtsp-probe"} < 720

# Streams with low FPS
ffprobe_video_fps{job="camera-rtsp-probe"} < 15

# Streams without audio
ffprobe_audio_present{job="camera-rtsp-probe"} == 0
```

### Alert Rules

```yaml
groups:
  - name: ffprobe_blackbox_exporter
    rules:
      - alert: StreamDown
        expr: ffprobe_success{job="camera-rtsp-probe"} == 0
        for: 5m
        labels:
          severity: critical
        annotations:
          summary: "Stream {{ $labels.emilia_client }}/{{ $labels.emilia_location }} is down"
          description: "RTSP probe has been failing for 5 minutes"

      - alert: StreamDegraded
        expr: ffprobe_video_height{job="camera-rtsp-probe"} < 720
        for: 10m
        labels:
          severity: warning
        annotations:
          summary: "Stream {{ $labels.emilia_client }}/{{ $labels.emilia_location }} has degraded quality"
          description: "Video resolution is below 720p (current: {{ $value }})"

      - alert: StreamLowFPS
        expr: ffprobe_video_fps{job="camera-rtsp-probe"} < 15
        for: 10m
        labels:
          severity: warning
        annotations:
          summary: "Stream {{ $labels.emilia_client }}/{{ $labels.emilia_location }} has low FPS"
          description: "FPS is below 15 (current: {{ $value }})"

      - alert: ProbeSlowResponse
        expr: ffprobe_duration_seconds{job="camera-rtsp-probe"} > 10
        for: 5m
        labels:
          severity: warning
        annotations:
          summary: "Slow probe response for {{ $labels.emilia_client }}/{{ $labels.emilia_location }}"
          description: "Probe is taking more than 10 seconds"
```

---

## Scope Boundaries

### What WILL be implemented

- HTTP server with `/probe`, `/metrics`, `/health` endpoints
- ffprobe execution with configurable parameters
- JSON parsing for video/audio stream information
- Per-request Prometheus registry (like blackbox_exporter)
- Timeout handling from Prometheus headers
- YAML configuration with module system
- RTSP URL construction from config + target path
- Docker image with ffprobe included
- Kubernetes manifests (Deployment, Service, ConfigMap)
- Basic README and documentation

### What will NOT be implemented (v1.0)

- Web UI for configuration
- Stream recording or caching
- Historical data storage
- Authentication on the exporter itself
- TLS/HTTPS support (use a sidecar or ingress)
- Probe scheduling (Prometheus handles this)
- Direct integration with MediaMTX API
- Push-based metrics (Pushgateway integration)
- Multi-architecture Docker builds (only amd64 initially)

### Assumptions

- ffprobe is available in the container image
- Prometheus Operator is deployed for Probe CRs
- MediaMTX is accessible from the exporter pod
- Network policies allow traffic between namespaces
- Credentials are managed via Kubernetes secrets

---

## Success Criteria

### Functional

- [ ] `/probe` endpoint returns valid Prometheus metrics
- [ ] `ffprobe_success` correctly reports stream availability
- [ ] Video metrics (width, height, fps) are accurate
- [ ] Audio metrics are reported when audio is present
- [ ] Timeout is respected from Prometheus header
- [ ] Module system allows different probe configurations

### Performance

- [ ] Probe completes in < 10 seconds for healthy streams
- [ ] Exporter handles 10 concurrent probes without issues
- [ ] Memory usage < 256MB under normal load
- [ ] No goroutine leaks after probe completion

### Operational

- [ ] Health endpoint returns correct status
- [ ] Logs include request tracing
- [ ] Metrics endpoint shows internal stats
- [ ] Graceful shutdown on SIGTERM

---

## TL;DR

| Item | Value |
|------|-------|
| **Total files to create** | ~15 |
| **Total estimated lines** | ~1790 |
| **Language** | Go |
| **External dependency** | ffprobe (FFmpeg) |
| **Default port** | 9117 |
| **Key deliverables** | HTTP server, ffprobe integration, Prometheus metrics, Docker image, K8s manifests |
| **What will NOT be included** | Web UI, recording, auth, TLS, push metrics |

---

## Team TL;DR

**Video Stream Health Monitoring System**

- **What we're building:** An automated system that checks every 5 minutes if our restaurant camera streams are working properly and at the expected quality (resolution, frame rate, codec)

- **Why it matters:** Today we find out about video problems from customer complaints. This lets us detect and fix issues before customers notice, improving reliability from reactive to proactive

- **Timeline impact:** Reduces incident response time from hours to minutes. Foundation for video quality SLAs with customers

---

## References

- [prometheus/blackbox_exporter](https://github.com/prometheus/blackbox_exporter) - Architecture reference
- [FFprobe documentation](https://ffmpeg.org/ffprobe.html) - Stream analysis tool
- [Prometheus Probe CR](https://prometheus-operator.dev/docs/operator/api/#monitoring.coreos.com/v1.Probe) - K8s integration
- [Prometheus client_golang](https://github.com/prometheus/client_golang) - Go client library
