package label

import (
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"pgregory.net/rapid"

	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

var (
	propLabelID     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)
	propLabelStop   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	propLabelPrefix = regexp.MustCompile(`^[0-9A-Z]{1,16}$`)
)

// propLabelInput draws a valid input (outbound or return, any tier) and, half of the time, breaks one or two
// fields with a value the rules refuse (or, for the purpose, with a cross-purpose field). propLabelWant says
// whether the documented rules accept the result (restated below with regular expressions, not read from checkNew).
func propLabelInput(rt *rapid.T) NewLabel {
	in := NewLabel{
		Ref: "lbl-1", TrackingNumber: "RN0123456789ABCDEF", PONumber: "PO-1", PackageNo: rapid.IntRange(1, MaxPackageNo).Draw(rt, "packageNo"),
		AssignmentID: "asg-1", OrderID: "ord-1", Tier: rapid.SampledFrom([]shared.Tier{"SAME_DAY", "NEXT_DAY", "TWO_DAY", "STANDARD"}).Draw(rt, "tier"),
		StopKey: goodStopKey, DestinationPostalPrefix: rapid.StringMatching(`[0-9A-Z]{1,16}`).Draw(rt, "prefix"),
	}
	if rapid.Bool().Draw(rt, "return") {
		in.Purpose, in.ReturnAuthorizationID, in.PONumber, in.AssignmentID = PurposeReturn, "ra-1", "", ""
	}
	bad := []string{"", "-a", "a b", strings.Repeat("a", 65), "é", "a\x00"}
	breakers := []func(*NewLabel, string){
		func(n *NewLabel, v string) { n.Ref = Ref(v) },
		func(n *NewLabel, v string) { n.TrackingNumber = shared.TrackingNumber(v) },
		func(n *NewLabel, v string) { n.PONumber = v },
		func(n *NewLabel, v string) { n.AssignmentID = v },
		func(n *NewLabel, v string) { n.OrderID = v },
		func(n *NewLabel, v string) { n.ReturnAuthorizationID = v },
		func(n *NewLabel, v string) { n.StopKey = v },
		func(n *NewLabel, v string) { n.DestinationPostalPrefix = v },
		func(n *NewLabel, v string) { n.Tier = shared.Tier(v) },
		func(n *NewLabel, v string) { n.Purpose = Purpose(v) },
		func(n *NewLabel, _ string) {
			n.PackageNo = rapid.SampledFrom([]int{0, -1, MaxPackageNo + 1}).Draw(rt, "badPackageNo")
		},
	}
	for i := 0; i < rapid.IntRange(0, 2).Draw(rt, "breaks"); i++ {
		rapid.SampledFrom(breakers).Draw(rt, "breaker")(&in, rapid.SampledFrom(append(bad, "01310", goodStopKey[1:], "RETURN", "ra-2", "po-9", strings.Repeat("9", 17), "ab")).Draw(rt, "value"))
	}
	return in
}

func propLabelWant(in NewLabel) bool {
	purpose := in.Purpose
	if purpose == "" {
		purpose = PurposeOutbound
	}
	if !propLabelCommonOK(in) {
		return false
	}
	switch purpose {
	case PurposeOutbound:
		return propLabelID.MatchString(in.PONumber) && propLabelID.MatchString(in.AssignmentID) && in.ReturnAuthorizationID == ""
	case PurposeReturn:
		return propLabelID.MatchString(in.ReturnAuthorizationID) && in.PONumber == "" && in.AssignmentID == ""
	}
	return false
}

// propLabelCommonOK is what both purposes share.
func propLabelCommonOK(in NewLabel) bool {
	ids := propLabelID.MatchString(string(in.Ref)) && propLabelID.MatchString(string(in.TrackingNumber)) && propLabelID.MatchString(in.OrderID)
	return ids && in.PackageNo >= 1 && in.PackageNo <= MaxPackageNo && in.Tier.Valid() &&
		propLabelStop.MatchString(in.StopKey) && propLabelPrefix.MatchString(in.DestinationPostalPrefix)
}

// propCheckIssued checks what an accepted input must have produced.
func propCheckIssued(rt *rapid.T, in NewLabel, l *ShippingLabel, evs []shared.Event) {
	rt.Helper()
	wantCarrier := CarrierFor(in.Tier)
	if in.Purpose == PurposeReturn {
		wantCarrier = CarrierGround
	}
	if l.Status() != StatusIssued || l.Version() != 1 || l.Carrier() != wantCarrier || len(evs) != 1 || evs[0].EventName() != "LabelIssued" ||
		evs[0].SubjectID() != string(in.Ref) || evs[0].AggregateVersion() != 1 || !l.IssuedAt().Equal(t0) || l.IssuedAt().Location() != time.UTC {
		rt.Fatalf("issued %+v (carrier %q, want %q) with events %v", l.Snapshot(), l.Carrier(), wantCarrier, evs)
	}
	back, err := Restore(l.Snapshot())
	if err != nil || !reflect.DeepEqual(back.Snapshot(), l.Snapshot()) {
		rt.Fatalf("Snapshot/Restore: %v", err)
	}
}

