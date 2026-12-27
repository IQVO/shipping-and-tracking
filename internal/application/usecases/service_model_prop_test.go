package usecases_test

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/shipping-and-tracking/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/shipping-and-tracking/internal/adapters/outbound/kafka"
	"github.com/claudioed/shipping-and-tracking/internal/adapters/outbound/memory"
	"github.com/claudioed/shipping-and-tracking/internal/application/ports"
	"github.com/claudioed/shipping-and-tracking/internal/application/usecases"
	"github.com/claudioed/shipping-and-tracking/internal/application/views"
	"github.com/claudioed/shipping-and-tracking/internal/domain/journey"
	"github.com/claudioed/shipping-and-tracking/internal/domain/label"
	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// smHarness drives the real use cases over the in-memory store (atomic unit of work) next to smModel.
// The Idempotency-Key middleware of the REST adapter needs Postgres (pgx transaction), so the idempotency
// this test checks is the application's own: a redelivered CloudEvents id is skipped and publishes
// nothing, a second void answers the voided label and publishes nothing, a second label for the same
// package is ErrLabelAlreadyIssued.
type smHarness struct {
	store *memory.Store
	clock *memory.Clock
	deps  usecases.Deps
	m     *smModel
	tns   []shared.TrackingNumber // issued tracking numbers in order
	refs  []label.Ref
	evN   int
	last  func(*rapid.T) // re-sends the previous REST scan (retry)
	cov   *modelCoverage
}

func newSMHarness(cov *modelCoverage) *smHarness {
	s := memory.NewStore()
	gw := memory.NewShipToGateway()
	gw.Put("ord-1", sampleAddress())
	h := &smHarness{store: s, clock: memory.NewClock(t0), m: newSMModel(), cov: cov}
	h.deps = usecases.Deps{
		Labels: s.Labels(), Snapshots: s.Snapshots(), Journeys: s.Journeys(), Catalog: s.Catalog(), Inbox: s.Inbox(),
		Outbox: s.Outbox(), UoW: s.UnitOfWork(), Clock: h.clock, IDs: &memory.SequentialIDs{}, ShipTo: gw,
		Sealer: memory.MarkSealer{}, StopKeys: memory.HashKeyer{}, NodeDestinations: s.NodeDestinations(), Holds: s.Holds(),
	}
	return h
}

func (h *smHarness) tick(t *rapid.T) {
	h.clock.Advance(time.Duration(rapid.IntRange(1, 45).Draw(t, "tickMin")) * time.Minute)
}

// pickTN draws an issued tracking number, or (one in eight) one nobody issued.
func (h *smHarness) pickTN(t *rapid.T) shared.TrackingNumber {
	if len(h.tns) == 0 || rapid.IntRange(0, 7).Draw(t, "unknownTN") == 0 {
		return "RN-NOBODY"
	}
	return rapid.SampledFrom(h.tns).Draw(t, "tn")
}

// checkOutbox compares the events appended since before with the model's prediction (entity, name,
// subject, version) and, on the wire, with what the real Encoder writes and cloudevents.Decode reads:
// CloudEvents 1.0 type com.retailnetwork.logistics.shipping-and-tracking.<entity>.<name>, subject the id.
func (h *smHarness) checkOutbox(t *rapid.T, name string, before int) {
	t.Helper()
	evs := h.store.Outbox().Events()[before:]
	want := h.m.outbox[before:]
	got := make([]smEvent, len(evs))
	for i, e := range evs {
		got[i] = smEvent{entity: e.Entity(), name: e.EventName(), subject: e.SubjectID(), version: e.AggregateVersion()}
	}
	if !reflect.DeepEqual(got, append([]smEvent{}, want...)) {
		t.Fatalf("%s published %+v, the model says %+v", name, got, want)
	}
	enc := &kafka.Encoder{NewID: func() string { return "00000000-0000-4000-8000-000000000001" }}
	msgs, err := enc.Encode(evs...)
	if err != nil {
		t.Fatalf("%s: encode: %v", name, err)
	}
	for i, msg := range msgs {
		ce, err := cloudevents.Decode(msg.Value)
		if err != nil {
			t.Fatalf("%s: event %d does not decode: %v", name, i, err)
		}
		wantType := "com.retailnetwork.logistics.shipping-and-tracking." + want[i].entity + "." + want[i].name
		if ce.SpecVersion() != "1.0" || ce.Type() != wantType || ce.Subject() != want[i].subject || !ce.Time().Equal(h.clock.Now()) {
			t.Fatalf("%s: wire event %s %s %s %v, want %s %s at %v", name, ce.SpecVersion(), ce.Type(), ce.Subject(), ce.Time(),
				wantType, want[i].subject, h.clock.Now())
		}
	}
}

