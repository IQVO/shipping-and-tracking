package usecases_test

import (
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/shipping-and-tracking/internal/application/ports"
	"github.com/claudioed/shipping-and-tracking/internal/domain/journey"
	"github.com/claudioed/shipping-and-tracking/internal/domain/label"
	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// The independent model of the application for TestServiceModelProp: labels by (poNumber, packageNo),
// journeys with a hand-written ship-to edge table, the claimed CloudEvents ids per consumer and the
// events the outbox must hold (entity, name, subject, version). It never reads the store back.

type smEdge struct {
	typ  journey.ScanType
	from journey.State
}

// smEdges is the ship-to edge table of ADR 0002 A5 without a carrier choice (the rig has no area view).
var smEdges = map[smEdge]journey.State{
	{journey.ScanShipmentConfirmed, journey.StateLabelled}:    journey.StateLabelled,
	{journey.ScanPickupDeparture, journey.StateLabelled}:      journey.StateHandedOver,
	{journey.ScanDeparture, journey.StateHandedOver}:          journey.StateInTransit,
	{journey.ScanDeparture, journey.StateInTransit}:           journey.StateInTransit,
	{journey.ScanTransitArrival, journey.StateHandedOver}:     journey.StateInTransit,
	{journey.ScanTransitArrival, journey.StateInTransit}:      journey.StateInTransit,
	{journey.ScanStationArrival, journey.StateHandedOver}:     journey.StateAtStation,
	{journey.ScanStationArrival, journey.StateInTransit}:      journey.StateAtStation,
	{journey.ScanOutForDelivery, journey.StateAtStation}:      journey.StateOutForDelivery,
	{journey.ScanDelivered, journey.StateOutForDelivery}:      journey.StateDelivered,
	{journey.ScanDeliveryFailed, journey.StateOutForDelivery}: journey.StateAtStation,
}

var smClosed = map[journey.State]bool{
	journey.StateDelivered: true, journey.StateCollected: true, journey.StateReturned: true, journey.StateLost: true, journey.StateVoided: true,
}

type smLabel struct {
	ref      label.Ref
	tracking shared.TrackingNumber
	status   label.Status
	version  int64
}

type smJourney struct {
	state    journey.State
	version  int64
	lastAt   time.Time
	lastNode string
	scans    map[string]bool
}

// smEvent is one outbox row the model predicts.
type smEvent struct {
	entity, name, subject string
	version               int64
}

type smModel struct {
	labels   map[label.Ref]*smLabel
	byPkg    map[string]label.Ref
	journeys map[shared.TrackingNumber]*smJourney
	claimed  map[string]bool
	outbox   []smEvent
}

func newSMModel() *smModel {
	return &smModel{labels: map[label.Ref]*smLabel{}, byPkg: map[string]label.Ref{},
		journeys: map[shared.TrackingNumber]*smJourney{}, claimed: map[string]bool{}}
}

// clone deep-copies the model, so a command that the unit of work rolls back can be predicted on a copy
// that is simply dropped.
func (m *smModel) clone() *smModel {
	c := newSMModel()
	for k, v := range m.labels {
		l := *v
		c.labels[k] = &l
	}
	for k, v := range m.byPkg {
		c.byPkg[k] = v
	}
	for k, v := range m.journeys {
		j := *v
		j.scans = make(map[string]bool, len(v.scans))
		for id := range v.scans {
			j.scans[id] = true
		}
		c.journeys[k] = &j
	}
	for k := range m.claimed {
		c.claimed[k] = true
	}
	c.outbox = append([]smEvent(nil), m.outbox...)
	return c
}

func smPkgKey(po string, pkg int) string { return fmt.Sprintf("%s#%d", po, pkg) }

func smClaimKey(consumer, id string) string { return consumer + "|" + id }

func (m *smModel) emit(entity, name, subject string, version int64) {
	m.outbox = append(m.outbox, smEvent{entity: entity, name: name, subject: subject, version: version})
}

// smScan is the outcome of one scan on one journey.
type smScan struct {
	label string
	err   error
}

// scan applies the documented order of checks of RecordScan to a journey of the model (validation was
// decided by the caller) and appends the events an applied scan owes.
func (m *smModel) scan(tn shared.TrackingNumber, id, node string, typ journey.ScanType, at time.Time) smScan {
	j := m.journeys[tn]
	switch {
	case smClosed[j.state]:
		return smScan{"closed", journey.ErrJourneyClosed}
	case j.scans[id]:
		return smScan{"duplicate", journey.ErrDuplicateScan}
	}
	j.scans[id] = true
	j.version++
	if !j.lastAt.IsZero() && at.Before(j.lastAt) {
		return smScan{"out-of-order", journey.ErrScanOutOfOrder}
	}
	to, ok := smEdges[smEdge{typ, j.state}]
	if !ok {
		return smScan{"no-edge", shared.ErrIllegalTransition}
	}
	from := j.state
	j.state, j.lastAt, j.lastNode = to, at, node
	m.emit("journey", "PackageScanned", string(tn), j.version)
	if from == journey.StateLabelled && to == journey.StateHandedOver {
		m.emit("journey", "PackageHandedOver", string(tn), j.version)
	}
	if to == journey.StateDelivered {
		m.emit("journey", "PackageDelivered", string(tn), j.version)
	}
	return smScan{"applied", nil}
}

// predictVoid models VoidLabel: not found, the idempotent replay of a voided label, then the journey's
// Void (closed, after handover), then the reason; a refusal rolls everything back.
func (m *smModel) predictVoid(ref label.Ref, reasonOK bool) (string, error) {
	l, ok := m.labels[ref]
	switch {
	case !ok:
		return "not-found", ports.ErrNotFound
	case l.status == label.StatusVoided:
		return "replay", nil
	}
	j := m.journeys[l.tracking]
	switch {
	case smClosed[j.state]:
		return "closed", journey.ErrJourneyClosed
	case j.state != journey.StateLabelled:
		return "after-handover", journey.ErrVoidAfterHandover
	case !reasonOK:
		return "validation", shared.ErrValidation
	}
	l.status, l.version = label.StatusVoided, 2
	j.state = journey.StateVoided
	j.version++
	m.emit("label", "LabelVoided", string(ref), 2)
	return "ok", nil
}

// smFact is one fact of a consumed event.
type smFact struct {
	tn       shared.TrackingNumber
	typ      journey.ScanType
	node     string
	at       time.Time
	promote  bool
	zeroTime bool
}

// smApply is what ApplyScans returns, as the model predicts it.
type smApply struct {
	skipped                                  bool
	applied, stored, duplicates, closed, unk int
	err                                      error
}

// predictApply models ApplyScans on m (the caller drops m when err is set): claim the id, then fold each
// fact (scan id eventID:trackingNumber, node defaulting to the last applied scan's or "unknown").
func (m *smModel) predictApply(consumer, eventID string, facts []smFact) smApply {
	if m.claimed[smClaimKey(consumer, eventID)] {
		return smApply{skipped: true}
	}
	m.claimed[smClaimKey(consumer, eventID)] = true
	var r smApply
	for _, f := range facts {
		j, ok := m.journeys[f.tn]
		if !ok {
			r.unk++
			continue
		}
		if f.zeroTime {
			return smApply{err: shared.ErrValidation}
		}
		typ, node := f.typ, f.node
		if f.promote && j.state == journey.StateLabelled {
			typ = journey.ScanPickupDeparture
		}
		if node == "" {
			node = j.lastNode
		}
		if node == "" {
			node = "unknown"
		}
		switch m.scan(f.tn, eventID+":"+string(f.tn), node, typ, f.at).label {
		case "applied":
			r.applied++
		case "duplicate":
			r.duplicates++
		case "closed":
			r.closed++
		default:
			r.stored++
		}
	}
	return r
}

// predictReturn models ReturnToSender: claim, unknown, closed (acknowledged), not AT_STATION (an error the
// consumer retries: rolled back, the claim too), returned.
func (m *smModel) predictReturn(consumer, eventID string, tn shared.TrackingNumber) (string, error) {
	if m.claimed[smClaimKey(consumer, eventID)] {
		return "skipped", nil
	}
	m.claimed[smClaimKey(consumer, eventID)] = true
	j, ok := m.journeys[tn]
	switch {
	case !ok:
		return "unknown", nil
	case smClosed[j.state]:
		return "closed", nil
	case j.state != journey.StateAtStation:
		return "illegal", shared.ErrIllegalTransition
	}
	j.state = journey.StateReturned
	j.version++
	m.emit("journey", "PackageReturned", string(tn), j.version)
	return "ok", nil
}

func smExpectErr(got, want error) error {
	switch {
	case want != nil && !errors.Is(got, want):
		return fmt.Errorf("error = %w, the model says %w", got, want)
	case want == nil && got != nil:
		return fmt.Errorf("unexpected error %w", got)
	}
	return nil
}
