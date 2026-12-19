package label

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

// The model-based test of the ShippingLabel aggregate: Issue (legal and every documented refusal) and
// Void (bad reason, ISSUED -> VOIDED, the illegal second void) over a small pool of labels, next to an
// independent model that predicts every field, every refusal and every event field by field.

// lmLabel is what the model knows about one issued label.
type lmLabel struct {
	in       NewLabel
	carrier  string
	issuedAt time.Time
	status   Status
	reason   string
	voidedAt time.Time
	version  int64
}

func (m *lmLabel) purpose() Purpose {
	if m.in.Purpose == "" {
		return PurposeOutbound
	}
	return m.in.Purpose
}

// snapshot is the persisted form the model predicts. The pickup point and the destination station ride
// only the LabelIssued event (ADR 0016, 0019): the persisted label carries neither (Observation O8).
func (m *lmLabel) snapshot() Snapshot {
	return Snapshot{
		Ref: m.in.Ref, TrackingNumber: m.in.TrackingNumber, PONumber: m.in.PONumber, PackageNo: m.in.PackageNo,
		AssignmentID: m.in.AssignmentID, OrderID: m.in.OrderID, Purpose: m.purpose(), ReturnAuthorizationID: m.in.ReturnAuthorizationID,
		Tier: m.in.Tier, Carrier: m.carrier, StopKey: m.in.StopKey, DestinationPostalPrefix: m.in.DestinationPostalPrefix,
		Status: m.status, IssuedAt: m.issuedAt, VoidReason: m.reason, VoidedAt: m.voidedAt, Version: m.version,
	}
}

// lmCarrier restates ADR 0002 A3 and ADR 0017: a reverse label rides ground, the two fast tiers express.
func lmCarrier(p Purpose, t shared.Tier) string {
	if p != PurposeReturn && (t == "SAME_DAY" || t == "NEXT_DAY") {
		return "RN-EXPRESS"
	}
	return "RN-GROUND"
}

type lmHarness struct {
	labels []*ShippingLabel
	models []*lmLabel
	clock  time.Time
	n      int
	cov    *modelCoverage
}

func (h *lmHarness) now(t *rapid.T) time.Time {
	h.clock = h.clock.Add(time.Duration(rapid.IntRange(0, 90).Draw(t, "advanceMin"))*time.Minute + 789*time.Nanosecond)
	return h.clock.In(time.FixedZone("z", rapid.IntRange(-12, 14).Draw(t, "zone")*3600))
}

// lmInput draws a label input from the wave-1 generator (valid, or broken in one or two documented ways),
// with a fresh ref and tracking number, an optional pickup point and an optional (sometimes bad) station.
func (h *lmHarness) lmInput(t *rapid.T) NewLabel {
	in := propLabelInput(t)
	h.n++
	if in.Ref == "lbl-1" {
		in.Ref = Ref(fmt.Sprintf("lbl-%d", h.n))
	}
	if in.TrackingNumber == "RN0123456789ABCDEF" {
		in.TrackingNumber = shared.TrackingNumber(fmt.Sprintf("RN%015d", h.n))
	}
	in.PickupPointID = rapid.SampledFrom([]string{"", "", "node-pnt-7"}).Draw(t, "pickupPoint")
	in.DestinationStationNodeID = rapid.SampledFrom([]string{"", "node-st-1", "node-st-1", "-bad", strings.Repeat("s", 65)}).Draw(t, "station")
	return in
}

func lmStationOK(s string) bool { return s == "" || propLabelID.MatchString(s) }

func (h *lmHarness) issue(t *rapid.T) {
	in := h.lmInput(t)
	l, evs, err := Issue(in, h.now(t))
	if !propLabelWant(in) || !lmStationOK(in.DestinationStationNodeID) {
		if !errors.Is(err, shared.ErrValidation) || l != nil || evs != nil {
			t.Fatalf("Issue(%+v) = %v, %v, %v; want ErrValidation, no label and no event", in, l, evs, err)
		}
		h.cov.ran("issue:refused")
		return
	}
	if err != nil {
		t.Fatalf("Issue(%+v): unexpected error %v", in, err)
	}
	m := &lmLabel{in: in, issuedAt: h.clock, status: StatusIssued, version: 1}
	m.carrier = lmCarrier(m.purpose(), in.Tier)
	ev := LabelIssued{
		Header: shared.Header{Version: 1, At: h.clock}, LabelRef: in.Ref, TrackingNumber: in.TrackingNumber, PONumber: in.PONumber,
		AssignmentID: in.AssignmentID, OrderID: in.OrderID, PackageNo: in.PackageNo, Purpose: m.purpose(),
		ReturnAuthorizationID: in.ReturnAuthorizationID, Tier: in.Tier, Carrier: m.carrier, StopKey: in.StopKey,
		DestinationPostalPrefix: in.DestinationPostalPrefix, PickupPointID: in.PickupPointID, DestinationStationNodeID: in.DestinationStationNodeID,
	}
	if !reflect.DeepEqual(evs, []shared.Event{ev}) {
		t.Fatalf("Issue raised\n%+v\nthe model says\n%+v", evs, ev)
	}
	h.labels, h.models = append(h.labels, l), append(h.models, m)
	h.cov.ran("issue:ok:" + string(m.purpose()))
}

// void draws a label of the pool and a reason (valid text or one breaking exactly one rule).
func (h *lmHarness) void(t *rapid.T) {
	if len(h.labels) == 0 {
		h.issue(t)
		return
	}
	i := rapid.IntRange(0, len(h.labels)-1).Draw(t, "label")
	reason := propReason(t)
	if rapid.IntRange(0, 2).Draw(t, "goodReason") == 0 {
		reason = rapid.SampledFrom([]string{"damaged", "carrier strike", strings.Repeat("é", MaxReason)}).Draw(t, "good")
	}
	h.doVoid(t, i, reason)
}

