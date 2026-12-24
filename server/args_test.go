package server

import (
	"testing"
	"time"
)

func TestParseStoreAge(t *testing.T) {
	day := 24 * time.Hour

	for _, c := range []struct {
		in   string
		want time.Duration
	}{
		{"", 0},
		{"unlimited", -1},
		{"90d", 90 * day},
		{"1.5d", 36 * time.Hour},
		{"36h", 36 * time.Hour},
		{" 365d ", 365 * day},
		{"1h", time.Hour},
	} {
		got, err := ParseStoreAge(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseStoreAge(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
	}

	for _, in := range []string{"90", "ninety", "d", "30m", "0d", "-5d"} {
		if got, err := ParseStoreAge(in); err == nil {
			t.Errorf("ParseStoreAge(%q) = %v, want an error", in, got)
		}
	}
}
