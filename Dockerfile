# syntax=docker/dockerfile:1.7
# Dockerfile for ffprobe_blackbox_exporter
# Prometheus exporter for video stream health monitoring via ffprobe

ARG GO_VERSION=1.25

# ---- Builder Stage ----
FROM golang:${GO_VERSION}-bookworm AS builder
USER root

WORKDIR /build

# Copy dependency files first (cache-friendly)
COPY go.mod go.sum ./
RUN go mod download

# Copy source code
COPY . .

# Build the binary with optimizations
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags="-w -s" \
    -o ffprobe_blackbox_exporter \
    ./cmd/ffprobe_blackbox_exporter

# ---- Runtime Stage ----
FROM ubuntu:24.04 AS runtime
USER root

# Install minimal runtime dependencies + download static ffmpeg 7.x
# Using static builds ensures we get ffprobe 7.0+ which properly calculates avg_frame_rate
RUN apt-get update && \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        xz-utils \
    && rm -rf /var/lib/apt/lists/* \
    && curl -L https://johnvansickle.com/ffmpeg/releases/ffmpeg-release-amd64-static.tar.xz -o /tmp/ffmpeg.tar.xz \
    && tar -xf /tmp/ffmpeg.tar.xz -C /tmp \
    && mv /tmp/ffmpeg-*-amd64-static/ffprobe /usr/local/bin/ffprobe \
    && chmod +x /usr/local/bin/ffprobe \
    && rm -rf /tmp/ffmpeg* \
    && apt-get purge -y xz-utils \
    && apt-get autoremove -y

# Create emilia user with UID 1000
RUN userdel -r $(getent passwd 1000 | cut -d: -f1) 2>/dev/null || true && \
    groupadd -r emilia && \
    useradd -r -g emilia -u 1000 -m -d /home/emilia emilia && \
    mkdir -p /etc/ffprobe_blackbox_exporter && \
    chown -R emilia:emilia /home/emilia /etc/ffprobe_blackbox_exporter

# Copy binary from builder
COPY --from=builder /build/ffprobe_blackbox_exporter /usr/local/bin/ffprobe_blackbox_exporter

# Copy default config
COPY --chown=emilia:emilia config.yaml /etc/ffprobe_blackbox_exporter/config.yaml

USER emilia
WORKDIR /home/emilia

# Environment setup
ENV FFPROBE_CONFIG_PATH=/etc/ffprobe_blackbox_exporter/config.yaml \
    FFPROBE_LOG_LEVEL=info

# Health check
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD curl -f http://localhost:9117/health || exit 1

# Expose default port (registered for ffprobe_blackbox_exporter)
EXPOSE 9117

# Signal handling for graceful shutdown
STOPSIGNAL SIGTERM

# Default command
CMD ["ffprobe_blackbox_exporter", "--config.file=/etc/ffprobe_blackbox_exporter/config.yaml"]
