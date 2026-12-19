package journey

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// jmHarness drives one journey at a time next to its model. When a journey closes, the advance action
// starts the next one (ship-to and pickup alternate), so one test case walks several lifecycles.
type jmHarness struct {
	j     *Journey
	m     *jmModel
	clock time.Time
	n     int // journeys started
	adv   int // ids minted by advance
	cov   *modelCoverage
}

func newJMHarness(t *rapid.T, cov *modelCoverage) *jmHarness {
	h := &jmHarness{clock: jmBase, cov: cov}
	h.start(t, rapid.Bool().Draw(t, "pickup"))
	return h
}

// now advances the clock by whole minutes plus 789ns (so the UTC conversion is observable) and hands
// the command the instant in a random zone; the model keeps the UTC instant.
func (h *jmHarness) now(t *rapid.T) time.Time {
	h.clock = h.clock.Add(time.Duration(rapid.IntRange(0, 30).Draw(t, "advanceMin"))*time.Minute + 789*time.Nanosecond)
	return h.clock.In(jmZone(t))
}

func jmZone(t *rapid.T) *time.Location {
	return time.FixedZone("z", rapid.IntRange(-12, 14).Draw(t, "zone")*3600)
}

func (h *jmHarness) start(t *rapid.T, pickup bool) {
	h.n++
	tier := rapid.SampledFrom([]shared.Tier{shared.TierSameDay, shared.TierNextDay, shared.TierTwoDay, shared.TierStandard}).Draw(t, "tier")
	in := NewJourney{TrackingNumber: TrackingNumber(fmt.Sprintf("RN%015d", h.n)), LabelRef: jmLabelRef, PONumber: jmPO,
		AssignmentID: jmAssignment, OrderID: jmOrder, Tier: tier}
	if pickup {
		in.PickupPointID, in.HoldUntil = jmPoint, jmHold.In(jmZone(t))
	}
	now := h.now(t)
	j, err := Start(in, now)
	if err != nil {
		t.Fatalf("Start(%+v): %v", in, err)
	}
	h.j = j
	h.m = &jmModel{tracking: in.TrackingNumber, tier: tier, pickup: pickup, startedAt: h.clock, state: StateLabelled, version: 1}
}

// jmExpect compares a command's error with the model's prediction (errors.Is for a refusal).
func jmExpect(t *rapid.T, name string, got, want error) {
	t.Helper()
	switch {
	case want != nil && !errors.Is(got, want):
		t.Fatalf("%s: error = %v, the model says %v", name, got, want)
	case want == nil && got != nil:
		t.Fatalf("%s: unexpected error %v", name, got)
	}
}

func jmEvents(t *rapid.T, name string, got, want []shared.Event) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s raised\n%+v\nthe model says\n%+v", name, got, want)
	}
}

// doScan runs one RecordScan against the model: error, Changed, events; the state is compared by check.
func (h *jmHarness) doScan(t *rapid.T, in ScanInput) {
	out := h.m.predictScan(in)
	res, err := h.j.RecordScan(in, h.now(t))
	name := "RecordScan " + string(in.Type) + " (" + out.label + ")"
	jmExpect(t, name, err, out.err)
	if res.Changed != out.stored {
		t.Fatalf("%s: Changed = %v, the model says %v", name, res.Changed, out.stored)
	}
	var want []shared.Event
	if out.stored {
		h.m.store(in, out.applied)
	}
	if out.applied {
		want = h.m.applyScan(in, out.to, h.clock)
	}
	jmEvents(t, name, res.Events, want)
	h.cov.ran("scan:" + out.label)
}

