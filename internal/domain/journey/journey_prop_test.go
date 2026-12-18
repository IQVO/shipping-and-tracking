package journey

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// propEdge is one row of the RecordScan edge table of ADR 0002 A5, written here from the documented
// model and NOT read from next(): a scan of this type moves a journey in state from to the mapped state.
type propEdge struct {
	typ  ScanType
	from State
}

var propEdges = map[propEdge]State{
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
	// DELIVERY_FAILED goes back to the station, or to the carrier when the journey carries a choice.
	{ScanDeliveryFailed, StateOutForDelivery}: StateAtStation,
}

var (
	propScanID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,255}$`)
	propNodeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
)

var propTerminal = map[State]bool{StateDelivered: true, StateCollected: true, StateReturned: true, StateLost: true, StateVoided: true}

// propJourney drives one journey with random commands (valid and invalid) next to an independent model of
// what each command must do: the refusal it owes, the version it bumps, the state it reaches.
type propJourney struct {
	j       *Journey
	state   State
	version int64
	carrier bool
	seen    map[string]bool
	lastAt  time.Time // instant of the last applied scan
	etaAt   time.Time
	flagAt  time.Time
	failed  bool // an applied DELIVERY_FAILED scan is on the journey
	clock   time.Time
	pickup  bool
	scans   int
}

func newPropJourney(t *rapid.T) *propJourney {
	in := NewJourney{TrackingNumber: "RN0123456789ABCDEF", LabelRef: "lbl-1", PONumber: "PO-1", AssignmentID: "asg-1",
		OrderID: "ord-1", Tier: rapid.SampledFrom([]shared.Tier{shared.TierSameDay, shared.TierNextDay, shared.TierTwoDay, shared.TierStandard}).Draw(t, "tier")}
	pickup := rapid.Bool().Draw(t, "pickup")
	if pickup {
		in.PickupPointID, in.HoldUntil = "node-pnt-7", propBase.Add(7*24*time.Hour)
	}
	j, err := Start(in, propBase)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return &propJourney{j: j, state: StateLabelled, version: 1, seen: map[string]bool{}, clock: propBase, pickup: pickup}
}

var propBase = time.Date(2026, 10, 23, 8, 0, 0, 0, time.UTC)

// now advances the harness clock by a random amount, in a random zone (the aggregate stores UTC).
func (h *propJourney) now(t *rapid.T) time.Time {
	h.clock = h.clock.Add(time.Duration(rapid.IntRange(0, 30).Draw(t, "advanceMin")) * time.Minute)
	zone := time.FixedZone("z", rapid.IntRange(-12, 14).Draw(t, "zone")*3600)
	return h.clock.In(zone)
}

// settle checks one command against its model: the refusal (nil for success) and the version bump; a refusal
// that stores nothing must leave the snapshot untouched.
func (h *propJourney) settle(t *rapid.T, name string, before Snapshot, err, want error, bump int64) {
	t.Helper()
	switch {
	case want == nil && err != nil:
		t.Fatalf("%s: unexpected error %v", name, err)
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s: error = %v, want %v", name, err, want)
	}
	if h.j.Version() != before.Version+bump {
		t.Fatalf("%s: version %d -> %d, want a bump of %d", name, before.Version, h.j.Version(), bump)
	}
	if want != nil && bump == 0 && !reflect.DeepEqual(before, h.j.Snapshot()) {
		t.Fatalf("%s: refused with %v but the journey changed", name, err)
	}
	h.version += bump
}

func propExpectedEdge(typ ScanType, from State, carrier bool) (State, bool) {
	to, ok := propEdges[propEdge{typ, from}]
	if ok && typ == ScanDeliveryFailed && carrier {
		to = StateWithCarrier
	}
	return to, ok
}

// scanInput draws a scan: mostly an edge the model allows from the current state, sometimes anything,
// with ids from a small pool (duplicates) and instants around the last applied scan (out of order).
func (h *propJourney) scanInput(t *rapid.T) ScanInput {
	var legal []ScanType
	for _, typ := range AllScanTypes() {
		if _, ok := propExpectedEdge(typ, h.state, h.carrier); ok {
			legal = append(legal, typ)
		}
	}
	typeGen := rapid.SampledFrom(AllScanTypes())
	if len(legal) > 0 {
		typeGen = rapid.OneOf(rapid.SampledFrom(legal), rapid.SampledFrom(legal), rapid.SampledFrom(AllScanTypes()))
	}
	typ := typeGen.Draw(t, "type")
	if rapid.IntRange(0, 24).Draw(t, "bogusType") == 0 {
		typ = ScanType(rapid.SampledFrom([]string{"", "BOGUS", "delivered", "DELIVERED "}).Draw(t, "bogus"))
	}
	if !h.pickup && typ == ScanPointDeposited && h.state == StateOutForDelivery {
		typ = ScanDelivered // Observation O2: an applied pickup scan on a ship-to journey is unrestorable
	}
	base := h.lastAt
	if base.IsZero() {
		base = propBase
	}
	at := base.Add(time.Duration(rapid.IntRange(-180, 300).Draw(t, "deltaMin")) * time.Minute)
	if rapid.IntRange(0, 3).Draw(t, "snapAt") == 0 {
		at = propBase.Add(time.Duration(rapid.IntRange(0, 6).Draw(t, "snapH")) * time.Hour) // instants that recur: ties with an ETA
	}
	if rapid.IntRange(0, 30).Draw(t, "zeroAt") == 0 {
		at = time.Time{}
	}
	in := ScanInput{
		ID:     rapid.SampledFrom([]string{"s0", "s1", "s2", "s3", "s4", "s5", "s6", "s7"}).Draw(t, "id"),
		NodeID: rapid.SampledFrom([]string{"node-a", "node-b", "node-c"}).Draw(t, "node"),
		Type:   typ, At: at,
	}
	if rapid.IntRange(0, 20).Draw(t, "badId") == 0 {
		in.ID = rapid.SampledFrom([]string{"", "-x", "a b", strings.Repeat("a", 257), "a\x00"}).Draw(t, "badIdValue")
	}
	if rapid.IntRange(0, 20).Draw(t, "badNode") == 0 {
		in.NodeID = rapid.SampledFrom([]string{"", "_x", "n n", strings.Repeat("n", 65)}).Draw(t, "badNodeValue")
	}
	return in
}

// scanOutcome is what the model says one scan does.
type scanOutcome struct {
	err     error
	stored  bool
	applied bool
	to      State
}

func (h *propJourney) modelScan(in ScanInput) scanOutcome {
	switch {
	case !propScanID.MatchString(in.ID) || !propNodeID.MatchString(in.NodeID) || !in.Type.Valid() || in.At.IsZero():
		return scanOutcome{err: shared.ErrValidation}
	case propTerminal[h.state]:
		return scanOutcome{err: ErrJourneyClosed}
	case h.seen[in.ID]:
		return scanOutcome{err: ErrDuplicateScan}
	case !h.lastAt.IsZero() && in.At.Before(h.lastAt):
		return scanOutcome{err: ErrScanOutOfOrder, stored: true}
	case in.Type == ScanCarrierHandoff && !h.carrier:
		return scanOutcome{err: shared.ErrValidation}
	}
	to, ok := propExpectedEdge(in.Type, h.state, h.carrier)
	if !ok {
		return scanOutcome{err: shared.ErrIllegalTransition, stored: true}
	}
	return scanOutcome{stored: true, applied: true, to: to}
}

// propEventNames is the events the model owes for an applied scan.
func propEventNames(from, to State) []string {
	names := []string{"PackageScanned"}
	if from == StateLabelled && to == StateHandedOver {
		names = append(names, "PackageHandedOver")
	}
	if from == StateAtStation && to == StateWithCarrier {
		names = append(names, "PackageHandedToCarrier")
	}
	switch to {
	case StateDelivered:
		names = append(names, "PackageDelivered")
	case StateReadyForCollection:
		names = append(names, "PackageReadyForCollection")
	case StateCollected:
		names = append(names, "PackageCollected")
	}
	return names
}

func propNames(evs []shared.Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.EventName()
	}
	return out
}

// checkEvents: every event of a command names the journey, carries the version the command produced and an
// instant in UTC.
func (h *propJourney) checkEvents(t *rapid.T, evs []shared.Event) {
	t.Helper()
	for _, e := range evs {
		if e.Entity() != "journey" || e.SubjectID() != string(h.j.TrackingNumber()) || e.AggregateVersion() != h.j.Version() ||
			e.OccurredAt().Location() != time.UTC {
			t.Fatalf("event %s: entity %q subject %q v%d at %v, journey v%d", e.EventName(), e.Entity(), e.SubjectID(),
				e.AggregateVersion(), e.OccurredAt(), h.j.Version())
		}
	}
}

func (h *propJourney) scan(t *rapid.T) {
	in := h.scanInput(t)
	want := h.modelScan(in)
	before, from := h.j.Snapshot(), h.state
	res, err := h.j.RecordScan(in, h.now(t))
	var bump int64
	if want.stored {
		bump = 1
	}
	h.settle(t, "RecordScan "+string(in.Type), before, err, want.err, bump)
	if res.Changed != want.stored {
		t.Fatalf("RecordScan %s: Changed = %v, the model says %v", in.Type, res.Changed, want.stored)
	}
	if want.err != nil && len(res.Events) != 0 {
		t.Fatalf("RecordScan %s refused with %v but raised %v", in.Type, err, propNames(res.Events))
	}
	if !want.stored {
		return
	}
	h.checkEvents(t, res.Events)
	h.seen[in.ID] = true
	h.scans++
	got := h.j.Scans()
	if last := got[len(got)-1]; last.ID != in.ID || last.Applied != want.applied || !last.At.Equal(in.At) {
		t.Fatalf("stored scan = %+v, want id %s applied %v at %v", last, in.ID, want.applied, in.At)
	}
	if !want.applied {
		return
	}
	if !reflect.DeepEqual(propNames(res.Events), propEventNames(from, want.to)) {
		t.Fatalf("RecordScan %s %s->%s raised %v, want %v", in.Type, from, want.to, propNames(res.Events), propEventNames(from, want.to))
	}
	h.state, h.lastAt = want.to, in.At
	h.failed = h.failed || in.Type == ScanDeliveryFailed
}

// guardClosed models the refusal every command except a scan owes a closed journey.
func (h *propJourney) guardClosed() error {
	if propTerminal[h.state] {
		return ErrJourneyClosed
	}
	return nil
}

func (h *propJourney) exception(t *rapid.T) {
	before := h.j.Snapshot()
	evs, err := h.j.RaiseException(h.now(t))
	want := h.guardClosed()
	bump := int64(1)
	if want != nil {
		bump = 0
	}
	h.settle(t, "RaiseException", before, err, want, bump)
	if want == nil && (len(evs) != 1 || evs[0].EventName() != "PackageExceptionRaised" || h.j.State() != h.state) {
		t.Fatalf("RaiseException raised %v and left the journey %s", propNames(evs), h.j.State())
	}
	h.checkEvents(t, evs)
}

// closeWith runs one closing command and models it: it works from exactly one state.
func (h *propJourney) closeWith(t *rapid.T, name string, from, to State, run func(now time.Time) ([]shared.Event, error)) {
	before := h.j.Snapshot()
	evs, err := run(h.now(t))
	want := h.guardClosed()
	if want == nil && h.state != from {
		want = shared.ErrIllegalTransition
	}
	bump := int64(1)
	if want != nil {
		bump = 0
	}
	h.settle(t, name, before, err, want, bump)
	if want == nil {
		h.state = to
		if len(evs) != 1 {
			t.Fatalf("%s raised %v", name, propNames(evs))
		}
		h.checkEvents(t, evs)
	}
}

func (h *propJourney) returnToSender(t *rapid.T) {
	if h.pickup && h.state == StateAtStation {
		return // Observation O3: a returned pickup journey must have been READY_FOR_COLLECTION to restore
	}
	h.closeWith(t, "ReturnToSender", StateAtStation, StateReturned, func(now time.Time) ([]shared.Event, error) {
		return h.j.ReturnToSender(now, now)
	})
}

func (h *propJourney) returnUncollected(t *rapid.T) {
	h.closeWith(t, "ReturnUncollected", StateReadyForCollection, StateReturned, func(now time.Time) ([]shared.Event, error) {
		return h.j.ReturnUncollected(now, now)
	})
}

func (h *propJourney) declareLost(t *rapid.T) {
	h.closeWith(t, "DeclareLost", StateInTransit, StateLost, func(now time.Time) ([]shared.Event, error) {
		return h.j.DeclareLost(now, now)
	})
}

func (h *propJourney) void(t *rapid.T) {
	before := h.j.Snapshot()
	err := h.j.Void(h.now(t))
	want, bump := h.guardClosed(), int64(0)
	switch {
	case want != nil:
	case h.state != StateLabelled:
		want = ErrVoidAfterHandover
	default:
		bump = 1
	}
	h.settle(t, "Void", before, err, want, bump)
	if want == nil {
		h.state = StateVoided
	}
}

func (h *propJourney) assignEta(t *rapid.T) {
	start := h.clock.Add(time.Duration(rapid.IntRange(-2, 8).Draw(t, "etaStartH")) * time.Hour)
	end := start.Add(time.Duration(rapid.IntRange(-1, 4).Draw(t, "etaWidthH")) * time.Hour)
	assigned := propBase.Add(time.Duration(rapid.IntRange(0, 5).Draw(t, "etaAssignedH")) * time.Hour) // few values: equal instants recur
	if rapid.IntRange(0, 12).Draw(t, "etaZero") == 0 {
		assigned = time.Time{}
	}
	before := h.j.Snapshot()
	evs, err := h.j.AssignEta(start, end, assigned, h.now(t))
	var want error
	switch {
	case !start.Before(end) || assigned.IsZero():
		want = shared.ErrValidation
	case propTerminal[h.state]:
		want = ErrJourneyClosed
	case !h.etaAt.IsZero() && !assigned.After(h.etaAt):
		want = ErrEtaStale
	}
	bump := int64(1)
	if want != nil {
		bump = 0
	}
	h.settle(t, "AssignEta", before, err, want, bump)
	if want == nil {
		h.etaAt = assigned
		if len(evs) != 1 || !h.j.EtaStart().Equal(start) || !h.j.EtaEnd().Equal(end) || !h.j.EtaAssignedAt().Equal(assigned) {
			t.Fatalf("AssignEta stored %v..%v at %v, raised %v", h.j.EtaStart(), h.j.EtaEnd(), h.j.EtaAssignedAt(), propNames(evs))
		}
		h.checkEvents(t, evs)
	}
}

func (h *propJourney) flagPoint(t *rapid.T) {
	reason := rapid.SampledFrom([]string{"NOT_HOME", "ACCESS_PROBLEM", "NOT_HOME", "", "not_home", "OTHER"}).Draw(t, "reason")
	flagged := propBase.Add(time.Duration(rapid.IntRange(0, 5).Draw(t, "flaggedH")) * time.Hour) // few values: equal instants recur
	if rapid.IntRange(0, 12).Draw(t, "flagZero") == 0 {
		flagged = time.Time{}
	}
	before := h.j.Snapshot()
	evs, err := h.j.FlagDeliveryPoint(reason, flagged, h.now(t))
	var want error
	switch {
	case reason != "NOT_HOME" && reason != "ACCESS_PROBLEM", flagged.IsZero():
		want = shared.ErrValidation
	case propTerminal[h.state]:
		want = ErrJourneyClosed
	case !h.flagAt.IsZero() && !flagged.After(h.flagAt):
		want = ErrPointFlagStale
	}
	bump := int64(1)
	if want != nil {
		bump = 0
	}
	h.settle(t, "FlagDeliveryPoint", before, err, want, bump)
	if want == nil {
		h.flagAt = flagged
		if len(evs) != 1 || h.j.PointFlagReason() != reason || !h.j.PointFlaggedAt().Equal(flagged) {
			t.Fatalf("FlagDeliveryPoint stored %q at %v, raised %v", h.j.PointFlagReason(), h.j.PointFlaggedAt(), propNames(evs))
		}
		h.checkEvents(t, evs)
	}
}

// noteCarrier is the choice the station computes. Observation O1 (PBT.md): Restore replays every applied scan
// with the journey's CURRENT carrier flag, so a choice noted after an applied DELIVERY_FAILED (the area turned
// CARRIER_HANDOFF while the package was out for delivery) makes the saved journey unrestorable. The model
// never notes a first choice on such a journey; the use case is the one caller and does exactly that.
func (h *propJourney) noteCarrier(t *rapid.T) {
	carrierID := rapid.SampledFrom([]string{"crr-a", "crr-b", "crr-a", "crr-b", "crr-a", "", "-bad", "crr x"}).Draw(t, "carrierId")
	handoff := rapid.SampledFrom([]string{"node-h1", "node-h2", "node-h1", "node-h2", "node-h1", "", "_bad"}).Draw(t, "handoffNode")
	version := rapid.SampledFrom([]int64{1, 7, 1, 7, 1, 0}).Draw(t, "areaVersion")
	if carrierID == "" && handoff == "" && version == 0 {
		return // clearing a choice is not what the station does (same Observation O1)
	}
	valid := propNodeID.MatchString(carrierID) && propNodeID.MatchString(handoff) && version != 0
	if valid && (h.state != StateAtStation || (h.failed && !h.carrier)) {
		return
	}
	before := h.j.Snapshot()
	err := h.j.NoteCarrierChoice(carrierID, handoff, version)
	var want error
	if !valid {
		want = shared.ErrInvalidSnapshot
	}
	h.settle(t, "NoteCarrierChoice", before, err, want, 0)
	if valid {
		h.carrier = true
		if h.j.ChosenCarrierID() != carrierID || h.j.HandoffNodeID() != handoff || h.j.AreaVersion() != version {
			t.Fatalf("choice = %s %s %d", h.j.ChosenCarrierID(), h.j.HandoffNodeID(), h.j.AreaVersion())
		}
	}
}

// check holds after every step: the aggregate agrees with the model, survives a Snapshot/Restore round trip,
// keeps its scans unique and ordered, and the silence rules stay inside their documented windows.
func (h *propJourney) check(t *rapid.T) {
	j := h.j
	if j.State() != h.state || !j.State().Valid() || j.Version() != h.version || j.Version() < int64(len(j.Scans()))+1 {
		t.Fatalf("state %s v%d (model %s v%d, %d scans)", j.State(), j.Version(), h.state, h.version, len(j.Scans()))
	}
	if j.State().Terminal() != propTerminal[j.State()] || j.State().Terminal() == j.ClosedAt().IsZero() {
		t.Fatalf("state %s closedAt %v", j.State(), j.ClosedAt())
	}
	h.checkScans(t)
	snap := j.Snapshot()
	back, err := Restore(snap)
	if err != nil {
		t.Fatalf("Restore(Snapshot()) refused a journey the aggregate itself built: %v", err)
	}
	if !reflect.DeepEqual(back.Snapshot(), snap) {
		t.Fatalf("Snapshot/Restore changed the journey:\n%+v\n%+v", snap, back.Snapshot())
	}
	wantCurrent := j.State() == StateOutForDelivery && !h.etaAt.IsZero() && !h.etaAt.Before(h.lastAt)
	if j.EtaCurrent() != wantCurrent {
		t.Fatalf("EtaCurrent = %v in %s (eta assigned %v, last applied scan %v)", j.EtaCurrent(), j.State(), h.etaAt, h.lastAt)
	}
	h.checkSilence(t)
}

func (h *propJourney) checkScans(t *rapid.T) {
	var last time.Time
	ids := map[string]bool{}
	for _, s := range h.j.Scans() {
		if ids[s.ID] {
			t.Fatalf("scan id %s stored twice", s.ID)
		}
		ids[s.ID] = true
		if !s.Applied {
			continue
		}
		if s.At.Before(last) {
			t.Fatalf("applied scan %s at %v is older than the previous applied scan at %v", s.ID, s.At, last)
		}
		last = s.At
	}
	if !h.j.LastScanAt().Equal(last) {
		t.Fatalf("LastScanAt = %v, last applied scan at %v", h.j.LastScanAt(), last)
	}
}

// propWindowHours restates the silence windows of ADR 0002 A7: per tier while handed over, in transit, at a
// station or with a carrier, and 12 hours while out for delivery; every other state is not watched.
func propWindowHours(tier shared.Tier, state State) int {
	switch state {
	case StateOutForDelivery:
		return 12
	case StateHandedOver, StateInTransit, StateAtStation, StateWithCarrier:
		return map[shared.Tier]int{shared.TierSameDay: 6, shared.TierNextDay: 24, shared.TierTwoDay: 48, shared.TierStandard: 72}[tier]
	}
	return 0
}

func (h *propJourney) checkSilence(t *rapid.T) {
	j := h.j
	w := time.Duration(propWindowHours(j.Tier(), j.State())) * time.Hour
	if SilenceWindow(j.Tier(), j.State()) != w {
		t.Fatalf("SilenceWindow(%s, %s) = %v, want %v", j.Tier(), j.State(), SilenceWindow(j.Tier(), j.State()), w)
	}
	last := j.LastScanAt()
	answered := j.LastExceptionAt().IsZero() || j.LastExceptionAt().Before(last) // no NO_SCAN since the last applied scan
	far := h.clock.Add(1000 * time.Hour)
	switch {
	case w == 0 || last.IsZero():
		if j.Silent(far) {
			t.Fatalf("a %s journey with last scan %v is silent", j.State(), last)
		}
	case answered:
		// exactly at the window the journey is silent, one nanosecond before it is not
		if !j.Silent(last.Add(w)) || j.Silent(last.Add(w-time.Nanosecond)) {
			t.Fatalf("%s %s: silence must start exactly %v after %v", j.Tier(), j.State(), w, last)
		}
	default:
		if j.Silent(far) {
			t.Fatalf("a journey with an unanswered exception at %v is silent again", j.LastExceptionAt())
		}
	}
	h.checkLost(t, far)
}

func (h *propJourney) checkLost(t *rapid.T, far time.Time) {
	j := h.j
	exc := j.LastExceptionAt()
	unanswered := !exc.IsZero() && !exc.Before(j.LastScanAt())
	if j.State() != StateInTransit || !unanswered {
		if j.Lost(far) {
			t.Fatalf("Lost in %s with an exception at %v and a last scan at %v", j.State(), exc, j.LastScanAt())
		}
		return
	}
	if !j.Lost(exc.Add(48*time.Hour)) || j.Lost(exc.Add(48*time.Hour-time.Nanosecond)) {
		t.Fatalf("an exception at %v must be lost exactly 48h later", exc)
	}
}

// TestJourneyModelProp: random commands, valid and invalid, against a journey and an independent model of the
// edge table, the refusals and the version: the aggregate and the model never disagree, a refusal changes
// nothing (but the scan it stores), and every state the aggregate reaches restores from its own snapshot.
func TestJourneyModelProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		h := newPropJourney(rt)
		rt.Repeat(map[string]func(*rapid.T){
			"scan": h.scan, "scan2": h.scan, "scan3": h.scan, "scan4": h.scan, "exception": h.exception, "eta": h.assignEta,
			"flag": h.flagPoint, "carrier": h.noteCarrier, "carrier2": h.noteCarrier, "close": h.closeSometimes, "": h.check,
		})
	})
}

// closeSometimes runs one of the four closing commands in one draw out of three, so most journeys stay open long
// enough to walk the whole edge table.
func (h *propJourney) closeSometimes(t *rapid.T) {
	closers := []func(*rapid.T){h.returnToSender, h.returnUncollected, h.declareLost, h.void}
	run := rapid.IntRange(0, 2).Draw(t, "closeOneIn3") == 0
	which := rapid.SampledFrom(closers).Draw(t, "closer")
	if run {
		which(t)
	}
}

// TestApplyingTheSameScansTwiceAddsNothingProp: a replay of a scan sequence (same ids) is refused one by one
// with ErrDuplicateScan, and the journey is exactly as after the first delivery.
func TestApplyingTheSameScansTwiceAddsNothingProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		h := newPropJourney(rt)
		for i := 0; i < rapid.IntRange(1, 12).Draw(rt, "scans"); i++ {
			h.scan(rt)
		}
		if h.j.State().Terminal() {
			return
		}
		after := h.j.Snapshot()
		for _, s := range h.j.Scans() {
			_, err := h.j.RecordScan(ScanInput{ID: s.ID, NodeID: s.NodeID, Type: s.Type, At: s.At}, h.clock)
			if !errors.Is(err, ErrDuplicateScan) {
				rt.Fatalf("replaying %s = %v, want ErrDuplicateScan", s.ID, err)
			}
		}
		if !reflect.DeepEqual(after, h.j.Snapshot()) {
			rt.Fatal("a replayed scan changed the journey")
		}
	})
}