// commit settles one use case predicted on a clone of the model: the clone replaces the model when the
// model predicts success or a refusal the use case commits (keep: a scan RecordScan stored without moving
// the state); any other refusal is rolled back by the atomic unit of work. Then the error and the outbox
// are compared.
func (h *smHarness) commit(t *rapid.T, name string, next *smModel, got, want error, keep bool) {
	t.Helper()
	if err := smExpectErr(got, want); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	before := len(h.m.outbox)
	if want == nil || keep {
		h.m = next
	}
	h.checkOutbox(t, name, before)
}

func (h *smHarness) issue(t *rapid.T) {
	h.tick(t)
	cmd := usecases.IssueLabelCmd{
		PONumber: rapid.SampledFrom([]string{"PO-1", "PO-2", "PO-3"}).Draw(t, "po"), PackageNo: rapid.IntRange(1, 2).Draw(t, "pkg"),
		AssignmentID: "asg-1", OrderID: rapid.SampledFrom([]string{"ord-1", "ord-1", "ord-1", "ord-404"}).Draw(t, "order"),
		Tier: rapid.SampledFrom([]shared.Tier{shared.TierSameDay, shared.TierNextDay, shared.TierTwoDay, shared.TierStandard}).Draw(t, "tier"),
	}
	switch rapid.IntRange(0, 9).Draw(t, "badIssue") {
	case 0:
		cmd.PackageNo = rapid.SampledFrom([]int{0, -1, label.MaxPackageNo + 1}).Draw(t, "badPkg")
	case 1:
		cmd.Tier = "FAST"
	}
	next := h.m.clone()
	label, want := h.predictIssue(cmd)
	v, err := usecases.NewIssueLabel(h.deps).Execute(context.Background(), cmd)
	if want == nil {
		h.acceptIssue(t, next, cmd, v)
	}
	h.commit(t, "IssueLabel", next, err, want, false)
	h.cov.ran("issue:" + label)
}

func (h *smHarness) predictIssue(cmd usecases.IssueLabelCmd) (string, error) {
	tierOK := cmd.Tier == shared.TierSameDay || cmd.Tier == shared.TierNextDay || cmd.Tier == shared.TierTwoDay || cmd.Tier == shared.TierStandard
	switch {
	case cmd.PackageNo < 1 || cmd.PackageNo > label.MaxPackageNo || !tierOK:
		return "validation", shared.ErrValidation
	case h.m.byPkg[smPkgKey(cmd.PONumber, cmd.PackageNo)] != "":
		return "already-issued", label.ErrLabelAlreadyIssued
	case cmd.OrderID != "ord-1":
		return "unknown-order", shared.ErrValidation
	}
	return "ok", nil
}

// acceptIssue checks the answer of an accepted IssueLabel (fresh ids, the carrier of the tier) and adds
// the label and its LABELLED journey to the next model.
func (h *smHarness) acceptIssue(t *rapid.T, next *smModel, cmd usecases.IssueLabelCmd, lv views.Label) {
	ref, tn := label.Ref(lv.LabelRef), shared.TrackingNumber(lv.TrackingNumber)
	if ref == "" || tn == "" || h.m.labels[ref] != nil || h.m.journeys[tn] != nil {
		t.Fatalf("IssueLabel answered ids %q %q that are empty or not fresh", ref, tn)
	}
	carrier := "RN-GROUND"
	if cmd.Tier == shared.TierSameDay || cmd.Tier == shared.TierNextDay {
		carrier = "RN-EXPRESS"
	}
	if lv.Status != "ISSUED" || lv.Carrier != carrier || lv.PONumber != cmd.PONumber || lv.PackageNo != cmd.PackageNo ||
		lv.Tier != string(cmd.Tier) || lv.OrderID != cmd.OrderID || !lv.IssuedAt.Equal(h.clock.Now()) {
		t.Fatalf("IssueLabel answered %+v for %+v", lv, cmd)
	}
	next.labels[ref] = &smLabel{ref: ref, tracking: tn, status: label.StatusIssued, version: 1}
	next.byPkg[smPkgKey(cmd.PONumber, cmd.PackageNo)] = ref
	next.journeys[tn] = &smJourney{state: journey.StateLabelled, version: 1, scans: map[string]bool{}}
	next.emit("label", "LabelIssued", string(ref), 1)
	h.tns, h.refs = append(h.tns, tn), append(h.refs, ref)
}