// scan draws any scan: mostly an edge the model allows, sometimes any type or a bogus one, ids from a
// small pool (duplicates), instants around the last applied scan (out of order, equal), rare bad fields.
func (h *jmHarness) scan(t *rapid.T) {
	var legal []ScanType
	for _, typ := range AllScanTypes() {
		if _, ok := jmEdges[jmEdge{typ, h.m.state}]; ok {
			legal = append(legal, typ)
		}
	}
	gen := rapid.SampledFrom(AllScanTypes())
	if len(legal) > 0 {
		gen = rapid.OneOf(rapid.SampledFrom(legal), rapid.SampledFrom(legal), gen)
	}
	typ := gen.Draw(t, "type")
	if rapid.IntRange(0, 24).Draw(t, "bogusType") == 0 {
		typ = ScanType(rapid.SampledFrom([]string{"", "BOGUS", "delivered", "DELIVERED "}).Draw(t, "bogus"))
	}
	if !h.m.pickup && typ == ScanPointDeposited && h.m.state == StateOutForDelivery {
		typ = ScanDelivered // Observation O2: an applied pickup scan on a ship-to journey is unrestorable
	}
	in := ScanInput{
		ID:     rapid.SampledFrom([]string{"s0", "s1", "s2", "s3", "s4", "s5", "s6", "s7"}).Draw(t, "id"),
		NodeID: rapid.SampledFrom([]string{"node-a", "node-b", "node-c"}).Draw(t, "node"),
		Type:   typ, At: h.scanAt(t),
		DestinationPostalPrefix: rapid.SampledFrom([]string{"013", "", "9"}).Draw(t, "prefix"),
		ProofCode:               rapid.SampledFrom([]string{"", "PC-1"}).Draw(t, "proof"),
	}
	if rapid.IntRange(0, 20).Draw(t, "badId") == 0 {
		in.ID = rapid.SampledFrom([]string{"", "-x", "a b", strings.Repeat("a", 257), "a\x00", strings.Repeat("a", 256)}).Draw(t, "badIdValue")
	}
	if rapid.IntRange(0, 20).Draw(t, "badNode") == 0 {
		in.NodeID = rapid.SampledFrom([]string{"", "_x", "n n", strings.Repeat("n", 65), strings.Repeat("n", 64)}).Draw(t, "badNodeValue")
	}
	h.doScan(t, in)
}

// scanAt draws an instant around the last applied scan: before (out of order), equal, after; sometimes
// an instant that recurs (ties with an ETA), rarely the zero time; in a random zone.
func (h *jmHarness) scanAt(t *rapid.T) time.Time {
	base := h.m.lastAt
	if base.IsZero() {
		base = jmBase
	}
	at := base.Add(time.Duration(rapid.IntRange(-180, 300).Draw(t, "deltaMin")) * time.Minute)
	switch rapid.IntRange(0, 30).Draw(t, "atShape") {
	case 0:
		return time.Time{}
	case 1, 2:
		at = base.Add(-time.Nanosecond)
	case 3, 4:
		at = base
	case 5, 6, 7:
		at = jmBase.Add(time.Duration(rapid.IntRange(0, 6).Draw(t, "snapH")) * time.Hour)
	case 8, 9:
		at = h.clock // the instant of the last command: a scan at the very instant of a NO_SCAN exception
	}
	return at.In(jmZone(t))
}

func (h *jmHarness) exception(t *rapid.T) {
	evs, err := h.j.RaiseException(h.now(t))
	label, want := "ok", error(nil)
	if jmTerminal[h.m.state] {
		label, want = "closed", ErrJourneyClosed
	}
	jmExpect(t, "RaiseException", err, want)
	var wantEvs []shared.Event
	if want == nil {
		h.m.exceptAt = h.clock
		h.m.version++
		wantEvs = []shared.Event{PackageExceptionRaised{Header: h.m.header(h.clock), TrackingNumber: h.m.tracking,
			AssignmentID: jmAssignment, OrderID: jmOrder, Reason: "NO_SCAN", RaisedAt: h.clock}}
	}
	jmEvents(t, "RaiseException", evs, wantEvs)
	h.cov.ran("exception:" + label)
}

