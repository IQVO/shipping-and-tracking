package usecases_test

import (
	"context"
	"testing"

	"github.com/claudioed/shipping-and-tracking/internal/application/usecases"
	"github.com/claudioed/shipping-and-tracking/internal/domain/journey"
	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// F1 (PBT.md), end to end: the area turns CARRIER_HANDOFF while the package is out for delivery and the attempt
// then fails. The saved journey must stay readable and scannable (it keeps the network route).
func TestAreaTurningCarrierDuringADeliveryAttemptKeepsTheJourneyReadable(t *testing.T) {
	r := areaRig(t)
	tn := r.issued(t)
	r.scanTo(t, tn, append(append([]journey.ScanType{}, toAtStation...), journey.ScanOutForDelivery)...)
	seedCarrierArea(t, r, "01310", 4)
	_, err := usecases.NewRecordScan(r.deps).Execute(context.Background(), restScan(tn, "fail-1", journey.ScanDeliveryFailed, 6))
	noErr(t, err)
	j := r.journey(t, tn) // fails with "invalid snapshot" before the fix
	if j.State() != journey.StateAtStation || j.CarrierChosen() {
		t.Fatalf("state=%s chosen=%v, want AT_STATION on the network route", j.State(), j.CarrierChosen())
	}
	_, err = usecases.NewRecordScan(r.deps).Execute(context.Background(), restScan(tn, "ofd-2", journey.ScanOutForDelivery, 7))
	noErr(t, err)
	_, err = usecases.NewRecordScan(r.deps).Execute(context.Background(), restScan(tn, "ok-2", journey.ScanDelivered, 8))
	noErr(t, err)
	if got := r.journey(t, tn).State(); got != journey.StateDelivered {
		t.Fatalf("state = %s, want DELIVERED", got)
	}
}

// F2a (PBT.md), end to end: a pickup scan on a ship-to journey is a 422 and leaves the journey readable.
func TestPickupScanOnAShipToJourneyIsRefusedAndStoresNothing(t *testing.T) {
	r := newRig(t)
	tn := r.issued(t)
	r.scanTo(t, tn, append(append([]journey.ScanType{}, toAtStation...), journey.ScanOutForDelivery)...)
	before := r.store.Counts()
	_, err := usecases.NewRecordScan(r.deps).Execute(context.Background(), restScan(tn, "dep-1", journey.ScanPointDeposited, 6))
	wantErr(t, err, shared.ErrValidation)
	if r.store.Counts() != before {
		t.Fatal("a refused scan stores nothing")
	}
	if got := r.journey(t, tn).State(); got != journey.StateOutForDelivery {
		t.Fatalf("state = %s, want OUT_FOR_DELIVERY", got)
	}
}

// F2b (PBT.md), end to end: PackageReturnInitiated for a pickup journey at the station is refused (retried by the
// consumer, ADR 0003), releases its claim and leaves the journey readable and open.
func TestReturnToSenderRefusesAPickupJourneyAtTheStation(t *testing.T) {
	r := pickupRig(t)
	putPickupPoint(t, r, "node-pnt-07", "ACTIVE")
	pickupOrder(t, r, "node-pnt-07")
	v, err := usecases.NewIssueLabel(r.deps).Execute(context.Background(), issueCmd("PO-9", 1))
	noErr(t, err)
	tn := shared.TrackingNumber(v.TrackingNumber)
	r.scanTo(t, tn, toAtStation...)
	cmd := usecases.ReturnCmd{Consumer: "lastmile", EventID: "ev-pr", TrackingNumber: tn, ReturnedAt: hour(9)}
	_, err = usecases.NewReturnToSender(r.deps).Execute(context.Background(), cmd)
	wantErr(t, err, shared.ErrIllegalTransition)
	if ok, _ := r.store.Inbox().Claim(context.Background(), "lastmile", "ev-pr"); !ok {
		t.Fatal("a refused return releases its claim so the consumer can retry")
	}
	if got := r.journey(t, tn).State(); got != journey.StateAtStation {
		t.Fatalf("state = %s, want AT_STATION", got)
	}
}
