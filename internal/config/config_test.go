package config

import (
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != "8080" {
		t.Errorf("Port = %q, want 8080", cfg.Port)
	}
	if cfg.WorkerCount != 10 {
		t.Errorf("WorkerCount = %d, want 10", cfg.WorkerCount)
	}
	if cfg.HistorySize != 100 {
		t.Errorf("HistorySize = %d, want 100", cfg.HistorySize)
	}
	if cfg.MaxTargets != 10_000 {
		t.Errorf("MaxTargets = %d, want 10000", cfg.MaxTargets)
	}
	if cfg.AllowInternalTargets {
		t.Errorf("AllowInternalTargets = true, want false (secure default)")
	}
	if cfg.SchedulerTick != time.Second {
		t.Errorf("SchedulerTick = %s, want 1s", cfg.SchedulerTick)
	}
	if cfg.DefaultInterval != 30*time.Second {
		t.Errorf("DefaultInterval = %s, want 30s", cfg.DefaultInterval)
	}
	if cfg.DefaultTimeout != 5*time.Second {
		t.Errorf("DefaultTimeout = %s, want 5s", cfg.DefaultTimeout)
	}
}

func TestLoadOverrides(t *testing.T) {
	t.Setenv("PORT", "9090")
	t.Setenv("WORKER_COUNT", "4")
	t.Setenv("HISTORY_SIZE", "50")
	t.Setenv("MAX_TARGETS", "500")
	t.Setenv("SCHEDULER_TICK", "250ms")
	t.Setenv("DEFAULT_INTERVAL", "10s")
	t.Setenv("DEFAULT_TIMEOUT", "2s")
	t.Setenv("ALLOW_INTERNAL_TARGETS", "true")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != "9090" {
		t.Errorf("Port = %q, want 9090", cfg.Port)
	}
	if cfg.WorkerCount != 4 {
		t.Errorf("WorkerCount = %d, want 4", cfg.WorkerCount)
	}
	if cfg.HistorySize != 50 {
		t.Errorf("HistorySize = %d, want 50", cfg.HistorySize)
	}
	if cfg.MaxTargets != 500 {
		t.Errorf("MaxTargets = %d, want 500", cfg.MaxTargets)
	}
	if !cfg.AllowInternalTargets {
		t.Errorf("AllowInternalTargets = false, want true")
	}
	if cfg.SchedulerTick != 250*time.Millisecond {
		t.Errorf("SchedulerTick = %s, want 250ms", cfg.SchedulerTick)
	}
	if cfg.DefaultInterval != 10*time.Second {
		t.Errorf("DefaultInterval = %s, want 10s", cfg.DefaultInterval)
	}
	if cfg.DefaultTimeout != 2*time.Second {
		t.Errorf("DefaultTimeout = %s, want 2s", cfg.DefaultTimeout)
	}
}

func TestLoadInvalid(t *testing.T) {
	cases := map[string]map[string]string{
		"bad int":           {"WORKER_COUNT": "lots"},
		"bad duration":      {"SCHEDULER_TICK": "soon"},
		"bad bool":          {"ALLOW_INTERNAL_TARGETS": "yesplease"},
		"zero workers":      {"WORKER_COUNT": "0"},
		"too many workers":  {"WORKER_COUNT": "100000"},
		"zero history":      {"HISTORY_SIZE": "0"},
		"huge history":      {"HISTORY_SIZE": "100000000"},
		"zero max targets":  {"MAX_TARGETS": "0"},
		"zero interval":     {"DEFAULT_INTERVAL": "0s"},
		"zero timeout":      {"DEFAULT_TIMEOUT": "0s"},
		"interval < floor":  {"DEFAULT_INTERVAL": "1s"},
		"timeout > ceiling": {"DEFAULT_TIMEOUT": "400s"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			for k, v := range env {
				t.Setenv(k, v)
			}
			if _, err := Load(); err == nil {
				t.Fatalf("Load: expected error, got nil")
			}
		})
	}
}
