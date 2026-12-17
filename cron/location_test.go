package cron

import (
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/yekern/axon/config"
)

func TestNewWithLocationUsesApplicationFallback(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	utc := time.UTC

	s := NewWithLocation(config.CronConfig{Enabled: true}, zap.NewNop(), nil, shanghai)
	if s.Location() != shanghai {
		t.Fatalf("empty cron.timezone location = %v, want Asia/Shanghai", s.Location())
	}
	s2 := NewWithLocation(config.CronConfig{Enabled: true, Timezone: "UTC"}, zap.NewNop(), nil, shanghai)
	if s2.Location() != utc {
		t.Fatalf("explicit cron.timezone location = %v, want UTC", s2.Location())
	}
	// Invalid explicit timezone keeps the injected fallback (no time.Local
	// dependency when the Application supplied a location).
	s3 := NewWithLocation(config.CronConfig{Enabled: true, Timezone: "Not/AZone"}, zap.NewNop(), nil, shanghai)
	if s3.Location() != shanghai {
		t.Fatalf("invalid cron.timezone fallback = %v, want Asia/Shanghai", s3.Location())
	}
	// Legacy New keeps the process time.Local compatibility fallback.
	s4 := New(config.CronConfig{Enabled: true}, zap.NewNop(), nil)
	if s4.Location() != time.Local {
		t.Fatalf("legacy New location = %v, want time.Local", s4.Location())
	}
}