// TestIssueAcceptsExactlyTheDocumentedInputsProp: Issue accepts an input exactly when the documented rules say so,
// refuses with ErrValidation and nothing else, and what it accepts is a version-1 ISSUED label with the carrier of
// its tier (always ground for a RETURN label) that survives Snapshot/Restore unchanged.
func TestIssueAcceptsExactlyTheDocumentedInputsProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		in := propLabelInput(rt)
		l, evs, err := Issue(in, t0.In(time.FixedZone("z", 3600*rapid.IntRange(-12, 14).Draw(rt, "zone"))))
		if want := propLabelWant(in); (err == nil) != want {
			rt.Fatalf("Issue(%+v) err = %v, the documented rules say accepted = %v", in, err, want)
		}
		if err != nil {
			if !errors.Is(err, shared.ErrValidation) || l != nil || len(evs) != 0 {
				rt.Fatalf("a refusal must be ErrValidation with no label and no event: %v %v %v", err, l, evs)
			}
			return
		}
		propCheckIssued(rt, in, l, evs)
	})
}

// propReason draws a void reason: valid text, or a value breaking exactly one documented rule.
func propReason(rt *rapid.T) string {
	return rapid.OneOf(rapid.SampledFrom([]string{"", " ", " x", "x ", "a\tb", "a\x00b", "a\x7fb", strings.Repeat("é", MaxReason), strings.Repeat("é", MaxReason+1), "carrier strike"}),
		rapid.String()).Draw(rt, "reason")
}

func propReasonOK(s string) bool {
	if s == "" || s != strings.TrimSpace(s) || utf8.RuneCountInString(s) > MaxReason {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// propVoidAttempt checks one Void attempt against the model and says whether the label is voided afterwards.
func propVoidAttempt(rt *rapid.T, l *ShippingLabel, voided bool) bool {
	rt.Helper()
	reason, before := propReason(rt), l.Snapshot()
	evs, err := l.Void(reason, t0.Add(time.Hour))
	switch {
	case !propReasonOK(reason):
		if !errors.Is(err, shared.ErrValidation) {
			rt.Fatalf("Void(%q) = %v, want ErrValidation", reason, err)
		}
	case voided:
		if !errors.Is(err, shared.ErrIllegalTransition) {
			rt.Fatalf("a second Void(%q) = %v, want ErrIllegalTransition", reason, err)
		}
	default:
		if err != nil || len(evs) != 1 || evs[0].EventName() != "LabelVoided" || l.Status() != StatusVoided || l.Version() != 2 ||
			l.VoidReason() != reason || evs[0].AggregateVersion() != 2 {
			rt.Fatalf("Void(%q) = %v, %v: %+v", reason, evs, err, l.Snapshot())
		}
		voided = true
	}
	propVoidAfter(rt, l, before, evs, err, reason)
	return voided
}

// propVoidAfter: a refused Void raised nothing and changed nothing, and every state restores from its snapshot.
func propVoidAfter(rt *rapid.T, l *ShippingLabel, before Snapshot, evs []shared.Event, err error, reason string) {
	rt.Helper()
	if err != nil && (len(evs) != 0 || !reflect.DeepEqual(before, l.Snapshot())) {
		rt.Fatalf("a refused Void(%q) raised %v or changed the label", reason, evs)
	}
	if back, rerr := Restore(l.Snapshot()); rerr != nil || !reflect.DeepEqual(back.Snapshot(), l.Snapshot()) {
		rt.Fatalf("Snapshot/Restore of %+v: %v", l.Snapshot(), rerr)
	}
}

// TestVoidModelProp: random void attempts against an ISSUED label: a bad reason is ErrValidation and changes
// nothing, the first good reason voids (version 2, one LabelVoided carrying the reason), every later attempt is an
// illegal transition that changes nothing, and each state restores from its own snapshot.
func TestVoidModelProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		l, voided := issued(t), false
		for i := 0; i < rapid.IntRange(1, 6).Draw(rt, "attempts"); i++ {
			voided = propVoidAttempt(rt, l, voided)
		}
	})
}

