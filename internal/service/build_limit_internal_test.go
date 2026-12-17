package service

import (
	"testing"
	"time"
)

func TestTheBuildTimeLimitReadsAsWritten(t *testing.T) {
	for limit, want := range map[time.Duration]string{
		time.Hour:                      "1h",
		90 * time.Minute:               "1h30m",
		10 * time.Minute:               "10m",
		30 * time.Second:               "30s",
		100 * time.Millisecond:         "100ms",
		time.Hour + 5*time.Second:      "1h0m5s",
		2*time.Minute + 30*time.Second: "2m30s",
	} {
		if got := limitText(limit); got != want {
			t.Errorf("limitText(%s) = %q, want %q", limit, got, want)
		}
	}
}