func (h *smHarness) void(t *rapid.T) {
	ref := label.Ref("lbl-404")
	if len(h.refs) > 0 && rapid.IntRange(0, 7).Draw(t, "unknownRef") != 0 {
		ref = rapid.SampledFrom(h.refs).Draw(t, "ref")
	}
	reason := rapid.SampledFrom([]string{"damaged", "vendor cancelled", "", " padded"}).Draw(t, "reason")
	h.doVoid(t, ref, reason)
}

func (h *smHarness) doVoid(t *rapid.T, ref label.Ref, reason string) {
	h.tick(t)
	next := h.m.clone()
	outcome, want := next.predictVoid(ref, reason != "" && reason == strings.TrimSpace(reason))
	v, err := usecases.NewVoidLabel(h.deps).Execute(context.Background(), ref, reason)
	if want == nil {
		lv, ok := v.(views.Label)
		if !ok || lv.LabelRef != string(ref) || lv.Status != "VOIDED" || lv.VoidedAt == nil {
			t.Fatalf("VoidLabel(%s) answered %+v (%s)", ref, v, outcome)
		}
	}
	h.commit(t, "VoidLabel", next, err, want, false)
	h.cov.ran("void:" + outcome)
}

// recordScan sends one REST scan; types are mostly legal from the journey's state.
func (h *smHarness) recordScan(t *rapid.T) {
	tn := h.pickTN(t)
	typ := h.drawType(t, tn)
	id := rapid.SampledFrom([]string{"rs-1", "rs-2", "rs-3", "rs-4", "rs-5", "rs-6"}).Draw(t, "scanId")
	if rapid.IntRange(0, 15).Draw(t, "badScanId") == 0 {
		id = "-bad"
	}
	h.doRecordScan(t, tn, id, typ, h.drawAt(t, tn))
}

func (h *smHarness) drawType(t *rapid.T, tn shared.TrackingNumber) journey.ScanType {
	all := []journey.ScanType{journey.ScanShipmentConfirmed, journey.ScanPickupDeparture, journey.ScanDeparture, journey.ScanTransitArrival,
		journey.ScanStationArrival, journey.ScanOutForDelivery, journey.ScanDelivered, journey.ScanDeliveryFailed, journey.ScanCarrierHandoff}
	var legal []journey.ScanType
	if j := h.m.journeys[tn]; j != nil {
		for _, typ := range all {
			if _, ok := smEdges[smEdge{typ, j.state}]; ok {
				legal = append(legal, typ)
			}
		}
	}
	if len(legal) > 0 && rapid.IntRange(0, 2).Draw(t, "legalType") != 0 {
		return rapid.SampledFrom(legal).Draw(t, "type")
	}
	return rapid.SampledFrom(all).Draw(t, "anyType")
}

// drawAt is an instant around the journey's last applied scan: mostly after, sometimes before or equal.
func (h *smHarness) drawAt(t *rapid.T, tn shared.TrackingNumber) time.Time {
	base := t0
	if j := h.m.journeys[tn]; j != nil && !j.lastAt.IsZero() {
		base = j.lastAt
	}
	return base.Add(time.Duration(rapid.IntRange(-60, 240).Draw(t, "atMin")) * time.Minute)
}

// retry re-sends the previous REST scan with the same id: the journey owes ErrDuplicateScan (or closed).
func (h *smHarness) retry(t *rapid.T) {
	if h.last == nil {
		h.recordScan(t)
		return
	}
	h.last(t)
}

func (h *smHarness) doRecordScan(t *rapid.T, tn shared.TrackingNumber, id string, typ journey.ScanType, at time.Time) {
	h.last = func(t *rapid.T) { h.doRecordScan(t, tn, id, typ, at) }
	h.tick(t)
	next := h.m.clone()
	outcome := smScan{"not-found", ports.ErrNotFound}
	switch {
	case next.journeys[tn] == nil:
	case typ == journey.ScanCarrierHandoff:
		outcome = smScan{"handoff-without-area", shared.ErrValidation}
	case id == "-bad":
		outcome = smScan{"validation", shared.ErrValidation}
	default:
		outcome = next.scan(tn, id, "node-r", typ, at)
	}
	_, err := usecases.NewRecordScan(h.deps).Execute(context.Background(), usecases.RecordScanCmd{
		TrackingNumber: tn, ScanID: id, NodeID: "node-r", Type: typ, At: at})
	h.commit(t, "RecordScan "+string(typ), next, err, outcome.err, outcome.label == "out-of-order" || outcome.label == "no-edge")
	h.cov.ran("scan:" + outcome.label)
}