// closeWith runs one closing command (ReturnToSender, ReturnUncollected, DeclareLost) with a business
// instant before now, and models its event.
func (h *jmHarness) closeWith(t *rapid.T, name string, from, to State,
	run func(at, now time.Time) ([]shared.Event, error), event func(at time.Time) shared.Event) {
	now := h.now(t)
	at := h.clock.Add(-time.Duration(rapid.IntRange(1, 120).Draw(t, "closeAtMin")) * time.Minute).In(jmZone(t))
	label, want := h.m.predictClose(from)
	evs, err := run(at, now)
	jmExpect(t, name, err, want)
	var wantEvs []shared.Event
	if want == nil {
		h.m.close(to, h.clock)
		wantEvs = []shared.Event{event(jmUTC(at))}
	}
	jmEvents(t, name, evs, wantEvs)
	h.cov.ran(name + ":" + label)
}

func (h *jmHarness) returnToSender(t *rapid.T) {
	if h.m.pickup && h.m.state == StateAtStation {
		return // Observation O3: a returned pickup journey must have been READY_FOR_COLLECTION to restore
	}
	h.closeWith(t, "return", StateAtStation, StateReturned, h.j.ReturnToSender, func(at time.Time) shared.Event {
		return PackageReturned{Header: h.m.header(h.clock), TrackingNumber: h.m.tracking, OrderID: jmOrder, ReturnedAt: at}
	})
}

func (h *jmHarness) returnUncollected(t *rapid.T) {
	h.closeWith(t, "uncollected", StateReadyForCollection, StateReturned, h.j.ReturnUncollected, func(at time.Time) shared.Event {
		return PackageReturned{Header: h.m.header(h.clock), TrackingNumber: h.m.tracking, OrderID: jmOrder, ReturnedAt: at, Reason: "UNCOLLECTED"}
	})
}

func (h *jmHarness) declareLost(t *rapid.T) {
	h.closeWith(t, "lost", StateInTransit, StateLost, h.j.DeclareLost, func(at time.Time) shared.Event {
		return PackageLost{Header: h.m.header(h.clock), TrackingNumber: h.m.tracking, OrderID: jmOrder, DeclaredAt: at}
	})
}

func (h *jmHarness) void(t *rapid.T) {
	label, want := h.m.predictVoid()
	err := h.j.Void(h.now(t))
	jmExpect(t, "Void", err, want)
	if want == nil {
		h.m.close(StateVoided, h.clock)
	}
	h.cov.ran("void:" + label)
}

// closeSometimes runs one of the four closing commands in one draw out of three, so most journeys stay
// open long enough to walk the whole edge table; on a closed journey it always runs (each must be refused).
func (h *jmHarness) closeSometimes(t *rapid.T) {
	closers := []func(*rapid.T){h.returnToSender, h.returnUncollected, h.declareLost, h.void}
	run := rapid.IntRange(0, 2).Draw(t, "closeOneIn3") == 0 || jmTerminal[h.m.state]
	which := rapid.SampledFrom(closers).Draw(t, "closer")
	if run {
		which(t)
	}
}

func (h *jmHarness) doEta(t *rapid.T, start, end, assigned time.Time) {
	label, want := h.m.predictEta(start, end, assigned)
	evs, err := h.j.AssignEta(start, end, assigned, h.now(t))
	jmExpect(t, "AssignEta", err, want)
	var wantEvs []shared.Event
	if want == nil {
		h.m.etaStart, h.m.etaEnd, h.m.etaAt = jmUTC(start), jmUTC(end), jmUTC(assigned)
		h.m.version++
		wantEvs = []shared.Event{PackageEtaWindowAssigned{Header: h.m.header(h.clock), TrackingNumber: h.m.tracking,
			AssignmentID: jmAssignment, OrderID: jmOrder, EtaStart: h.m.etaStart, EtaEnd: h.m.etaEnd, AssignedAt: h.m.etaAt}}
	}
	jmEvents(t, "AssignEta", evs, wantEvs)
	h.cov.ran("eta:" + label)
}

