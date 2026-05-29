package monitor

import "testing"

func TestTargetValidate(t *testing.T) {
	base := func() Target {
		return Target{
			Name:            "api",
			Type:            CheckHTTP,
			Address:         "https://example.com/health",
			IntervalSeconds: 30,
			TimeoutSeconds:  5,
		}
	}

	tests := []struct {
		name    string
		mutate  func(*Target)
		wantErr bool
	}{
		{"valid http", func(*Target) {}, false},
		{"valid tcp", func(t *Target) { t.Type = CheckTCP; t.Address = "db.internal:5432" }, false},
		{"valid expected status", func(t *Target) { t.ExpectedStatus = 204 }, false},
		{"empty name", func(t *Target) { t.Name = "  " }, true},
		{"unknown type", func(t *Target) { t.Type = "ping" }, true},
		{"http missing scheme", func(t *Target) { t.Address = "example.com" }, true},
		{"http bad url", func(t *Target) { t.Address = "://nope" }, true},
		{"tcp missing port", func(t *Target) { t.Type = CheckTCP; t.Address = "db.internal" }, true},
		{"zero interval", func(t *Target) { t.IntervalSeconds = 0 }, true},
		{"negative timeout", func(t *Target) { t.TimeoutSeconds = -1 }, true},
		{"out of range status", func(t *Target) { t.ExpectedStatus = 99 }, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			target := base()
			tc.mutate(&target)
			err := target.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}
