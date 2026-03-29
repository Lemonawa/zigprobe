package app

import (
	"testing"
	"time"
)

func TestParseTaskSchedule(t *testing.T) {
	tests := []struct {
		name     string
		schedule string
		expected time.Duration
	}{
		{"empty", "", 0},
		{"manual", "manual", 0},
		{"every 5 mins", "every:5m", 5 * time.Minute},
		{"every 30 secs", "every:30s", 30 * time.Second},
		{"every 2 hours", "every:2h", 2 * time.Hour},
		{"cron subset", "*/15 * * * *", 15 * time.Minute},
		{"invalid every", "every:invalid", 0},
		{"invalid cron", "*/invalid * * * *", 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := parseTaskSchedule(tt.schedule)
			if result != tt.expected {
				t.Errorf("parseTaskSchedule(%q) = %v; want %v", tt.schedule, result, tt.expected)
			}
		})
	}
}