// assignEta draws a window (sometimes empty or inverted) and an assignedAt from few values, so equal
// instants (stale) recur; zero values are rare.
func (h *jmHarness) assignEta(t *rapid.T) {
	z := jmZone(t)
	start := h.clock.Add(time.Duration(rapid.IntRange(-2, 8).Draw(t, "etaStartH")) * time.Hour).In(z)
	end := start.Add(time.Duration(rapid.IntRange(-1, 4).Draw(t, "etaWidthH")) * time.Hour)
	assigned := jmBase.Add(time.Duration(rapid.IntRange(0, 5).Draw(t, "etaAssignedH")) * time.Hour).In(z)
	switch rapid.IntRange(0, 15).Draw(t, "etaZero") {
	case 0:
		assigned = time.Time{}
	case 1:
		start = time.Time{}
	case 2:
		end = time.Time{}
	}
	h.doEta(t, start, end, assigned)
}

func (h *jmHarness) doFlag(t *rapid.T, reason string, flagged time.Time) {
	label, want := h.m.predictFlag(reason, flagged)
	evs, err := h.j.FlagDeliveryPoint(reason, flagged, h.now(t))
	jmExpect(t, "FlagDeliveryPoint", err, want)
	var wantEvs []shared.Event
	if want == nil {
		h.m.flagReason, h.m.flagAt = reason, jmUTC(flagged)
		h.m.version++
		wantEvs = []shared.Event{PackageDeliveryPointFlagged{Header: h.m.header(h.clock), TrackingNumber: h.m.tracking,
			AssignmentID: jmAssignment, OrderID: jmOrder, Reason: reason, FlaggedAt: h.m.flagAt}}
	}
	jmEvents(t, "FlagDeliveryPoint", evs, wantEvs)
	h.cov.ran("flag:" + label)
}

func (h *jmHarness) flagPoint(t *rapid.T) {
	reason := rapid.SampledFrom([]string{"NOT_HOME", "ACCESS_PROBLEM", "NOT_HOME", "", "not_home", "OTHER"}).Draw(t, "reason")
	flagged := jmBase.Add(time.Duration(rapid.IntRange(0, 5).Draw(t, "flaggedH")) * time.Hour).In(jmZone(t))
	if rapid.IntRange(0, 12).Draw(t, "flagZero") == 0 {
		flagged = time.Time{}
	}
	h.doFlag(t, reason, flagged)
}

// noteCarrier is the choice the station computes (ADR 0015). It raises no event and does not bump the
// version. Observation O1 (PBT.md): Restore replays every applied scan with the CURRENT carrier flag, so
// a first choice after an applied DELIVERY_FAILED, or clearing a choice, makes the journey unrestorable;
// the model never does either (the use case only notes a choice at AT_STATION).
func (h *jmHarness) noteCarrier(t *rapid.T) {
	carrierID := rapid.SampledFrom([]string{"crr-a", "crr-b", "crr-a", "crr-b", "", "-bad", "crr x", strings.Repeat("c", 65)}).Draw(t, "carrierId")
	handoff := rapid.SampledFrom([]string{"node-h1", "node-h2", "node-h1", "", "_bad"}).Draw(t, "handoffNode")
	version := rapid.SampledFrom([]int64{1, 7, 1, 7, 0}).Draw(t, "areaVersion")
	h.doCarrier(t, carrierID, handoff, version)
}

func (h *jmHarness) doCarrier(t *rapid.T, carrierID, handoff string, version int64) {
	if carrierID == "" && handoff == "" && version == 0 {
		return // clearing a choice: Observation O1
	}
	valid := jmValidID(carrierID, 64) && jmValidID(handoff, 64) && version != 0
	if valid && (h.m.state != StateAtStation || (h.m.failed && !h.m.carrier())) {
		return // Observation O1 / the use case's own precondition
	}
	err := h.j.NoteCarrierChoice(carrierID, handoff, version)
	label, want := "ok", error(nil)
	if !valid {
		label, want = "invalid", shared.ErrInvalidSnapshot
	}
	jmExpect(t, "NoteCarrierChoice", err, want)
	if valid {
		h.m.carrierID, h.m.handoff, h.m.areaVersion = carrierID, handoff, version
	}
	h.cov.ran("carrier:" + label)
}

