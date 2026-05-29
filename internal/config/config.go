package config

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/souzavinny/pulse/internal/monitor"
)

// Upper bounds guard against pathological env values that would exhaust memory
// or goroutines.
const (
	maxWorkerCount = 1024
	maxHistorySize = 100_000
)

// Config holds runtime settings loaded from the environment. All fields have
// defaults, so an empty environment yields a usable configuration.
type Config struct {
	Port            string
	WorkerCount     int
	HistorySize     int
	MaxTargets      int
	SchedulerTick   time.Duration
	DefaultInterval time.Duration
	DefaultTimeout  time.Duration
	// AllowInternalTargets permits checking loopback/private/link-local
	// addresses. Off by default to prevent SSRF against internal services.
	AllowInternalTargets bool
}

// Load reads configuration from the environment, applying defaults for unset
// values. A value that is set but malformed is reported as an error rather than
// silently falling back to the default.
func Load() (Config, error) {
	cfg := Config{Port: getenvString("PORT", "8080")}

	var err error
	if cfg.WorkerCount, err = getenvInt("WORKER_COUNT", 10); err != nil {
		return Config{}, err
	}
	if cfg.HistorySize, err = getenvInt("HISTORY_SIZE", 100); err != nil {
		return Config{}, err
	}
	if cfg.MaxTargets, err = getenvInt("MAX_TARGETS", 10_000); err != nil {
		return Config{}, err
	}
	if cfg.SchedulerTick, err = getenvDuration("SCHEDULER_TICK", time.Second); err != nil {
		return Config{}, err
	}
	if cfg.DefaultInterval, err = getenvDuration("DEFAULT_INTERVAL", 30*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.DefaultTimeout, err = getenvDuration("DEFAULT_TIMEOUT", 5*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.AllowInternalTargets, err = getenvBool("ALLOW_INTERNAL_TARGETS", false); err != nil {
		return Config{}, err
	}

	if cfg.WorkerCount <= 0 || cfg.WorkerCount > maxWorkerCount {
		return Config{}, fmt.Errorf("WORKER_COUNT must be in 1..%d, got %d", maxWorkerCount, cfg.WorkerCount)
	}
	if cfg.HistorySize <= 0 || cfg.HistorySize > maxHistorySize {
		return Config{}, fmt.Errorf("HISTORY_SIZE must be in 1..%d, got %d", maxHistorySize, cfg.HistorySize)
	}
	if cfg.MaxTargets <= 0 {
		return Config{}, fmt.Errorf("MAX_TARGETS must be > 0, got %d", cfg.MaxTargets)
	}
	if cfg.SchedulerTick <= 0 {
		return Config{}, fmt.Errorf("SCHEDULER_TICK must be > 0, got %s", cfg.SchedulerTick)
	}
	// The default interval/timeout fill in for omitted per-target values, so they
	// must satisfy the same bounds Target.Validate enforces — otherwise every
	// default-valued target would be rejected at creation.
	if min := monitor.MinIntervalSeconds * time.Second; cfg.DefaultInterval < min {
		return Config{}, fmt.Errorf("DEFAULT_INTERVAL must be >= %s, got %s", min, cfg.DefaultInterval)
	}
	if max := monitor.MaxTimeoutSeconds * time.Second; cfg.DefaultTimeout <= 0 || cfg.DefaultTimeout > max {
		return Config{}, fmt.Errorf("DEFAULT_TIMEOUT must be in 1s..%s, got %s", max, cfg.DefaultTimeout)
	}
	return cfg, nil
}

func getenvString(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

func getenvInt(key string, fallback int) (int, error) {
	v, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid integer %q: %w", key, v, err)
	}
	return n, nil
}

func getenvDuration(key string, fallback time.Duration) (time.Duration, error) {
	v, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid duration %q: %w", key, v, err)
	}
	return d, nil
}

func getenvBool(key string, fallback bool) (bool, error) {
	v, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s: invalid bool %q: %w", key, v, err)
	}
	return b, nil
}