// FuzzRestoreRefusesOrRoundTrips: Restore never panics on a mutated snapshot; it refuses with ErrInvalidSnapshot
// or accepts a label that is a fixed point of Snapshot/Restore.
func FuzzRestoreRefusesOrRoundTrips(f *testing.F) {
	f.Add("ISSUED", "NEXT_DAY", "RN-EXPRESS", int64(1), "", false, "OUTBOUND", goodPrefix)
	f.Add("VOIDED", "STANDARD", "RN-GROUND", int64(2), "damaged", true, "RETURN", "9")
	f.Add("", "", "", int64(0), "\x00", true, "?", "")
	f.Fuzz(func(t *testing.T, status, tier, carrier string, version int64, reason string, voidedAt bool, purpose, prefix string) {
		s := issued(t).Snapshot()
		s.Status, s.Tier, s.Carrier, s.Version, s.VoidReason, s.Purpose, s.DestinationPostalPrefix =
			Status(status), shared.Tier(tier), carrier, version, reason, Purpose(purpose), prefix
		if voidedAt {
			s.VoidedAt = t0.Add(time.Hour)
		}
		l, err := Restore(s)
		if err != nil {
			if !errors.Is(err, shared.ErrInvalidSnapshot) {
				t.Fatalf("Restore refused with %v, not ErrInvalidSnapshot", err)
			}
			return
		}
		back, err := Restore(l.Snapshot())
		if err != nil || !reflect.DeepEqual(back.Snapshot(), l.Snapshot()) {
			t.Fatalf("an accepted snapshot is not a fixed point: %v", err)
		}
	})
}

// TestRestoreRefusesEveryDocumentedCorruptionProp: a valid snapshot (issued or voided, outbound or return) that is
// corrupted in exactly one documented way is always refused with ErrInvalidSnapshot, and the untouched one is accepted.
func TestRestoreRefusesEveryDocumentedCorruptionProp(t *testing.T) {
	corruptions := map[string]func(s *Snapshot){
		"bad ref":              func(s *Snapshot) { s.Ref = "-x" },
		"bad tracking number":  func(s *Snapshot) { s.TrackingNumber = "a b" },
		"bad tier":             func(s *Snapshot) { s.Tier = "FAST" },
		"carrier does not fit": func(s *Snapshot) { s.Carrier = "RN-OTHER" },
		"carrier of the other tier": func(s *Snapshot) {
			s.Carrier = map[string]string{CarrierExpress: CarrierGround, CarrierGround: CarrierExpress}[s.Carrier]
		},
		"zero issuedAt":       func(s *Snapshot) { s.IssuedAt = time.Time{} },
		"version zero":        func(s *Snapshot) { s.Version = 0 },
		"bad stop key":        func(s *Snapshot) { s.StopKey = "xyz" },
		"bad prefix":          func(s *Snapshot) { s.DestinationPostalPrefix = "ab" },
		"zero package number": func(s *Snapshot) { s.PackageNo = 0 },
		"unknown status":      func(s *Snapshot) { s.Status = "LOST" },
		"unknown purpose":     func(s *Snapshot) { s.Purpose = "SIDEWAYS" },
	}
	names := make([]string, 0, len(corruptions))
	for name := range corruptions {
		names = append(names, name)
	}
	slices.Sort(names)
	rapid.Check(t, func(rt *rapid.T) {
		l := issued(t)
		if rapid.Bool().Draw(rt, "voided") {
			if _, err := l.Void("damaged", t0.Add(time.Hour)); err != nil {
				rt.Fatal(err)
			}
		}
		s := l.Snapshot()
		if _, err := Restore(s); err != nil {
			rt.Fatalf("the untouched snapshot was refused: %v", err)
		}
		name := rapid.SampledFrom(names).Draw(rt, "corruption")
		corruptions[name](&s)
		if _, err := Restore(s); !errors.Is(err, shared.ErrInvalidSnapshot) {
			rt.Fatalf("%s: Restore = %v, want ErrInvalidSnapshot", name, err)
		}
	})
}

// TestVoidedSnapshotNeedsItsReasonProp: a VOIDED snapshot without a valid reason, a voidedAt or version 2 is refused;
// an ISSUED one that carries void data is refused.
func TestVoidedSnapshotNeedsItsReasonProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		l := issued(t)
		if _, err := l.Void("damaged", t0.Add(time.Hour)); err != nil {
			rt.Fatal(err)
		}
		voided := l.Snapshot()
		bad := []Snapshot{voided, voided, voided, issued(t).Snapshot()}
		bad[0].VoidReason = propReason(rt)
		bad[1].VoidedAt = time.Time{}
		bad[2].Version = 1
		bad[3].VoidReason = "left over"
		for i, s := range bad {
			_, err := Restore(s)
			wantOK := i == 0 && propReasonOK(s.VoidReason)
			if (err == nil) != wantOK {
				rt.Fatalf("snapshot %d %+v: Restore = %v, accepted should be %v", i, s, err, wantOK)
			}
		}
	})
}