// startInvalid: Start refuses an input that breaks one documented rule with ErrValidation and no journey.
func (h *jmHarness) startInvalid(t *rapid.T) {
	in := NewJourney{TrackingNumber: "RN-X", LabelRef: jmLabelRef, PONumber: jmPO, AssignmentID: jmAssignment, OrderID: jmOrder, Tier: shared.TierStandard}
	bad := rapid.SampledFrom([]string{"", "-x", "a b", strings.Repeat("a", 65)}).Draw(t, "badValue")
	switch rapid.IntRange(0, 7).Draw(t, "badField") {
	case 0:
		in.TrackingNumber = TrackingNumber(bad)
	case 1:
		in.LabelRef = bad
	case 2:
		in.PONumber = bad
	case 3:
		in.AssignmentID = bad
	case 4:
		in.OrderID = bad
	case 5:
		in.Tier = shared.Tier(rapid.SampledFrom([]string{"", "FAST", "same_day"}).Draw(t, "badTier"))
	case 6:
		in.PickupPointID, in.HoldUntil = rapid.SampledFrom([]string{"-x", "a b", strings.Repeat("p", 65)}).Draw(t, "badPoint"), jmHold
	default:
		in.PickupPointID = jmPoint // a pickup journey without a hold deadline
	}
	j, err := Start(in, h.clock)
	if !errors.Is(err, shared.ErrValidation) || j != nil {
		t.Fatalf("Start(%+v) = %v, %v; want ErrValidation and no journey", in, j, err)
	}
	h.cov.ran("start:refused")
}

// TestJourneyModelProp: random commands, legal and illegal, against a journey and an independent model of
// the edge table, the refusals, the version, every field and every event: the aggregate and the model never
// disagree, a refusal changes nothing (but the scan it stores), and every state restores from its own
// snapshot (also when every instant of the snapshot is in another zone).
func TestJourneyModelProp(t *testing.T) { runJourneyModel(t, nil) }

// TestJourneyModelPropCoverage is the generator check of TestJourneyModelProp: every command outcome ran
// and every one of the twelve states was reached. Two pooled rapid.Check runs keep it stable at the
// default 100 checks (gremlins runs the tests without -rapid.checks).
func TestJourneyModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 2 {
		runJourneyModel(t, cov)
	}
	states := make([]string, 0, len(jmAllStates))
	for _, s := range jmAllStates {
		states = append(states, string(s))
	}
	cov.require(t, jmOutcomes, states)
}

var jmOutcomes = []string{
	"scan:validation", "scan:closed", "scan:duplicate", "scan:out-of-order", "scan:handoff-without-choice",
	"scan:no-edge", "scan:applied", "exception:ok", "exception:closed",
	"return:ok", "return:illegal", "return:closed", "uncollected:ok", "uncollected:illegal", "uncollected:closed",
	"lost:ok", "lost:illegal", "lost:closed", "void:ok", "void:after-handover", "void:closed",
	"eta:ok", "eta:validation", "eta:closed", "eta:stale", "flag:ok", "flag:validation", "flag:closed", "flag:stale",
	"carrier:ok", "carrier:invalid", "start:refused", "advance:next-journey",
}

func runJourneyModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(rt *rapid.T) {
		h := newJMHarness(rt, cov)
		rt.Repeat(map[string]func(*rapid.T){
			"scan": h.scan, "scan2": h.scan, "scan3": h.scan, "exception": h.exception, "eta": h.assignEta,
			"flag": h.flagPoint, "carrier": h.noteCarrier, "close": h.closeSometimes, "startInvalid": h.startInvalid,
			"advance": h.advance, "advance2": h.advance, "advance3": h.advance, "advance4": h.advance,
			"": h.check,
		})
	})
}
