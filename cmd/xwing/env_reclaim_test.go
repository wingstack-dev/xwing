package main

import (
	"testing"
	"time"
)

func TestParseAgeAcceptsRetentionUnitsAndRejectsNonsense(t *testing.T) {
	day := 24 * time.Hour
	for _, tt := range []struct {
		value string
		want  time.Duration
	}{
		{"7d", 7 * day},
		{"4h", 4 * time.Hour},
		{"1w", 7 * day},
		{"90m", 90 * time.Minute},
		{"1w2d", 9 * day},
		{"3h30m", 3*time.Hour + 30*time.Minute},
		{"0", 0},
		{"0s", 0},
		{"168h", 7 * day},
		{"0.5d", 12 * time.Hour},
		{" 2d ", 2 * day},
	} {
		got, err := parseAge("--idle", tt.value)
		if err != nil || got != tt.want {
			t.Errorf("parseAge(%q) = %v, %v; want %v", tt.value, got, err, tt.want)
		}
	}
	for _, value := range []string{"", "7dx", "d", "7", "-3d", "7 d", "abc", "7d4"} {
		if got, err := parseAge("--older-than", value); err == nil {
			t.Errorf("parseAge(%q) = %v, want an error", value, got)
		}
	}
}
