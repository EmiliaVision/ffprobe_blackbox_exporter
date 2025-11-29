// Copyright 2024 Emilia Vision
// Licensed under the Apache License, Version 2.0

package config

import (
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"gopkg.in/yaml.v3"
)

var (
	// DefaultModule sets default configuration for the Module
	DefaultModule = Module{
		Timeout: 10 * time.Second,
		FFprobe: DefaultFFprobeProbe,
	}

	// DefaultFFprobeProbe sets default values for FFprobeProbe
	DefaultFFprobeProbe = FFprobeProbe{
		Transport:       "tcp",
		AnalyzeDuration: "5000000",  // 5 seconds in microseconds
		ProbeSize:       "5000000",  // 5MB
	}
)

// Config is the top-level configuration
type Config struct {
	Server   ServerConfig          `yaml:"server,omitempty"`
	Defaults DefaultsConfig        `yaml:"defaults,omitempty"`
	RTSP     RTSPConfig            `yaml:"rtsp,omitempty"`
	Modules  map[string]Module     `yaml:"modules"`
}

// ServerConfig holds HTTP server configuration
type ServerConfig struct {
	ListenAddress string        `yaml:"listen_address,omitempty"`
	ReadTimeout   time.Duration `yaml:"read_timeout,omitempty"`
	WriteTimeout  time.Duration `yaml:"write_timeout,omitempty"`
}

// DefaultsConfig holds default settings for probes
type DefaultsConfig struct {
	Timeout     time.Duration `yaml:"timeout,omitempty"`
	FFprobePath string        `yaml:"ffprobe_path,omitempty"`
}

// RTSPConfig holds RTSP URL construction settings
type RTSPConfig struct {
	Enabled  bool   `yaml:"enabled,omitempty"`
	Scheme   string `yaml:"scheme,omitempty"`
	Host     string `yaml:"host,omitempty"`
	Port     int    `yaml:"port,omitempty"`
	User     string `yaml:"-"` // From environment
	Password string `yaml:"-"` // From environment
}

// Module defines a probe module
type Module struct {
	Prober  string        `yaml:"prober,omitempty"`
	Timeout time.Duration `yaml:"timeout,omitempty"`
	FFprobe FFprobeProbe  `yaml:"ffprobe,omitempty"`
}

// FFprobeProbe holds ffprobe-specific configuration
type FFprobeProbe struct {
	Transport       string `yaml:"transport,omitempty"`        // tcp or udp for RTSP
	AnalyzeDuration string `yaml:"analyzeduration,omitempty"`  // microseconds
	ProbeSize       string `yaml:"probesize,omitempty"`        // bytes
	QualityAnalysis bool   `yaml:"quality_analysis,omitempty"` // Enable packet-level analysis for jitter/packet loss
}

// SafeConfig wraps Config with thread-safe access
type SafeConfig struct {
	sync.RWMutex
	C                   *Config
	configReloadSuccess prometheus.Gauge
	configReloadSeconds prometheus.Gauge
}

// NewSafeConfig creates a new SafeConfig with metrics registered
func NewSafeConfig(reg prometheus.Registerer) *SafeConfig {
	configReloadSuccess := promauto.With(reg).NewGauge(prometheus.GaugeOpts{
		Namespace: "ffprobe_exporter",
		Name:      "config_last_reload_successful",
		Help:      "FFprobe exporter config loaded successfully.",
	})

	configReloadSeconds := promauto.With(reg).NewGauge(prometheus.GaugeOpts{
		Namespace: "ffprobe_exporter",
		Name:      "config_last_reload_success_timestamp_seconds",
		Help:      "Timestamp of the last successful configuration reload.",
	})

	return &SafeConfig{
		C:                   &Config{},
		configReloadSuccess: configReloadSuccess,
		configReloadSeconds: configReloadSeconds,
	}
}

// ReloadConfig loads configuration from file
func (sc *SafeConfig) ReloadConfig(confFile string, logger *slog.Logger) error {
	var c = &Config{}
	var err error

	defer func() {
		if err != nil {
			sc.configReloadSuccess.Set(0)
		} else {
			sc.configReloadSuccess.Set(1)
			sc.configReloadSeconds.SetToCurrentTime()
		}
	}()

	yamlReader, err := os.Open(confFile)
	if err != nil {
		return fmt.Errorf("error reading config file: %w", err)
	}
	defer yamlReader.Close()

	decoder := yaml.NewDecoder(yamlReader)
	decoder.KnownFields(true)

	if err = decoder.Decode(c); err != nil {
		return fmt.Errorf("error parsing config file: %w", err)
	}

	// Apply defaults
	if c.Defaults.FFprobePath == "" {
		c.Defaults.FFprobePath = "/usr/bin/ffprobe"
	}
	if c.Defaults.Timeout == 0 {
		c.Defaults.Timeout = 10 * time.Second
	}
	if c.Server.ListenAddress == "" {
		c.Server.ListenAddress = ":9117"
	}

	// Load RTSP credentials from environment
	if c.RTSP.Enabled {
		c.RTSP.User = os.Getenv("FFPROBE_RTSP_USER")
		c.RTSP.Password = os.Getenv("FFPROBE_RTSP_PASSWORD")
		if c.RTSP.Scheme == "" {
			c.RTSP.Scheme = "rtsp"
		}
		if c.RTSP.Port == 0 {
			c.RTSP.Port = 8554
		}
	}

	// Set defaults for modules
	for name, module := range c.Modules {
		if module.Timeout == 0 {
			module.Timeout = c.Defaults.Timeout
		}
		if module.Prober == "" {
			module.Prober = "ffprobe"
		}
		if module.FFprobe.Transport == "" {
			module.FFprobe.Transport = DefaultFFprobeProbe.Transport
		}
		if module.FFprobe.AnalyzeDuration == "" {
			module.FFprobe.AnalyzeDuration = DefaultFFprobeProbe.AnalyzeDuration
		}
		if module.FFprobe.ProbeSize == "" {
			module.FFprobe.ProbeSize = DefaultFFprobeProbe.ProbeSize
		}
		c.Modules[name] = module
	}

	sc.Lock()
	sc.C = c
	sc.Unlock()

	if logger != nil {
		logger.Info("Configuration loaded", "modules", len(c.Modules))
	}

	return nil
}

// UnmarshalYAML implements yaml.Unmarshaler
func (m *Module) UnmarshalYAML(unmarshal func(interface{}) error) error {
	*m = DefaultModule
	type plain Module
	return unmarshal((*plain)(m))
}

// UnmarshalYAML implements yaml.Unmarshaler
func (f *FFprobeProbe) UnmarshalYAML(unmarshal func(interface{}) error) error {
	*f = DefaultFFprobeProbe
	type plain FFprobeProbe
	return unmarshal((*plain)(f))
}
