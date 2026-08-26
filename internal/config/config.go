// Package config loads runtime settings from the environment. Nothing in this
// package embeds credentials; the process refuses to start when a required value
// is missing or out of range.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

// EnvPrefix is the shared prefix of every runtime variable.
const EnvPrefix = "FOODLAB_"

// Config is the fully validated runtime configuration.
type Config struct {
	Environment      string
	HTTPAddr         string
	DatabasePath     string
	LogLevel         string
	SessionTTL       time.Duration
	ReadTimeout      time.Duration
	WriteTimeout     time.Duration
	ShutdownTimeout  time.Duration
	WorkerInterval   time.Duration
	WorkerBatchSize  int
	WorkerMaxRetries int
	WorkerLeaseTTL   time.Duration
	BootstrapEnabled bool
	// BootstrapPassword is optional. When it is empty the bootstrap generates a
	// random password for the seeded accounts and logs it once, so no credential
	// is ever committed to the repository or to an image layer.
	BootstrapPassword string
}

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads configuration from an arbitrary lookup function so tests can
// exercise validation without mutating the process environment.
func LoadFrom(lookup func(string) (string, bool)) (Config, error) {
	cfg := Config{
		Environment:      stringValue(lookup, "ENV", "development"),
		HTTPAddr:         stringValue(lookup, "HTTP_ADDR", ":8080"),
		DatabasePath:     stringValue(lookup, "DB_PATH", "data/foodlab.sqlite"),
		LogLevel:         strings.ToLower(stringValue(lookup, "LOG_LEVEL", "info")),
		BootstrapEnabled: boolValue(lookup, "BOOTSTRAP_REFERENCE_DATA", true),
		// An empty value is valid: the bootstrap then generates a random password.
		BootstrapPassword: stringValue(lookup, "BOOTSTRAP_PASSWORD", ""),
	}

	var err error
	if cfg.SessionTTL, err = durationValue(lookup, "SESSION_TTL", 12*time.Hour); err != nil {
		return Config{}, err
	}
	if cfg.ReadTimeout, err = durationValue(lookup, "HTTP_READ_TIMEOUT", 15*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.WriteTimeout, err = durationValue(lookup, "HTTP_WRITE_TIMEOUT", 20*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.ShutdownTimeout, err = durationValue(lookup, "SHUTDOWN_TIMEOUT", 20*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.WorkerInterval, err = durationValue(lookup, "WORKER_INTERVAL", 2*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.WorkerLeaseTTL, err = durationValue(lookup, "WORKER_LEASE_TTL", 30*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.WorkerBatchSize, err = intValue(lookup, "WORKER_BATCH_SIZE", 8); err != nil {
		return Config{}, err
	}
	if cfg.WorkerMaxRetries, err = intValue(lookup, "WORKER_MAX_RETRIES", 3); err != nil {
		return Config{}, err
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate rejects configurations that cannot serve traffic safely.
func (c Config) Validate() error {
	if strings.TrimSpace(c.HTTPAddr) == "" {
		return apperr.New(apperr.CodeInvalidArgument, EnvPrefix+"HTTP_ADDR must not be empty")
	}
	if strings.TrimSpace(c.DatabasePath) == "" {
		return apperr.New(apperr.CodeInvalidArgument, EnvPrefix+"DB_PATH must not be empty")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return apperr.Newf(apperr.CodeInvalidArgument, "%sLOG_LEVEL %q is not supported", EnvPrefix, c.LogLevel)
	}
	if c.SessionTTL < time.Minute {
		return apperr.New(apperr.CodeInvalidArgument, EnvPrefix+"SESSION_TTL must be at least one minute")
	}
	if c.WorkerInterval < 10*time.Millisecond {
		return apperr.New(apperr.CodeInvalidArgument, EnvPrefix+"WORKER_INTERVAL must be at least 10ms")
	}
	if c.WorkerLeaseTTL <= c.WorkerInterval {
		return apperr.New(apperr.CodeInvalidArgument, EnvPrefix+"WORKER_LEASE_TTL must exceed the worker interval")
	}
	if c.WorkerBatchSize <= 0 {
		return apperr.New(apperr.CodeInvalidArgument, EnvPrefix+"WORKER_BATCH_SIZE must be positive")
	}
	if c.WorkerMaxRetries < 1 {
		return apperr.New(apperr.CodeInvalidArgument, EnvPrefix+"WORKER_MAX_RETRIES must be at least 1")
	}
	if c.ShutdownTimeout < time.Second {
		return apperr.New(apperr.CodeInvalidArgument, EnvPrefix+"SHUTDOWN_TIMEOUT must be at least one second")
	}
	return nil
}

func stringValue(lookup func(string) (string, bool), key, fallback string) string {
	if raw, ok := lookup(EnvPrefix + key); ok && strings.TrimSpace(raw) != "" {
		return strings.TrimSpace(raw)
	}
	return fallback
}

func boolValue(lookup func(string) (string, bool), key string, fallback bool) bool {
	raw, ok := lookup(EnvPrefix + key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return parsed
}

func intValue(lookup func(string) (string, bool), key string, fallback int) (int, error) {
	raw, ok := lookup(EnvPrefix + key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeInvalidArgument, fmt.Sprintf("%s%s must be an integer", EnvPrefix, key), err)
	}
	return parsed, nil
}

func durationValue(lookup func(string) (string, bool), key string, fallback time.Duration) (time.Duration, error) {
	raw, ok := lookup(EnvPrefix + key)
	if !ok || strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeInvalidArgument, fmt.Sprintf("%s%s must be a duration such as 45s", EnvPrefix, key), err)
	}
	return parsed, nil
}