func (h *lmHarness) doVoid(t *rapid.T, i int, reason string) {
	l, m := h.labels[i], h.models[i]
	evs, err := l.Void(reason, h.now(t))
	var want []shared.Event
	switch {
	case !propReasonOK(reason):
		if !errors.Is(err, shared.ErrValidation) {
			t.Fatalf("Void(%q) = %v, want ErrValidation", reason, err)
		}
		h.cov.ran("void:validation")
	case m.status == StatusVoided:
		if !errors.Is(err, shared.ErrIllegalTransition) {
			t.Fatalf("a second Void(%q) = %v, want ErrIllegalTransition", reason, err)
		}
		h.cov.ran("void:illegal")
	default:
		if err != nil {
			t.Fatalf("Void(%q): unexpected error %v", reason, err)
		}
		m.status, m.reason, m.voidedAt, m.version = StatusVoided, reason, h.clock, m.version+1
		want = []shared.Event{LabelVoided{Header: shared.Header{Version: m.version, At: h.clock}, LabelRef: m.in.Ref,
			TrackingNumber: m.in.TrackingNumber, Reason: reason}}
		h.cov.ran("void:ok")
	}
	if !reflect.DeepEqual(evs, want) {
		t.Fatalf("Void(%q) raised\n%+v\nthe model says\n%+v", reason, evs, want)
	}
}

// lmView is what the getters say.
type lmView struct {
	Ref                                        Ref
	Tracking                                   shared.TrackingNumber
	PO, Assignment, Order, ReturnAuth, Carrier string
	PackageNo                                  int
	Purpose                                    Purpose
	Tier                                       shared.Tier
	StopKey, Prefix, Reason                    string
	Status                                     Status
	IssuedAt, VoidedAt                         time.Time
	Version                                    int64
}

func lmViewOf(l *ShippingLabel) lmView {
	return lmView{Ref: l.Ref(), Tracking: l.TrackingNumber(), PO: l.PONumber(), Assignment: l.AssignmentID(), Order: l.OrderID(),
		ReturnAuth: l.ReturnAuthorizationID(), Carrier: l.Carrier(), PackageNo: l.PackageNo(), Purpose: l.Purpose(), Tier: l.Tier(),
		StopKey: l.StopKey(), Prefix: l.DestinationPostalPrefix(), Reason: l.VoidReason(), Status: l.Status(),
		IssuedAt: l.IssuedAt(), VoidedAt: l.VoidedAt(), Version: l.Version()}
}

func (m *lmLabel) view() lmView {
	s := m.snapshot()
	return lmView{Ref: s.Ref, Tracking: s.TrackingNumber, PO: s.PONumber, Assignment: s.AssignmentID, Order: s.OrderID,
		ReturnAuth: s.ReturnAuthorizationID, Carrier: s.Carrier, PackageNo: s.PackageNo, Purpose: s.Purpose, Tier: s.Tier,
		StopKey: s.StopKey, Prefix: s.DestinationPostalPrefix, Reason: s.VoidReason, Status: s.Status,
		IssuedAt: s.IssuedAt, VoidedAt: s.VoidedAt, Version: s.Version}
}

// check: every label agrees with its model (snapshot and getters), restores from its own snapshot, and a
// snapshot whose instants are in another zone restores to the UTC one.
func (h *lmHarness) check(t *rapid.T) {
	for i, l := range h.labels {
		m := h.models[i]
		want := m.snapshot()
		if got := l.Snapshot(); !reflect.DeepEqual(got, want) {
			t.Fatalf("label %s\n%+v\nthe model says\n%+v", m.in.Ref, got, want)
		}
		if got := lmViewOf(l); !reflect.DeepEqual(got, m.view()) {
			t.Fatalf("getters of %s\n%+v\nthe model says\n%+v", m.in.Ref, got, m.view())
		}
		zoned := want
		zoned.IssuedAt = zoned.IssuedAt.In(time.FixedZone("z", -5*3600))
		if !zoned.VoidedAt.IsZero() {
			zoned.VoidedAt = zoned.VoidedAt.In(time.FixedZone("y", 9*3600))
		}
		for _, s := range []Snapshot{want, zoned} {
			back, err := Restore(s)
			if err != nil || !reflect.DeepEqual(back.Snapshot(), want) {
				t.Fatalf("Restore(%+v) = %v, %v; want the model's label", s, back, err)
			}
		}
		h.cov.reached(string(m.status))
	}
}

func runLabelModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(rt *rapid.T) {
		h := &lmHarness{clock: t0, cov: cov}
		rt.Repeat(map[string]func(*rapid.T){"issue": h.issue, "void": h.void, "void2": h.void, "": h.check})
	})
}

// TestLabelModelProp: random Issue and Void commands, legal and illegal, against a pool of labels and an
// independent model: every refusal is the documented error and changes nothing, every accepted command
// produces exactly the model's fields and events, and every label restores from its snapshot.
func TestLabelModelProp(t *testing.T) { runLabelModel(t, nil) }

// TestLabelModelPropCoverage is the generator check: every outcome ran and both states were reached.
func TestLabelModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	runLabelModel(t, cov)
	cov.require(t, []string{"issue:refused", "issue:ok:OUTBOUND", "issue:ok:RETURN", "void:validation", "void:illegal", "void:ok"},
		[]string{string(StatusIssued), string(StatusVoided)})
}
