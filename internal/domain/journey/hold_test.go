package journey

import (
	"testing"
	"time"
)

func TestSilentHeldAtStationStartsAtTheLiftOfTheHold(t *testing.T) {
	scanned := time.Date(2026, 10, 23, 8, 0, 0, 0, time.UTC)
	date := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
	lift := date.Add(12 * time.Hour)
	window := SilenceWindow("STANDARD", StateAtStation)

	for _, tc := range []struct {
		name      string
		state     State
		notBefore time.Time
		now       time.Time
		want      bool
	}{
		{"no hold", StateAtStation, time.Time{}, scanned.Add(window), true},
		{"held, past the normal window", StateAtStation, date, scanned.Add(window), false},
		{"held, just inside the window after the lift", StateAtStation, date, lift.Add(window - time.Nanosecond), false},
		{"held, at the end of the window after the lift", StateAtStation, date, lift.Add(window), true},
		{"an expired hold does not shorten the window", StateAtStation, date.AddDate(0, 0, -30), scanned.Add(window - time.Nanosecond), false},
		{"an expired hold leaves the window as it was", StateAtStation, date.AddDate(0, 0, -30), scanned.Add(window), true},
		{"a hold does not cover transit", StateInTransit, date, scanned.Add(window), true},
		{"a hold does not cover the route", StateOutForDelivery, date, scanned.Add(window), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := &Journey{tier: "STANDARD", state: tc.state, lastScanAt: scanned}
			if got := j.SilentHeld(tc.now, tc.notBefore); got != tc.want {
				t.Fatalf("SilentHeld = %v, want %v", got, tc.want)
			}
		})
	}
}
