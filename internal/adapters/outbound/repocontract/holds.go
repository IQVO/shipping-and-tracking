package repocontract

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/shipping-and-tracking/internal/application/ports"
)

var holdDate = time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)

func wantHold(t *testing.T, f Fixture, assignmentID string, want time.Time) {
	t.Helper()
	got, err := f.Holds.Get(context.Background(), assignmentID)
	noErr(t, err)
	if !got.Equal(want) || got.Location() != time.UTC {
		t.Fatalf("Get(%s) = %v, want %v UTC", assignmentID, got, want)
	}
}

// holdCases is the contract of ports.DeliveryHolds (ADR 0023).
var holdCases = []named{
	{"put then get, a second put replaces the date", func(t *testing.T, f Fixture) {
		ctx := context.Background()
		noErr(t, f.Holds.Put(ctx, "asg-1", holdDate))
		wantHold(t, f, "asg-1", holdDate)
		noErr(t, f.Holds.Put(ctx, "asg-1", holdDate.AddDate(0, 0, -1)))
		wantHold(t, f, "asg-1", holdDate.AddDate(0, 0, -1))
	}},
	{"holds are kept apart by assignment", func(t *testing.T, f Fixture) {
		ctx := context.Background()
		noErr(t, f.Holds.Put(ctx, "asg-1", holdDate))
		noErr(t, f.Holds.Put(ctx, "asg-2", holdDate.AddDate(0, 0, 2)))
		wantHold(t, f, "asg-1", holdDate)
		wantHold(t, f, "asg-2", holdDate.AddDate(0, 0, 2))
	}},
	{"get of an unknown assignment is ErrNotFound", func(t *testing.T, f Fixture) {
		_, err := f.Holds.Get(context.Background(), "nope")
		wantErr(t, err, ports.ErrNotFound)
	}},
	{"a blank assignment id or a zero date is refused", func(t *testing.T, f Fixture) {
		ctx := context.Background()
		if f.Holds.Put(ctx, "", holdDate) == nil || f.Holds.Put(ctx, "asg-1", time.Time{}) == nil {
			t.Fatal("an incomplete hold must be refused")
		}
		_, err := f.Holds.Get(ctx, "asg-1")
		wantErr(t, err, ports.ErrNotFound)
	}},
	{"a put rolls back with its unit", func(t *testing.T, f Fixture) {
		ctx := context.Background()
		boom := errors.New("boom")
		err := f.UoW.Do(ctx, func(ctx context.Context) error {
			noErr(t, f.Holds.Put(ctx, "asg-1", holdDate))
			return boom
		})
		wantErr(t, err, boom)
		_, err = f.Holds.Get(ctx, "asg-1")
		wantErr(t, err, ports.ErrNotFound)
	}},
}
