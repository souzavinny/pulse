package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config holds runtime settings loaded from the environment. All fields have
// defaults, so an empty environment yields a usable configuration.
type Config struct {
	Port            string
	WorkerCount     int
	HistorySize     int
	SchedulerTick   time.Duration
	DefaultInterval time.Duration
	DefaultTimeout  time.Duration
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
	if cfg.SchedulerTick, err = getenvDuration("SCHEDULER_TICK", time.Second); err != nil {
		return Config{}, err
	}
	if cfg.DefaultInterval, err = getenvDuration("DEFAULT_INTERVAL", 30*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.DefaultTimeout, err = getenvDuration("DEFAULT_TIMEOUT", 5*time.Second); err != nil {
		return Config{}, err
	}

	if cfg.WorkerCount <= 0 {
		return Config{}, fmt.Errorf("WORKER_COUNT must be > 0, got %d", cfg.WorkerCount)
	}
	if cfg.HistorySize <= 0 {
		return Config{}, fmt.Errorf("HISTORY_SIZE must be > 0, got %d", cfg.HistorySize)
	}
	if cfg.SchedulerTick <= 0 {
		return Config{}, fmt.Errorf("SCHEDULER_TICK must be > 0, got %s", cfg.SchedulerTick)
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
