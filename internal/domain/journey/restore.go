package journey

import (
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// Restore rebuilds a persisted journey, validating every invariant. The
// applied scans are replayed through the edge table, so a snapshot whose state
// cannot be reached by its own scans is refused.
func Restore(s Snapshot) (*Journey, error) {
	if err := checkSnapshot(s); err != nil {
		return nil, shared.Corrupt("journey %q: %v", s.TrackingNumber, err)
	}
	scans := make([]Scan, len(s.Scans))
	for i, sc := range s.Scans {
		sc.At = shared.UTC(sc.At)
		scans[i] = sc
	}
	return &Journey{
		tracking: s.TrackingNumber, labelRef: s.LabelRef, poNumber: s.PONumber, assignmentID: s.AssignmentID,
		orderID: s.OrderID, tier: s.Tier, state: s.State, scans: scans, startedAt: shared.UTC(s.StartedAt),
		lastScanAt: shared.UTC(s.LastScanAt), lastNodeID: s.LastNodeID, handedOverAt: shared.UTC(s.HandedOverAt),
		deliveredAt: shared.UTC(s.DeliveredAt), closedAt: shared.UTC(s.ClosedAt),
		lastExceptedAt: shared.UTC(s.LastExceptionAt), etaStart: shared.UTC(s.EtaStart), etaEnd: shared.UTC(s.EtaEnd),
		etaAssignedAt: shared.UTC(s.EtaAssignedAt), pointFlagReason: s.PointFlagReason, pointFlaggedAt: shared.UTC(s.PointFlaggedAt),
		chosenCarrierID: s.ChosenCarrierID, handoffNodeID: s.HandoffNodeID, areaVersion: s.AreaVersion,
		destinationKind: s.DestinationKind, pickupPointID: s.PickupPointID,
		readyForCollectionAt: shared.UTC(s.ReadyForCollectionAt), holdUntil: shared.UTC(s.HoldUntil),
		collectedAt: shared.UTC(s.CollectedAt), version: s.Version,
	}, nil
}

func checkSnapshot(s Snapshot) error {
	if err := checkIdentity(s.TrackingNumber, s.LabelRef, s.PONumber, s.AssignmentID, s.OrderID, s.Tier); err != nil {
		return err
	}
	if !s.State.Valid() {
		return fmt.Errorf("state %q is not a journey state", s.State)
	}
	if s.StartedAt.IsZero() || s.Version < int64(len(s.Scans))+1 {
		return errors.New("startedAt and a version of at least 1 + the number of scans are required")
	}
	if err := checkScans(s.Scans); err != nil {
		return err
	}
	end, err := replay(s)
	if err != nil {
		return err
	}
	if err := checkClosing(s, end); err != nil {
		return err
	}
	if err := checkEta(s); err != nil {
		return err
	}
	if err := checkCarrierChoice(s.ChosenCarrierID, s.HandoffNodeID, s.AreaVersion); err != nil {
		return err
	}
	if err := checkPickup(s); err != nil {
		return err
	}
	return checkPointFlag(s)
}

// checkPickup: the pickup pair is all or nothing - a PICKUP_POINT journey has
// a valid point id and a hold deadline, a ship-to journey carries none of the
// three (ADR 0016).
func checkPickup(s Snapshot) error {
	pickup := s.DestinationKind == destinationPickupPoint
	if s.DestinationKind != "" && s.DestinationKind != destinationShipTo && !pickup {
		return fmt.Errorf("destinationKind %q is not a destination kind", s.DestinationKind)
	}
	if !pickup {
		if s.PickupPointID != "" || !s.HoldUntil.IsZero() || !s.ReadyForCollectionAt.IsZero() || !s.CollectedAt.IsZero() {
			return errors.New("a ship-to journey carries no pickup fields")
		}
		return nil
	}
	if !shared.ValidID(s.PickupPointID) || s.HoldUntil.IsZero() {
		return errors.New("a pickup journey needs a pickupPointId and a holdUntil")
	}
	if !s.CollectedAt.IsZero() && s.ReadyForCollectionAt.IsZero() {
		return errors.New("a collected journey was ready for collection first")
	}
	return nil
}

// checkPointFlag: the two flag fields are both zero or both set, and the
// reason is one of the two the producer publishes (ADR 0014).
func checkPointFlag(s Snapshot) error {
	if s.PointFlagReason == "" && s.PointFlaggedAt.IsZero() {
		return nil
	}
	if s.PointFlagReason == "" || s.PointFlaggedAt.IsZero() {
		return errors.New("pointFlagReason and pointFlaggedAt are both empty or both set")
	}
	if s.PointFlagReason != "NOT_HOME" && s.PointFlagReason != "ACCESS_PROBLEM" {
		return fmt.Errorf("pointFlagReason %q is not NOT_HOME or ACCESS_PROBLEM", s.PointFlagReason)
	}
	return nil
}

// checkEta: the three ETA fields are all zero or all set with start < end.
func checkEta(s Snapshot) error {
	if s.EtaStart.IsZero() && s.EtaEnd.IsZero() && s.EtaAssignedAt.IsZero() {
		return nil
	}
	if s.EtaStart.IsZero() || s.EtaEnd.IsZero() || s.EtaAssignedAt.IsZero() || !s.EtaStart.Before(s.EtaEnd) {
		return errors.New("etaStart, etaEnd and etaAssignedAt are all zero or all set with etaStart before etaEnd")
	}
	return nil
}

func checkScans(scans []Scan) error {
	seen := make(map[string]bool, len(scans))
	for _, sc := range scans {
		in := ScanInput{ID: sc.ID, NodeID: sc.NodeID, Type: sc.Type, At: sc.At}
		if err := in.validate(); err != nil {
			return err
		}
		if seen[sc.ID] {
			return fmt.Errorf("scanId %q appears twice", sc.ID)
		}
		seen[sc.ID] = true
	}
	return nil
}

// replay walks the applied scans from LABELLED and checks the cached fields
// that derive from them. It returns the state the scans lead to.
func replay(s Snapshot) (State, error) {
	state := StateLabelled
	carrier := s.ChosenCarrierID != ""
	var last, handed, delivered time.Time
	var lastNode string
	for _, sc := range s.Scans {
		if !sc.Applied {
			continue
		}
		// Same guard as the command (RecordScan): the first applied scan has no
		// predecessor, so a scan before Go's zero instant (year 0) is not "older".
		if !last.IsZero() && sc.At.Before(last) {
			return "", fmt.Errorf("applied scan %q is older than the previous applied scan", sc.ID)
		}
		to, ok := next(sc.Type, state, carrier)
		if !ok {
			return "", fmt.Errorf("applied scan %q (%s) has no edge from %s", sc.ID, sc.Type, state)
		}
		if state == StateLabelled && to == StateHandedOver {
			handed = sc.At
		}
		if to == StateDelivered {
			delivered = sc.At
		}
		state, last, lastNode = to, sc.At, sc.NodeID
	}
	if !s.LastScanAt.Equal(last) {
		return "", errors.New("lastScanAt must be the instant of the last applied scan")
	}
	if s.LastNodeID != lastNode {
		return "", errors.New("lastNodeId must be the node of the last applied scan")
	}
	if !s.HandedOverAt.Equal(handed) {
		return "", errors.New("handedOverAt must be the instant of the pickup departure scan")
	}
	if !s.DeliveredAt.Equal(delivered) {
		return "", errors.New("deliveredAt must be the instant of the delivered scan")
	}
	return state, nil
}

// closing maps a state a command (not a scan) can set to the state the applied
// scans must have led to.
var closing = map[State]State{StateReturned: StateAtStation, StateLost: StateInTransit, StateVoided: StateLabelled}

func checkClosing(s Snapshot, end State) error {
	want := s.State
	if from, ok := closing[s.State]; ok {
		want = from
	}
	// A returned PICKUP journey closed from READY_FOR_COLLECTION - the
	// uncollected hold (ADR 0016), not a station-initiated return.
	if s.State == StateReturned && s.PickupPointID != "" {
		want = StateReadyForCollection
	}
	if end != want {
		return fmt.Errorf("state %s is not reachable by the applied scans (they end in %s)", s.State, end)
	}
	if s.State.Terminal() != !s.ClosedAt.IsZero() {
		return errors.New("closedAt is set exactly when the state is terminal")
	}
	return nil
}
