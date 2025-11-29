// Copyright 2024 Emilia Vision
// Licensed under the Apache License, Version 2.0

package prober

import (
	"bufio"
	"context"
	"log/slog"
	"math"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/EmiliaVision/ffprobe_blackbox_exporter/config"
)

// QualityMetrics holds computed quality metrics from packet analysis
type QualityMetrics struct {
	PacketLossRatio float64 // Estimated packet loss (0.0 - 1.0)
	JitterMs        float64 // Average jitter in milliseconds
	MaxJitterMs     float64 // Maximum jitter in milliseconds
	RealBitrateBps  float64 // Actual bitrate from packet sizes
	GOPSize         int     // Frames between keyframes
	FrameCount      int     // Total frames analyzed
	KeyframeCount   int     // Number of keyframes
}

// PacketInfo holds parsed packet data
type PacketInfo struct {
	PTS      int64
	DTS      int64
	Size     int64
	Duration int64
	IsKey    bool
}

// AnalyzeQuality runs ffprobe with -show_packets and computes quality metrics
func AnalyzeQuality(ctx context.Context, streamURL string, module config.Module, ffprobePath string, logger *slog.Logger) (*QualityMetrics, error) {
	args := buildQualityArgs(module, streamURL)

	logger.Debug("Running quality analysis", "args", args)

	cmd := exec.CommandContext(ctx, ffprobePath, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	// Parse packets from CSV output
	packets := make([]PacketInfo, 0, 200)
	scanner := bufio.NewScanner(stdout)

	for scanner.Scan() {
		line := scanner.Text()
		pkt, ok := parsePacketLine(line)
		if ok {
			packets = append(packets, pkt)
		}
	}

	// Wait for command to finish (ignore error as we may have enough data)
	cmd.Wait()

	if len(packets) < 2 {
		logger.Warn("Not enough packets for quality analysis", "count", len(packets))
		return nil, nil
	}

	metrics := computeQualityMetrics(packets, logger)
	return metrics, nil
}

// buildQualityArgs constructs ffprobe arguments for packet analysis
func buildQualityArgs(module config.Module, streamURL string) []string {
	args := []string{
		"-v", "error",
		"-select_streams", "v:0",
		"-show_packets",
		"-show_entries", "packet=pts,dts,duration,size,flags",
		"-of", "csv=p=0",
	}

	// Add RTSP transport if applicable
	if strings.HasPrefix(streamURL, "rtsp") {
		args = append(args, "-rtsp_transport", module.FFprobe.Transport)
	}

	// Use shorter analysis for quality check
	args = append(args, "-analyzeduration", "3000000") // 3 seconds
	args = append(args, "-probesize", "1000000")       // 1MB

	// Add timeout
	if module.Timeout > 0 {
		timeoutMicro := int64(module.Timeout.Seconds() * 1000000)
		args = append(args, "-timeout", strconv.FormatInt(timeoutMicro, 10))
	}

	args = append(args, streamURL)
	return args
}

// parsePacketLine parses a CSV line from ffprobe -show_packets output
// Format: pts,dts,duration,size,flags
func parsePacketLine(line string) (PacketInfo, bool) {
	parts := strings.Split(line, ",")
	if len(parts) < 5 {
		return PacketInfo{}, false
	}

	var pkt PacketInfo

	// Parse PTS (may be "N/A")
	if parts[0] != "N/A" {
		pts, err := strconv.ParseInt(parts[0], 10, 64)
		if err == nil {
			pkt.PTS = pts
		}
	}

	// Parse DTS
	if parts[1] != "N/A" {
		dts, err := strconv.ParseInt(parts[1], 10, 64)
		if err == nil {
			pkt.DTS = dts
		}
	}

	// Parse duration
	if parts[2] != "N/A" {
		dur, err := strconv.ParseInt(parts[2], 10, 64)
		if err == nil {
			pkt.Duration = dur
		}
	}

	// Parse size
	size, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil {
		return PacketInfo{}, false
	}
	pkt.Size = size

	// Parse flags (K = keyframe)
	pkt.IsKey = strings.Contains(parts[4], "K")

	return pkt, true
}

// computeQualityMetrics calculates quality metrics from packet data
func computeQualityMetrics(packets []PacketInfo, logger *slog.Logger) *QualityMetrics {
	metrics := &QualityMetrics{
		FrameCount: len(packets),
	}

	// Filter packets with valid PTS
	validPackets := make([]PacketInfo, 0, len(packets))
	for _, p := range packets {
		if p.PTS > 0 {
			validPackets = append(validPackets, p)
		}
	}

	if len(validPackets) < 2 {
		return metrics
	}

	// Calculate PTS deltas
	deltas := make([]int64, 0, len(validPackets)-1)
	for i := 1; i < len(validPackets); i++ {
		delta := validPackets[i].PTS - validPackets[i-1].PTS
		if delta > 0 {
			deltas = append(deltas, delta)
		}
	}

	if len(deltas) == 0 {
		return metrics
	}

	// Calculate median delta (robust to outliers)
	sortedDeltas := make([]int64, len(deltas))
	copy(sortedDeltas, deltas)
	sort.Slice(sortedDeltas, func(i, j int) bool { return sortedDeltas[i] < sortedDeltas[j] })
	medianDelta := sortedDeltas[len(sortedDeltas)/2]

	if medianDelta == 0 {
		medianDelta = 1800 // Default to ~50fps assumption
	}

	// Gap threshold: 2x median (allows for some variance)
	gapThreshold := medianDelta * 2

	// Count gaps (potential packet loss)
	estimatedLost := 0
	normalDeltas := make([]int64, 0, len(deltas))

	for _, delta := range deltas {
		if delta > gapThreshold {
			// Estimate missing frames
			missing := int(delta/medianDelta) - 1
			if missing > 0 {
				estimatedLost += missing
			}
		} else {
			normalDeltas = append(normalDeltas, delta)
		}
	}

	// Calculate packet loss ratio
	totalExpected := len(validPackets) + estimatedLost
	if totalExpected > 0 {
		metrics.PacketLossRatio = float64(estimatedLost) / float64(totalExpected)
	}

	// Calculate jitter from normal deltas
	if len(normalDeltas) > 0 {
		// Expected delta from actual normal traffic
		var sumNormal int64
		for _, d := range normalDeltas {
			sumNormal += d
		}
		expectedDelta := float64(sumNormal) / float64(len(normalDeltas))

		// Jitter = average deviation from expected
		var sumJitter float64
		var maxJitter float64
		for _, d := range normalDeltas {
			jitter := math.Abs(float64(d) - expectedDelta)
			sumJitter += jitter
			if jitter > maxJitter {
				maxJitter = jitter
			}
		}
		avgJitter := sumJitter / float64(len(normalDeltas))

		// Convert to milliseconds (assuming 90kHz timebase)
		metrics.JitterMs = avgJitter * 1000.0 / 90000.0
		metrics.MaxJitterMs = maxJitter * 1000.0 / 90000.0
	}

	// Calculate real bitrate
	var totalBytes int64
	for _, p := range validPackets {
		totalBytes += p.Size
	}
	durationTicks := validPackets[len(validPackets)-1].PTS - validPackets[0].PTS
	if durationTicks > 0 {
		durationSec := float64(durationTicks) / 90000.0
		metrics.RealBitrateBps = float64(totalBytes*8) / durationSec
	}

	// Count keyframes and calculate GOP size
	keyframeIndices := make([]int, 0)
	for i, p := range packets {
		if p.IsKey {
			keyframeIndices = append(keyframeIndices, i)
			metrics.KeyframeCount++
		}
	}

	// GOP size = average frames between keyframes
	if len(keyframeIndices) >= 2 {
		var totalGOP int
		for i := 1; i < len(keyframeIndices); i++ {
			totalGOP += keyframeIndices[i] - keyframeIndices[i-1]
		}
		metrics.GOPSize = totalGOP / (len(keyframeIndices) - 1)
	}

	logger.Debug("Quality metrics computed",
		"frames", metrics.FrameCount,
		"packet_loss", metrics.PacketLossRatio,
		"jitter_ms", metrics.JitterMs,
		"bitrate_bps", metrics.RealBitrateBps,
		"gop_size", metrics.GOPSize,
	)

	return metrics
}

// RegisterQualityMetrics registers quality metrics to the Prometheus registry
func RegisterQualityMetrics(registry *prometheus.Registry, metrics *QualityMetrics) {
	if metrics == nil {
		return
	}

	// Packet loss ratio (0.0 - 1.0)
	packetLoss := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_estimated_packet_loss_ratio",
		Help: "Estimated packet loss ratio based on PTS gaps (0.0 = no loss, 1.0 = 100% loss)",
	})
	packetLoss.Set(metrics.PacketLossRatio)
	registry.MustRegister(packetLoss)

	// Jitter
	jitter := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_jitter_ms",
		Help: "Average frame timing jitter in milliseconds",
	})
	jitter.Set(metrics.JitterMs)
	registry.MustRegister(jitter)

	maxJitter := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_max_jitter_ms",
		Help: "Maximum frame timing jitter in milliseconds",
	})
	maxJitter.Set(metrics.MaxJitterMs)
	registry.MustRegister(maxJitter)

	// Real bitrate
	bitrate := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_real_bitrate_bps",
		Help: "Actual bitrate calculated from packet sizes",
	})
	bitrate.Set(metrics.RealBitrateBps)
	registry.MustRegister(bitrate)

	// GOP size
	gopSize := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_gop_size",
		Help: "Average frames between keyframes (GOP size)",
	})
	gopSize.Set(float64(metrics.GOPSize))
	registry.MustRegister(gopSize)

	// Analyzed frame count
	frameCount := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_quality_frames_analyzed",
		Help: "Number of frames analyzed for quality metrics",
	})
	frameCount.Set(float64(metrics.FrameCount))
	registry.MustRegister(frameCount)
}
