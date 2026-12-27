package usecases_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/claudioed/shipping-and-tracking/internal/application/ports"
	"github.com/claudioed/shipping-and-tracking/internal/application/usecases"
)

type failingHolds struct{ err error }

func (f failingHolds) Put(context.Context, string, time.Time) error { return f.err }
func (f failingHolds) Get(context.Context, string) (time.Time, error) {
	return time.Time{}, f.err
}

var _ ports.DeliveryHolds = failingHolds{}

func TestNoteDeliveryHoldClaimsOnceAndReplaces(t *testing.T) {
	r := newRig(t)
	uc := usecases.NewNoteDeliveryHold(r.deps)
	day := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
	note := func(event string, d time.Time) {
		noErr(t, uc.Execute(context.Background(), usecases.NoteDeliveryHoldCmd{
			Consumer: "last-mile-delivery", EventID: event, AssignmentID: "asg-1", NotBefore: d,
		}))
	}
	note("ev-1", day)
	note("ev-2", day.AddDate(0, 0, 1))
	note("ev-1", day) // redelivered: no effect

	got, err := r.store.Holds().Get(context.Background(), "asg-1")
	noErr(t, err)
	if !got.Equal(day.AddDate(0, 0, 1)) {
		t.Fatalf("hold = %v, want the later one", got)
	}
}

func TestNoteDeliveryHoldFailureClaimsNothing(t *testing.T) {
	r := newRig(t)
	boom := errors.New("boom")
	r.deps.Holds = failingHolds{err: boom}
	cmd := usecases.NoteDeliveryHoldCmd{Consumer: "last-mile-delivery", EventID: "ev-1", AssignmentID: "asg-1", NotBefore: time.Now()}
	if err := usecases.NewNoteDeliveryHold(r.deps).Execute(context.Background(), cmd); !errors.Is(err, boom) {
		t.Fatalf("error = %v, want boom", err)
	}
	if n := r.store.Counts().Processed; n != 0 {
		t.Fatalf("claimed %d events on a failed put", n)
	}
}
