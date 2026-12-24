package journey

import (
	"time"

	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// The independent model of one PackageJourney for TestJourneyModelProp. It is written from ADR 0002
// (A5 edge table, A7/A8 silence, A13 void), ADR 0013 (ETA), 0014 (point flag), 0015 (carrier) and
// 0016 (pickup), never read back from the aggregate: plain fields, a hand-written edge table and the
// events each command owes, built field by field.

// jmEdge is one row of the RecordScan edge table of ADR 0002 A5 (plus WITH_CARRIER and the pickup pair).
type jmEdge struct {
	typ  ScanType
	from State
}

var jmEdges = map[jmEdge]State{
	{ScanShipmentConfirmed, StateLabelled}:    StateLabelled,
	{ScanPickupDeparture, StateLabelled}:      StateHandedOver,
	{ScanDeparture, StateHandedOver}:          StateInTransit,
	{ScanDeparture, StateInTransit}:           StateInTransit,
	{ScanTransitArrival, StateHandedOver}:     StateInTransit,
	{ScanTransitArrival, StateInTransit}:      StateInTransit,
	{ScanStationArrival, StateHandedOver}:     StateAtStation,
	{ScanStationArrival, StateInTransit}:      StateAtStation,
	{ScanCarrierHandoff, StateAtStation}:      StateWithCarrier,
	{ScanOutForDelivery, StateAtStation}:      StateOutForDelivery,
	{ScanOutForDelivery, StateWithCarrier}:    StateOutForDelivery,
	{ScanPointDeposited, StateOutForDelivery}: StateReadyForCollection,
	{ScanCollected, StateReadyForCollection}:  StateCollected,
	{ScanDelivered, StateOutForDelivery}:      StateDelivered,
	// back to the station, or to the carrier's custody when the journey carries a choice
	{ScanDeliveryFailed, StateOutForDelivery}: StateAtStation,
}

var jmTerminal = map[State]bool{StateDelivered: true, StateCollected: true, StateReturned: true, StateLost: true, StateVoided: true}

// jmAllStates are the twelve journey states; the coverage twin requires every one.
var jmAllStates = []State{
	StateLabelled, StateHandedOver, StateInTransit, StateAtStation, StateWithCarrier, StateOutForDelivery,
	StateReadyForCollection, StateDelivered, StateCollected, StateReturned, StateLost, StateVoided,
}

// The fixed identity every model journey carries (literals, not read from the aggregate).
const (
	jmLabelRef   = "lbl-1"
	jmPO         = "PO-1"
	jmAssignment = "asg-1"
	jmOrder      = "ord-1"
	jmPoint      = "node-pnt-7"
)

var (
	jmBase = time.Date(2026, 10, 23, 8, 0, 0, 0, time.UTC)
	jmHold = jmBase.Add(7 * 24 * time.Hour)
)

// jmUTC is the storage rule every instant follows: UTC, the zero time stays zero.
func jmUTC(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC()
}

func jmValidID(s string, limit int) bool {
	if s == "" || len(s) > limit {
		return false
	}
	for i, r := range s {
		alnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		sep := i > 0 && (r == '.' || r == '_' || r == ':' || r == '-')
		if !alnum && !sep {
			return false
		}
	}
	return true
}

// jmModel is what the model knows about one journey.
type jmModel struct {
	tracking    TrackingNumber
	tier        shared.Tier
	pickup      bool
	startedAt   time.Time
	state       State
	version     int64
	scans       []Scan
	lastAt      time.Time
	lastNode    string
	handedAt    time.Time
	deliveredAt time.Time
	closedAt    time.Time
	exceptAt    time.Time
	etaStart    time.Time
	etaEnd      time.Time
	etaAt       time.Time
	flagReason  string
	flagAt      time.Time
	carrierID   string
	handoff     string
	areaVersion int64
	readyAt     time.Time
	collectedAt time.Time
}

func (m *jmModel) carrier() bool { return m.carrierID != "" }

func (m *jmModel) seen(id string) bool {
	for _, s := range m.scans {
		if s.ID == id {
			return true
		}
	}
	return false
}

// snapshot is the persisted form the model predicts.
func (m *jmModel) snapshot() Snapshot {
	s := Snapshot{
		TrackingNumber: m.tracking, LabelRef: jmLabelRef, PONumber: jmPO, AssignmentID: jmAssignment, OrderID: jmOrder,
		Tier: m.tier, State: m.state, Scans: append([]Scan(nil), m.scans...), StartedAt: m.startedAt,
		LastScanAt: m.lastAt, LastNodeID: m.lastNode, HandedOverAt: m.handedAt, DeliveredAt: m.deliveredAt,
		ClosedAt: m.closedAt, LastExceptionAt: m.exceptAt, EtaStart: m.etaStart, EtaEnd: m.etaEnd, EtaAssignedAt: m.etaAt,
		PointFlagReason: m.flagReason, PointFlaggedAt: m.flagAt, ChosenCarrierID: m.carrierID, HandoffNodeID: m.handoff,
		AreaVersion: m.areaVersion, DestinationKind: "SHIP_TO", ReadyForCollectionAt: m.readyAt, CollectedAt: m.collectedAt,
		Version: m.version,
	}
	if m.pickup {
		s.DestinationKind, s.PickupPointID, s.HoldUntil = "PICKUP_POINT", jmPoint, jmHold
	}
	return s
}

// jmScanOutcome is what the model says one RecordScan does.
type jmScanOutcome struct {
	label   string
	err     error
	stored  bool
	applied bool
	to      State
}

// predictScan applies the documented order of checks: validation, closed, duplicate, out of order,
// handoff without a choice, a pickup scan on a ship-to journey, then the edge table.
func (m *jmModel) predictScan(in ScanInput) jmScanOutcome {
	_, typed := jmTypes[in.Type]
	switch {
	case !jmValidID(in.ID, 256) || !jmValidID(in.NodeID, 64) || !typed || in.At.IsZero():
		return jmScanOutcome{label: "validation", err: shared.ErrValidation}
	case jmTerminal[m.state]:
		return jmScanOutcome{label: "closed", err: ErrJourneyClosed}
	case m.seen(in.ID):
		return jmScanOutcome{label: "duplicate", err: ErrDuplicateScan}
	case !m.lastAt.IsZero() && in.At.Before(m.lastAt):
		return jmScanOutcome{label: "out-of-order", err: ErrScanOutOfOrder, stored: true}
	case m.refusesKind(in.Type) != "":
		return jmScanOutcome{label: m.refusesKind(in.Type), err: shared.ErrValidation}
	}
	to, ok := jmEdges[jmEdge{in.Type, m.state}]
	if !ok {
		return jmScanOutcome{label: "no-edge", err: shared.ErrIllegalTransition, stored: true}
	}
	if in.Type == ScanDeliveryFailed && m.carrier() {
		to = StateWithCarrier
	}
	return jmScanOutcome{label: "applied", stored: true, applied: true, to: to}
}

// refusesKind names the validation refusal of a scan type the journey cannot take at all: a handoff without
// a carrier choice (ADR 0015), a pickup scan on a ship-to journey (ADR 0016: Restore refuses its fields).
func (m *jmModel) refusesKind(typ ScanType) string {
	switch {
	case typ == ScanCarrierHandoff && !m.carrier():
		return "handoff-without-choice"
	case (typ == ScanPointDeposited || typ == ScanCollected) && !m.pickup:
		return "pickup-scan-on-ship-to"
	}
	return ""
}

var jmTypes = map[ScanType]bool{
	ScanShipmentConfirmed: true, ScanPickupDeparture: true, ScanDeparture: true, ScanTransitArrival: true,
	ScanStationArrival: true, ScanCarrierHandoff: true, ScanOutForDelivery: true, ScanDelivered: true,
	ScanDeliveryFailed: true, ScanPointDeposited: true, ScanCollected: true,
}

// store keeps the scan (applied or not) and bumps the version.
func (m *jmModel) store(in ScanInput, applied bool) {
	m.scans = append(m.scans, Scan{ID: in.ID, NodeID: in.NodeID, Type: in.Type, At: jmUTC(in.At), Applied: applied})
	m.version++
}

func (m *jmModel) header(now time.Time) shared.Header {
	return shared.Header{Version: m.version, At: now}
}

// applyScan moves the model along an edge and returns the events the scan owes, field by field.
func (m *jmModel) applyScan(in ScanInput, to State, now time.Time) []shared.Event {
	from, at := m.state, jmUTC(in.At)
	m.state, m.lastAt, m.lastNode = to, at, in.NodeID
	h := m.header(now)
	evs := []shared.Event{PackageScanned{Header: h, TrackingNumber: m.tracking, ScanID: in.ID, NodeID: in.NodeID,
		ScanType: in.Type, ScannedAt: at, State: to}}
	switch {
	case from == StateLabelled && to == StateHandedOver:
		m.handedAt = at
		evs = append(evs, PackageHandedOver{Header: h, TrackingNumber: m.tracking, PONumber: jmPO, NodeID: in.NodeID, HandedOverAt: at})
	case from == StateAtStation && to == StateWithCarrier:
		evs = append(evs, PackageHandedToCarrier{Header: h, TrackingNumber: m.tracking, AssignmentID: jmAssignment,
			OrderID: jmOrder, CarrierID: m.carrierID, HandoffNodeID: m.handoff, DestinationPostalPrefix: in.DestinationPostalPrefix, HandedAt: at})
	case to == StateDelivered:
		m.deliveredAt, m.closedAt = at, now
		evs = append(evs, PackageDelivered{Header: h, TrackingNumber: m.tracking, AssignmentID: jmAssignment, OrderID: jmOrder, DeliveredAt: at})
	case to == StateReadyForCollection:
		m.readyAt = at
		evs = append(evs, PackageReadyForCollection{Header: h, TrackingNumber: m.tracking, AssignmentID: jmAssignment,
			OrderID: jmOrder, PickupPointID: jmPoint, ReadyForCollectionAt: at, HoldUntil: jmHold})
	case to == StateCollected:
		m.collectedAt, m.closedAt = at, now
		evs = append(evs, PackageCollected{Header: h, TrackingNumber: m.tracking, AssignmentID: jmAssignment,
			OrderID: jmOrder, PickupPointID: jmPoint, CollectedAt: at, ProofCode: in.ProofCode})
	}
	return evs
}

// predictClose models ReturnToSender, ReturnUncollected and DeclareLost: closed first, then exactly one source state.
func (m *jmModel) predictClose(from State) (string, error) {
	switch {
	case jmTerminal[m.state]:
		return "closed", ErrJourneyClosed
	case m.state != from:
		return "illegal", shared.ErrIllegalTransition
	case from == StateAtStation && m.pickup:
		// a returned pickup journey must have been READY_FOR_COLLECTION to restore (ADR 0016)
		return "illegal", shared.ErrIllegalTransition
	}
	return "ok", nil
}

// replayEnd is the state Restore reaches by replaying the applied scans through the edge table with the
// carrier flag (a failed delivery goes back to the carrier's custody only with a choice).
func (m *jmModel) replayEnd(carrier bool) State {
	state := StateLabelled
	for _, sc := range m.scans {
		if !sc.Applied {
			continue
		}
		state = jmEdges[jmEdge{sc.Type, state}]
		if sc.Type == ScanDeliveryFailed && carrier {
			state = StateWithCarrier
		}
	}
	return state
}

// restoreEnd is the state the applied scans must end in for the model's state to restore: the state itself,
// or the one a closing command left from.
func (m *jmModel) restoreEnd() State {
	switch m.state {
	case StateReturned:
		if m.pickup {
			return StateReadyForCollection
		}
		return StateAtStation
	case StateLost:
		return StateInTransit
	case StateVoided:
		return StateLabelled
	}
	return m.state
}

func (m *jmModel) close(to State, now time.Time) {
	m.state, m.closedAt = to, now
	m.version++
}

// predictVoid: closed first, then only LABELLED may be voided (ADR 0002 A13).
func (m *jmModel) predictVoid() (string, error) {
	switch {
	case jmTerminal[m.state]:
		return "closed", ErrJourneyClosed
	case m.state != StateLabelled:
		return "after-handover", ErrVoidAfterHandover
	}
	return "ok", nil
}

// predictEta: validation, closed, then stale (assignedAt not strictly newer, ADR 0013).
func (m *jmModel) predictEta(start, end, assigned time.Time) (string, error) {
	switch {
	case start.IsZero() || end.IsZero() || !start.Before(end) || assigned.IsZero():
		return "validation", shared.ErrValidation
	case jmTerminal[m.state]:
		return "closed", ErrJourneyClosed
	case !m.etaAt.IsZero() && !assigned.After(m.etaAt):
		return "stale", ErrEtaStale
	}
	return "ok", nil
}

// predictFlag: validation (two reasons, an instant), closed, then stale (ADR 0014).
func (m *jmModel) predictFlag(reason string, flagged time.Time) (string, error) {
	switch {
	case reason != "NOT_HOME" && reason != "ACCESS_PROBLEM", flagged.IsZero():
		return "validation", shared.ErrValidation
	case jmTerminal[m.state]:
		return "closed", ErrJourneyClosed
	case !m.flagAt.IsZero() && !flagged.After(m.flagAt):
		return "stale", ErrPointFlagStale
	}
	return "ok", nil
}

// unanswered: a NO_SCAN exception was raised and no applied scan came since (ADR 0002 A7).
func (m *jmModel) unanswered() bool { return !m.exceptAt.IsZero() && !m.exceptAt.Before(m.lastAt) }

// jmWindowHours restates the silence windows of ADR 0002 A7.
func jmWindowHours(tier shared.Tier, state State) int {
	switch state {
	case StateOutForDelivery:
		return 12
	case StateHandedOver, StateInTransit, StateAtStation, StateWithCarrier:
		return map[shared.Tier]int{shared.TierSameDay: 6, shared.TierNextDay: 24, shared.TierTwoDay: 48, shared.TierStandard: 72}[tier]
	}
	return 0
}
