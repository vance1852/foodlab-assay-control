package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/config"
)

// lookupFrom builds an environment lookup over a map.
func lookupFrom(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
}

func TestDefaultsAreUsable(t *testing.T) {
	cfg, err := config.LoadFrom(lookupFrom(map[string]string{}))
	if err != nil {
		t.Fatalf("defaults must load: %v", err)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Fatalf("unexpected default address %q", cfg.HTTPAddr)
	}
	if cfg.DatabasePath != "data/foodlab.sqlite" {
		t.Fatalf("unexpected default database path %q", cfg.DatabasePath)
	}
	if cfg.LogLevel != "info" {
		t.Fatalf("unexpected default log level %q", cfg.LogLevel)
	}
	if cfg.SessionTTL != 12*time.Hour {
		t.Fatalf("unexpected default session ttl %s", cfg.SessionTTL)
	}
	if !cfg.BootstrapEnabled {
		t.Fatal("reference data must be seeded by default")
	}
	if cfg.BootstrapPassword != "" {
		t.Fatal("no bootstrap password may be baked into the defaults")
	}
	if cfg.WorkerLeaseTTL <= cfg.WorkerInterval {
		t.Fatal("the default lease must outlive one worker interval")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("the defaults must validate: %v", err)
	}
}

func TestEnvironmentOverridesAreApplied(t *testing.T) {
	cfg, err := config.LoadFrom(lookupFrom(map[string]string{
		"FOODLAB_ENV":                      "staging",
		"FOODLAB_HTTP_ADDR":                "127.0.0.1:9100",
		"FOODLAB_DB_PATH":                  " /srv/data/assay.sqlite ",
		"FOODLAB_LOG_LEVEL":                "DEBUG",
		"FOODLAB_SESSION_TTL":              "45m",
		"FOODLAB_WORKER_INTERVAL":          "500ms",
		"FOODLAB_WORKER_LEASE_TTL":         "10s",
		"FOODLAB_WORKER_BATCH_SIZE":        "16",
		"FOODLAB_WORKER_MAX_RETRIES":       "5",
		"FOODLAB_SHUTDOWN_TIMEOUT":         "30s",
		"FOODLAB_BOOTSTRAP_REFERENCE_DATA": "false",
	}))
	if err != nil {
		t.Fatalf("overrides must load: %v", err)
	}
	if cfg.Environment != "staging" || cfg.HTTPAddr != "127.0.0.1:9100" {
		t.Fatalf("unexpected environment settings: %+v", cfg)
	}
	if cfg.DatabasePath != "/srv/data/assay.sqlite" {
		t.Fatalf("values must be trimmed, got %q", cfg.DatabasePath)
	}
	if cfg.LogLevel != "debug" {
		t.Fatalf("the log level must be normalised, got %q", cfg.LogLevel)
	}
	if cfg.SessionTTL != 45*time.Minute {
		t.Fatalf("unexpected session ttl %s", cfg.SessionTTL)
	}
	if cfg.WorkerBatchSize != 16 || cfg.WorkerMaxRetries != 5 {
		t.Fatalf("unexpected worker settings: %+v", cfg)
	}
	if cfg.BootstrapEnabled {
		t.Fatal("the bootstrap must be disabled by the override")
	}
}

func TestInvalidValuesAreRejected(t *testing.T) {
	cases := map[string]map[string]string{
		"unknown log level": {"FOODLAB_LOG_LEVEL": "chatty"},
		"short session":     {"FOODLAB_SESSION_TTL": "30s"},
		"bad duration":      {"FOODLAB_SESSION_TTL": "soon"},
		"bad integer":       {"FOODLAB_WORKER_BATCH_SIZE": "many"},
		"zero batch":        {"FOODLAB_WORKER_BATCH_SIZE": "0"},
		"zero retries":      {"FOODLAB_WORKER_MAX_RETRIES": "0"},
		"tiny interval":     {"FOODLAB_WORKER_INTERVAL": "1ms"},
		"short shutdown":    {"FOODLAB_SHUTDOWN_TIMEOUT": "10ms"},
		"lease below cycle": {"FOODLAB_WORKER_LEASE_TTL": "1s", "FOODLAB_WORKER_INTERVAL": "2s"},
	}
	for name, values := range cases {
		if _, err := config.LoadFrom(lookupFrom(values)); err == nil {
			t.Fatalf("%s must be rejected", name)
		} else if apperr.CodeOf(err) != apperr.CodeInvalidArgument {
			t.Fatalf("%s must be an invalid argument, got %v", name, err)
		}
	}
}

func TestEmptyValuesAreRejectedByValidate(t *testing.T) {
	// A blank environment variable falls back to the documented default, so the
	// empty cases are exercised through Validate, which is what the runtime uses
	// when a configuration is built programmatically.
	base, err := config.LoadFrom(lookupFrom(map[string]string{}))
	if err != nil {
		t.Fatalf("load defaults: %v", err)
	}

	withoutDatabase := base
	withoutDatabase.DatabasePath = "  "
	err = withoutDatabase.Validate()
	if err == nil {
		t.Fatal("an empty database path must be rejected")
	}
	if !strings.Contains(err.Error(), "DB_PATH") {
		t.Fatalf("the error must name the variable, got %q", err.Error())
	}

	withoutAddress := base
	withoutAddress.HTTPAddr = ""
	err = withoutAddress.Validate()
	if err == nil {
		t.Fatal("an empty listen address must be rejected")
	}
	if !strings.Contains(err.Error(), "HTTP_ADDR") {
		t.Fatalf("the error must name the variable, got %q", err.Error())
	}
}

func TestBooleanFallbackOnGarbage(t *testing.T) {
	cfg, err := config.LoadFrom(lookupFrom(map[string]string{
		"FOODLAB_BOOTSTRAP_REFERENCE_DATA": "perhaps",
	}))
	if err != nil {
		t.Fatalf("a malformed boolean must fall back instead of failing: %v", err)
	}
	if !cfg.BootstrapEnabled {
		t.Fatal("the fallback must keep the documented default")
	}
}

func TestEnvironmentPrefixIsStable(t *testing.T) {
	if config.EnvPrefix != "FOODLAB_" {
		t.Fatalf("the documented prefix must not change silently, got %q", config.EnvPrefix)
	}
}
