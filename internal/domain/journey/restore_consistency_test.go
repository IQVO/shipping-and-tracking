package journey

import (
	"errors"
	"reflect"
	"testing"

	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// failedAtStation drives a ship-to journey out for delivery and through a failed attempt that was applied
// while no carrier choice existed: it is back AT_STATION.
func failedAtStation(t *testing.T) *Journey {
	t.Helper()
	j := inState(t, StateOutForDelivery)
	_, err := j.RecordScan(scan("fail", ScanDeliveryFailed, 5), at(5))
	mustNoErr(t, err)
	if j.State() != StateAtStation {
		t.Fatalf("state = %s, want AT_STATION", j.State())
	}
	return j
}

func mustRestore(t *testing.T, j *Journey) {
	t.Helper()
	if _, err := Restore(j.Snapshot()); err != nil {
		t.Fatalf("the journey must stay readable, Restore: %v", err)
	}
}

// F1 (PBT.md): a first carrier choice after an applied DELIVERY_FAILED replays that failure into WITH_CARRIER,
// so Restore refused the saved journey. The command refuses the choice and the journey keeps its route.
func TestNoteCarrierChoiceAfterAFailedDeliveryIsRefused(t *testing.T) {
	j := failedAtStation(t)
	before := j.Snapshot()
	err := j.NoteCarrierChoice("crr-1", "node-handoff", 1)
	if !errors.Is(err, shared.ErrIllegalTransition) {
		t.Fatalf("NoteCarrierChoice = %v, want ErrIllegalTransition", err)
	}
	if j.CarrierChosen() || !reflect.DeepEqual(j.Snapshot(), before) {
		t.Fatalf("a refused choice changes nothing, got %+v", j.Snapshot())
	}
	mustRestore(t, j)
}

// Clearing the choice a failed delivery relied on replays that failure back to AT_STATION: refused too.
func TestClearingTheCarrierChoiceAfterAFailedDeliveryIsRefused(t *testing.T) {
	j := inState(t, StateWithCarrier)
	_, err := j.RecordScan(scan("ofd", ScanOutForDelivery, 6), at(6))
	mustNoErr(t, err)
	_, err = j.RecordScan(scan("fail", ScanDeliveryFailed, 7), at(7))
	mustNoErr(t, err)
	if err := j.NoteCarrierChoice("", "", 0); !errors.Is(err, shared.ErrIllegalTransition) {
		t.Fatalf("clearing = %v, want ErrIllegalTransition", err)
	}
	if !j.CarrierChosen() {
		t.Fatal("the choice must stay")
	}
	mustRestore(t, j)
}

// The refusal is exactly Restore's: a choice is fine while no applied scan depends on the flag, and when the
// failed attempt is followed by another attempt, both replays end in the same state.
func TestNoteCarrierChoiceThatRestoreAcceptsIsAccepted(t *testing.T) {
	j := inState(t, StateAtStation)
	mustNoErr(t, j.NoteCarrierChoice("crr-1", "node-handoff", 1))
	mustNoErr(t, j.NoteCarrierChoice("", "", 0)) // no failed delivery rests on it
	mustRestore(t, j)

	k := failedAtStation(t)
	_, err := k.RecordScan(scan("ofd2", ScanOutForDelivery, 6), at(6))
	mustNoErr(t, err)
	mustNoErr(t, k.NoteCarrierChoice("crr-1", "node-handoff", 1)) // same end state either way
	mustRestore(t, k)
}

// F2a (PBT.md): Restore refuses the pickup fields of a ship-to journey, so the pickup scans are refused at the
// command (validation, nothing stored) like CARRIER_HANDOFF without a choice.
func TestPickupScansOnAShipToJourneyAreRefused(t *testing.T) {
	for _, typ := range []ScanType{ScanPointDeposited, ScanCollected} {
		for _, state := range []State{StateLabelled, StateOutForDelivery} {
			j := inState(t, state)
			before := j.Snapshot()
			res, err := j.RecordScan(scan("p-"+string(typ), typ, 6), at(6))
			if !errors.Is(err, shared.ErrValidation) || res.Changed || len(res.Events) != 0 {
				t.Fatalf("%s in %s: res=%+v err=%v, want ErrValidation and nothing stored", typ, state, res, err)
			}
			if !reflect.DeepEqual(j.Snapshot(), before) {
				t.Fatalf("%s in %s changed the journey", typ, state)
			}
			mustRestore(t, j)
		}
	}
}

// F2b (PBT.md): Restore demands a returned pickup journey to come from READY_FOR_COLLECTION, so ReturnToSender
// refuses a pickup journey at the station. A closed one is still reported closed (the consumer acknowledges it).
func TestReturnToSenderRefusesAPickupJourneyAtTheStation(t *testing.T) {
	j := startedPickup(t)
	driveTo(t, j, StateAtStation)
	before := j.Snapshot()
	evs, err := j.ReturnToSender(at(8), at(9))
	if !errors.Is(err, shared.ErrIllegalTransition) || len(evs) != 0 {
		t.Fatalf("ReturnToSender = %v, %v; want ErrIllegalTransition", evs, err)
	}
	if !reflect.DeepEqual(j.Snapshot(), before) {
		t.Fatal("a refused return changes nothing")
	}
	mustRestore(t, j)

	ready := inState(t, StateReadyForCollection)
	_, err = ready.ReturnUncollected(at(20), at(21))
	mustNoErr(t, err)
	if _, err := ready.ReturnToSender(at(22), at(23)); !errors.Is(err, ErrJourneyClosed) {
		t.Fatalf("a closed pickup journey = %v, want ErrJourneyClosed", err)
	}
}
