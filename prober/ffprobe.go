// Copyright 2024 Emilia Vision
// Licensed under the Apache License, Version 2.0

package prober

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/EmiliaVision/ffprobe_blackbox_exporter/config"
)

// FFprobeOutput represents the JSON output from ffprobe
type FFprobeOutput struct {
	Streams []FFprobeStream `json:"streams"`
	Format  FFprobeFormat   `json:"format"`
}

// FFprobeStream represents a stream in the ffprobe output
type FFprobeStream struct {
	Index         int    `json:"index"`
	CodecName     string `json:"codec_name"`
	CodecLongName string `json:"codec_long_name"`
	CodecType     string `json:"codec_type"` // "video" or "audio"
	Profile       string `json:"profile"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	PixFmt        string `json:"pix_fmt,omitempty"`
	RFrameRate    string `json:"r_frame_rate"`
	AvgFrameRate  string `json:"avg_frame_rate"`
	BitRate       string `json:"bit_rate"`
	SampleRate    string `json:"sample_rate,omitempty"`
	Channels      int    `json:"channels,omitempty"`
	ChannelLayout string `json:"channel_layout,omitempty"`
}

// FFprobeFormat represents the format section of ffprobe output
type FFprobeFormat struct {
	FormatName     string `json:"format_name"`
	FormatLongName string `json:"format_long_name"`
	Duration       string `json:"duration"`
	BitRate        string `json:"bit_rate"`
	ProbeScore     int    `json:"probe_score"`
	NbStreams      int    `json:"nb_streams"`
}

// ProbeResult holds the parsed results of an ffprobe execution
type ProbeResult struct {
	Success  bool
	Duration time.Duration
	Error    string
	Output   *FFprobeOutput
}

// ProbeFFprobe executes ffprobe against the target and registers metrics
func ProbeFFprobe(ctx context.Context, target string, module config.Module, rtspCfg config.RTSPConfig, ffprobePath string, registry *prometheus.Registry, logger *slog.Logger) bool {
	// Build the stream URL
	streamURL := buildStreamURL(target, rtspCfg)

	// Build ffprobe arguments
	args := buildFFprobeArgs(module, streamURL)

	logger.Debug("Executing ffprobe", "path", ffprobePath, "target", target)

	// Execute ffprobe
	start := time.Now()
	cmd := exec.CommandContext(ctx, ffprobePath, args...)
	output, err := cmd.Output()
	duration := time.Since(start)

	// Register duration metric
	probeDurationGauge := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_duration_seconds",
		Help: "Total probe duration in seconds",
	})
	probeDurationGauge.Set(duration.Seconds())
	registry.MustRegister(probeDurationGauge)

	if err != nil {
		logger.Error("ffprobe execution failed", "error", err, "duration", duration)
		registerFailureMetrics(registry)
		return false
	}

	// Parse JSON output
	var ffprobeOutput FFprobeOutput
	if err := json.Unmarshal(output, &ffprobeOutput); err != nil {
		logger.Error("Failed to parse ffprobe output", "error", err)
		registerFailureMetrics(registry)
		return false
	}

	// Register success metrics
	registerSuccessMetrics(registry, &ffprobeOutput, target, logger)

	// Run quality analysis if enabled
	if module.FFprobe.QualityAnalysis {
		logger.Debug("Running quality analysis")
		qualityMetrics, err := AnalyzeQuality(ctx, streamURL, module, ffprobePath, logger)
		if err != nil {
			logger.Warn("Quality analysis failed", "error", err)
		} else {
			RegisterQualityMetrics(registry, qualityMetrics)
		}
	}

	return true
}

// buildStreamURL constructs the full stream URL from target and RTSP config
func buildStreamURL(target string, rtspCfg config.RTSPConfig) string {
	// If target is already a full URL, use it directly
	if strings.HasPrefix(target, "rtsp://") || strings.HasPrefix(target, "rtsps://") ||
		strings.HasPrefix(target, "rtmp://") || strings.HasPrefix(target, "http://") ||
		strings.HasPrefix(target, "https://") {
		return target
	}

	// Build URL from RTSP config
	if !rtspCfg.Enabled {
		return target
	}

	var userInfo string
	if rtspCfg.User != "" {
		userInfo = url.UserPassword(rtspCfg.User, rtspCfg.Password).String() + "@"
	}

	return fmt.Sprintf("%s://%s%s:%d/%s",
		rtspCfg.Scheme,
		userInfo,
		rtspCfg.Host,
		rtspCfg.Port,
		strings.TrimPrefix(target, "/"),
	)
}

// buildFFprobeArgs constructs the ffprobe command arguments
func buildFFprobeArgs(module config.Module, streamURL string) []string {
	args := []string{
		"-v", "error",
		"-print_format", "json",
		"-show_streams",
		"-show_format",
	}

	// Add RTSP transport if applicable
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

	// Add timeout (convert to microseconds for ffprobe)
	if module.Timeout > 0 {
		timeoutMicro := int64(module.Timeout.Seconds() * 1000000)
		args = append(args, "-timeout", strconv.FormatInt(timeoutMicro, 10))
	}

	// Add target URL
	args = append(args, streamURL)

	return args
}

// registerFailureMetrics registers metrics for a failed probe
func registerFailureMetrics(registry *prometheus.Registry) {
	videoPresent := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_video_present",
		Help: "Whether video stream is present",
	})
	videoPresent.Set(0)
	registry.MustRegister(videoPresent)

	audioPresent := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_audio_present",
		Help: "Whether audio stream is present",
	})
	audioPresent.Set(0)
	registry.MustRegister(audioPresent)
}

// registerSuccessMetrics registers metrics for a successful probe
func registerSuccessMetrics(registry *prometheus.Registry, output *FFprobeOutput, target string, logger *slog.Logger) {
	var hasVideo, hasAudio bool

	for _, stream := range output.Streams {
		switch stream.CodecType {
		case "video":
			hasVideo = true
			registerVideoMetrics(registry, &stream, logger)
		case "audio":
			hasAudio = true
			registerAudioMetrics(registry, &stream, logger)
		}
	}

	// Video present metric
	videoPresent := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_video_present",
		Help: "Whether video stream is present",
	})
	if hasVideo {
		videoPresent.Set(1)
	} else {
		videoPresent.Set(0)
	}
	registry.MustRegister(videoPresent)

	// Audio present metric
	audioPresent := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_audio_present",
		Help: "Whether audio stream is present",
	})
	if hasAudio {
		audioPresent.Set(1)
	} else {
		audioPresent.Set(0)
	}
	registry.MustRegister(audioPresent)

	// Format metrics
	registerFormatMetrics(registry, &output.Format)
}

// registerVideoMetrics registers video stream metrics
func registerVideoMetrics(registry *prometheus.Registry, stream *FFprobeStream, logger *slog.Logger) {
	// Width
	videoWidth := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_video_width",
		Help: "Video width in pixels",
	})
	videoWidth.Set(float64(stream.Width))
	registry.MustRegister(videoWidth)

	// Height
	videoHeight := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_video_height",
		Help: "Video height in pixels",
	})
	videoHeight.Set(float64(stream.Height))
	registry.MustRegister(videoHeight)

	// FPS (prefer avg_frame_rate, fallback to r_frame_rate)
	fps := parseFrameRate(stream.AvgFrameRate)
	logger.Debug("Frame rates", "avg_frame_rate", stream.AvgFrameRate, "r_frame_rate", stream.RFrameRate, "parsed_fps", fps)
	if fps == 0 {
		fps = parseFrameRate(stream.RFrameRate)
		logger.Debug("Using r_frame_rate fallback", "fps", fps)
	}
	videoFPS := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_video_fps",
		Help: "Video frames per second",
	})
	videoFPS.Set(fps)
	registry.MustRegister(videoFPS)

	// Bitrate
	if stream.BitRate != "" {
		bitrate, err := strconv.ParseFloat(stream.BitRate, 64)
		if err == nil {
			videoBitrate := prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "ffprobe_video_bitrate_bps",
				Help: "Video bitrate in bits per second",
			})
			videoBitrate.Set(bitrate)
			registry.MustRegister(videoBitrate)
		}
	}

	// Codec info (as labels)
	codecInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ffprobe_video_codec_info",
		Help: "Video codec information",
	}, []string{"codec", "profile"})
	codecInfo.WithLabelValues(stream.CodecName, stream.Profile).Set(1)
	registry.MustRegister(codecInfo)

	logger.Debug("Video stream found",
		"width", stream.Width,
		"height", stream.Height,
		"fps", fps,
		"codec", stream.CodecName,
	)
}

// registerAudioMetrics registers audio stream metrics
func registerAudioMetrics(registry *prometheus.Registry, stream *FFprobeStream, logger *slog.Logger) {
	// Sample rate
	if stream.SampleRate != "" {
		sampleRate, err := strconv.ParseFloat(stream.SampleRate, 64)
		if err == nil {
			audioSampleRate := prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "ffprobe_audio_sample_rate_hz",
				Help: "Audio sample rate in Hz",
			})
			audioSampleRate.Set(sampleRate)
			registry.MustRegister(audioSampleRate)
		}
	}

	// Channels
	audioChannels := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_audio_channels",
		Help: "Number of audio channels",
	})
	audioChannels.Set(float64(stream.Channels))
	registry.MustRegister(audioChannels)

	// Bitrate
	if stream.BitRate != "" {
		bitrate, err := strconv.ParseFloat(stream.BitRate, 64)
		if err == nil {
			audioBitrate := prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "ffprobe_audio_bitrate_bps",
				Help: "Audio bitrate in bits per second",
			})
			audioBitrate.Set(bitrate)
			registry.MustRegister(audioBitrate)
		}
	}

	// Codec info
	codecInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ffprobe_audio_codec_info",
		Help: "Audio codec information",
	}, []string{"codec"})
	codecInfo.WithLabelValues(stream.CodecName).Set(1)
	registry.MustRegister(codecInfo)

	logger.Debug("Audio stream found",
		"sample_rate", stream.SampleRate,
		"channels", stream.Channels,
		"codec", stream.CodecName,
	)
}

// registerFormatMetrics registers format-level metrics
func registerFormatMetrics(registry *prometheus.Registry, format *FFprobeFormat) {
	// Probe score
	probeScore := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_probe_score",
		Help: "ffprobe confidence score (0-100)",
	})
	probeScore.Set(float64(format.ProbeScore))
	registry.MustRegister(probeScore)

	// Stream count
	streamCount := prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "ffprobe_stream_count",
		Help: "Total number of streams",
	})
	streamCount.Set(float64(format.NbStreams))
	registry.MustRegister(streamCount)

	// Format info
	formatInfo := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "ffprobe_format_info",
		Help: "Format information",
	}, []string{"format"})
	formatInfo.WithLabelValues(format.FormatName).Set(1)
	registry.MustRegister(formatInfo)
}

// parseFrameRate parses frame rate from ffprobe format (e.g., "25/1")
func parseFrameRate(frameRate string) float64 {
	parts := strings.Split(frameRate, "/")
	if len(parts) != 2 {
		return 0
	}

	num, err1 := strconv.ParseFloat(parts[0], 64)
	den, err2 := strconv.ParseFloat(parts[1], 64)

	if err1 != nil || err2 != nil || den == 0 {
		return 0
	}

	return num / den
}
