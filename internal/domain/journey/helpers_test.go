package journey

import (
	"testing"
	"time"

	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

var t0 = time.Date(2026, 10, 23, 8, 0, 0, 0, time.UTC)

func at(hours int) time.Time { return t0.Add(time.Duration(hours) * time.Hour) }

func newJourneyIn() NewJourney {
	return NewJourney{
		TrackingNumber: "RN0123456789ABCDEF", LabelRef: "lbl-1", PONumber: "PO-1", AssignmentID: "asg-1",
		OrderID: "ord-1", Tier: shared.TierNextDay,
	}
}

func started(t *testing.T) *Journey {
	t.Helper()
	j, err := Start(newJourneyIn(), t0)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return j
}

// startedPickup starts a pickup journey with a seven-day hold (ADR 0016).
func startedPickup(t *testing.T) *Journey {
	t.Helper()
	in := newJourneyIn()
	in.PickupPointID = "node-pnt-7"
	in.HoldUntil = t0.Add(7 * 24 * time.Hour)
	j, err := Start(in, t0)
	if err != nil {
		t.Fatalf("Start pickup: %v", err)
	}
	return j
}

// path lists the scans that lead a fresh journey to each non-terminal state,
// one hour apart starting at hour 1 (the journey starts at hour 0).
var path = []struct {
	state State
	typ   ScanType
}{
	{StateHandedOver, ScanPickupDeparture},
	{StateInTransit, ScanDeparture},
	{StateAtStation, ScanStationArrival},
	{StateOutForDelivery, ScanOutForDelivery},
	{StateDelivered, ScanDelivered},
}

func scan(id string, typ ScanType, hour int) ScanInput {
	return ScanInput{ID: id, NodeID: "node-" + string(typ), Type: typ, At: at(hour)}
}

// inState returns a journey driven to the given state through RecordScan (or
// through the command that closes it), with the clock at hour+1 afterwards.
func inState(t *testing.T, state State) *Journey {
	t.Helper()
	j := started(t)
	switch state {
	case StateLabelled:
		return j
	case StateVoided:
		mustNoErr(t, j.Void(at(1)))
		return j
	case StateReturned:
		driveTo(t, j, StateAtStation)
		_, err := j.ReturnToSender(at(20), at(21))
		mustNoErr(t, err)
		return j
	case StateLost:
		driveTo(t, j, StateInTransit)
		_, err := j.DeclareLost(at(20), at(21))
		mustNoErr(t, err)
		return j
	case StateWithCarrier:
		driveTo(t, j, StateAtStation)
		mustNoErr(t, j.NoteCarrierChoice("crr-1", "node-handoff", 1))
		_, err := j.RecordScan(scan("s"+string(ScanCarrierHandoff), ScanCarrierHandoff, 4), at(4))
		mustNoErr(t, err)
		return j
	case StateReadyForCollection, StateCollected:
		// A pickup journey reaches its pair through the deposit scan (ADR 0016).
		pj := startedPickup(t)
		driveTo(t, pj, StateAtStation)
		_, err := pj.RecordScan(scan("s"+string(ScanOutForDelivery), ScanOutForDelivery, 5), at(5))
		mustNoErr(t, err)
		_, err = pj.RecordScan(scan("s"+string(ScanPointDeposited), ScanPointDeposited, 6), at(6))
		mustNoErr(t, err)
		if state == StateCollected {
			in := scan("s"+string(ScanCollected), ScanCollected, 9)
			in.ProofCode = "4821"
			_, err = pj.RecordScan(in, at(9))
			mustNoErr(t, err)
		}
		return pj
	}
	driveTo(t, j, state)
	return j
}

func driveTo(t *testing.T, j *Journey, state State) {
	t.Helper()
	for i, step := range path {
		_, err := j.RecordScan(scan("s"+string(step.typ), step.typ, i+1), at(i+1))
		mustNoErr(t, err)
		if step.state == state {
			return
		}
	}
	t.Fatalf("no path to %s", state)
}

func mustNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func eventNames(evs []shared.Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.EventName()
	}
	return out
}

func sameNames(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// pickupJourneyAt returns a PICKUP_POINT journey driven to an open state.
func pickupJourneyAt(t *testing.T, state State) *Journey {
	t.Helper()
	if state == StateReadyForCollection {
		return inState(t, state)
	}
	pj := startedPickup(t)
	switch state {
	case StateLabelled:
	case StateWithCarrier:
		driveTo(t, pj, StateAtStation)
		mustNoErr(t, pj.NoteCarrierChoice("crr-1", "node-handoff", 1))
		_, err := pj.RecordScan(scan("s"+string(ScanCarrierHandoff), ScanCarrierHandoff, 4), at(4))
		mustNoErr(t, err)
	default:
		driveTo(t, pj, state)
	}
	return pj
}