// applyScans consumes one event of one or two facts with an id from a small pool (redeliveries), a fresh
// id, or (rarely) a fact with no instant (a validation error that rolls the claim back).
func (h *smHarness) applyScans(t *rapid.T) {
	id := rapid.SampledFrom([]string{"ev-1", "ev-2", "ev-3", "fresh", "fresh"}).Draw(t, "eventId")
	if id == "fresh" {
		h.evN++
		id = fmt.Sprintf("ev-f%d", h.evN)
	}
	n := rapid.IntRange(1, 2).Draw(t, "facts")
	facts := make([]smFact, n)
	for i := range facts {
		tn := h.pickTN(t)
		if i == 1 && rapid.Bool().Draw(t, "sameTN") {
			tn = facts[0].tn // the same package twice in one event: the second is a duplicate
		}
		facts[i] = smFact{tn: tn, typ: h.drawType(t, tn), node: rapid.SampledFrom([]string{"", "node-k"}).Draw(t, "factNode"),
			at: h.drawAt(t, tn), promote: rapid.Bool().Draw(t, "promote"), zeroTime: rapid.IntRange(0, 15).Draw(t, "zeroAt") == 0}
		if facts[i].typ == journey.ScanCarrierHandoff {
			facts[i].typ = journey.ScanDeparture // consumers never produce a handoff fact
		}
	}
	h.doApply(t, "lmd-scans", id, facts)
}

func (h *smHarness) doApply(t *rapid.T, consumer, id string, facts []smFact) {
	h.tick(t)
	next := h.m.clone()
	want := next.predictApply(consumer, id, facts)
	cmd := usecases.ApplyScansCmd{Consumer: consumer, EventID: id}
	for _, f := range facts {
		at := f.at
		if f.zeroTime {
			at = time.Time{}
		}
		cmd.Facts = append(cmd.Facts, usecases.Fact{TrackingNumber: f.tn, NodeID: f.node, Type: f.typ, At: at, PickupIfLabelled: f.promote})
	}
	res, err := usecases.NewApplyScans(h.deps).Execute(context.Background(), cmd)
	h.commit(t, "ApplyScans "+id, next, err, want.err, false)
	if want.err != nil {
		h.cov.ran("apply:validation")
		return
	}
	wantRes := usecases.ApplyResult{Skipped: want.skipped, Applied: want.applied, Stored: want.stored, Duplicates: want.duplicates,
		Closed: want.closed, Unknown: want.unk}
	if res != wantRes {
		t.Fatalf("ApplyScans %s = %+v, the model says %+v", id, res, wantRes)
	}
	for _, o := range smApplyOutcomes(wantRes) {
		h.cov.ran("apply:" + o)
	}
}

func smApplyOutcomes(r usecases.ApplyResult) []string {
	var out []string
	for name, n := range map[string]int{"applied": r.Applied, "stored": r.Stored, "duplicate": r.Duplicates, "closed": r.Closed, "unknown": r.Unknown} {
		if n > 0 {
			out = append(out, name)
		}
	}
	if r.Skipped {
		out = append(out, "skipped")
	}
	sort.Strings(out)
	return out
}

func (h *smHarness) returnToSender(t *rapid.T) {
	id := rapid.SampledFrom([]string{"rt-1", "rt-2", "fresh"}).Draw(t, "returnId")
	if id == "fresh" {
		h.evN++
		id = fmt.Sprintf("rt-f%d", h.evN)
	}
	h.doReturn(t, id, h.pickTN(t))
}

func (h *smHarness) doReturn(t *rapid.T, id string, tn shared.TrackingNumber) {
	h.tick(t)
	next := h.m.clone()
	outcome, want := next.predictReturn("lmd-returns", id, tn)
	res, err := usecases.NewReturnToSender(h.deps).Execute(context.Background(),
		usecases.ReturnCmd{Consumer: "lmd-returns", EventID: id, TrackingNumber: tn, ReturnedAt: h.clock.Now().Add(-time.Minute)})
	h.commit(t, "ReturnToSender", next, err, want, false)
	if want == nil {
		wantRes := usecases.ReturnResult{Skipped: outcome == "skipped", Returned: outcome == "ok", Unknown: outcome == "unknown", Closed: outcome == "closed"}
		if res != wantRes {
			t.Fatalf("ReturnToSender = %+v, the model says %+v", res, wantRes)
		}
	}
	h.cov.ran("return:" + outcome)
}
