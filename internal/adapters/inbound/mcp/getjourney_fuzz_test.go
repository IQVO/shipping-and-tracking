package mcp

import (
	"strings"
	"testing"
	"time"

	"github.com/claudioed/shipping-and-tracking/internal/adapters/outbound/memory"
	"github.com/claudioed/shipping-and-tracking/internal/application/usecases"
	"github.com/claudioed/shipping-and-tracking/internal/domain/journey"
	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// FuzzGetJourneyToolArgument: any string as the trackingNumber argument is answered with the stored journey of exactly
// that number, or with a typed tool error "not-found: ..." / "validation-failed: ...": never a panic, never an
// internal-error against the in-memory repository, never a journey for a number that is not stored. (Observation O6:
// against Postgres a NUL character is not guarded here, unlike REST and A2A.)
func FuzzGetJourneyToolArgument(f *testing.F) {
	const stored = "RN0123456789ABCDEF"
	for _, s := range []string{stored, "", " " + stored, stored + " ", "rn0123456789abcdef", "a\x00b", strings.Repeat("A", 65), "é", "RN%00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, arg string) {
		store := memory.NewStore()
		j, err := journey.Start(journey.NewJourney{TrackingNumber: stored, LabelRef: "lbl-1", PONumber: "PO-1", AssignmentID: "asg-1",
			OrderID: "ord-1", Tier: shared.TierNextDay}, time.Date(2026, 10, 24, 8, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Journeys().Save(t.Context(), j); err != nil {
			t.Fatal(err)
		}
		d := Deps{GetJourney: &usecases.GetJourney{Deps: usecases.Deps{Journeys: store.Journeys()}}}
		view, err := d.getJourney(t.Context(), trackingNumberInput{TrackingNumber: arg})
		if err == nil {
			if arg != stored || view.TrackingNumber != stored || view.State != string(journey.StateLabelled) {
				t.Fatalf("argument %q answered the journey %+v", arg, view)
			}
			return
		}
		if arg == stored {
			t.Fatalf("the stored number was refused: %v", err)
		}
		if msg := err.Error(); !strings.HasPrefix(msg, "not-found: ") && !strings.HasPrefix(msg, "validation-failed: ") {
			t.Fatalf("argument %q answered %q, want a typed not-found or validation-failed error", arg, msg)
		}
	})
}
