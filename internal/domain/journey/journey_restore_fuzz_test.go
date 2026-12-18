package journey

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// fuzzBaseSnapshot is a valid AT_STATION journey (three applied scans, an ETA and a point flag) the fuzzer mutates.
func fuzzBaseSnapshot(tb testing.TB) Snapshot {
	tb.Helper()
	j, err := Start(newJourneyIn(), t0)
	if err != nil {
		tb.Fatal(err)
	}
	for i, typ := range []ScanType{ScanPickupDeparture, ScanDeparture, ScanStationArrival} {
		if _, err := j.RecordScan(scan("s"+string(rune('0'+i)), typ, i+1), at(i+1)); err != nil {
			tb.Fatal(err)
		}
	}
	if _, err := j.AssignEta(at(10), at(12), at(5), at(5)); err != nil {
		tb.Fatal(err)
	}
	if _, err := j.FlagDeliveryPoint("NOT_HOME", at(6), at(6)); err != nil {
		tb.Fatal(err)
	}
	return j.Snapshot()
}

// FuzzRestoreRefusesOrRoundTrips: Restore never panics on a mutated snapshot; it either refuses it with
// ErrInvalidSnapshot (and nothing else) or accepts it, and then the accepted journey is a fixed point of
// Snapshot/Restore.
func FuzzRestoreRefusesOrRoundTrips(f *testing.F) {
	f.Add("AT_STATION", "NEXT_DAY", int64(4), uint8(3), int64(0), "", "", int64(0), "SHIP_TO", "")
	f.Add("RETURNED", "NEXT_DAY", int64(5), uint8(3), int64(3600), "NOT_HOME", "crr-a", int64(2), "PICKUP_POINT", "node-p")
	f.Add("", "", int64(-1), uint8(0), int64(-1), "x", "", int64(1), "?", " ")
	f.Fuzz(func(t *testing.T, state, tier string, version int64, keep uint8, shiftSec int64, flag, carrier string, areaVersion int64, kind, point string) {
		s := fuzzBaseSnapshot(t)
		s.State, s.Tier, s.Version = State(state), shared.Tier(tier), version
		s.Scans = s.Scans[:int(keep)%(len(s.Scans)+1)]
		s.LastScanAt = s.LastScanAt.Add(time.Duration(shiftSec%86400) * time.Second)
		s.PointFlagReason, s.ChosenCarrierID, s.AreaVersion = flag, carrier, areaVersion
		s.DestinationKind, s.PickupPointID = kind, point
		j, err := Restore(s)
		if err != nil {
			if !errors.Is(err, shared.ErrInvalidSnapshot) {
				t.Fatalf("Restore refused with %v, which is not ErrInvalidSnapshot", err)
			}
			return
		}
		back, err := Restore(j.Snapshot())
		if err != nil || !reflect.DeepEqual(back.Snapshot(), j.Snapshot()) {
			t.Fatalf("an accepted snapshot is not a fixed point: %v", err)
		}
	})
}

// TestChooseCarrierIsTheMinimumOfTheDocumentedOrderProp: the choice is one of the options, does not depend on
// the order they are listed in, and no option beats it on (cost ascending, transit descending, id ascending);
// an empty list has no choice.
func TestChooseCarrierIsTheMinimumOfTheDocumentedOrderProp(t *testing.T) {
	option := rapid.Custom(func(rt *rapid.T) CarrierOption {
		return CarrierOption{
			CarrierID:           rapid.SampledFrom([]string{"crr-a", "crr-b", "crr-c", "crr-d"}).Draw(rt, "carrier"),
			HandoffNodeID:       rapid.SampledFrom([]string{"n1", "n2"}).Draw(rt, "node"),
			CostPerPackageCents: rapid.Int64Range(0, 3).Draw(rt, "cost"),
			TransitMinutes:      rapid.IntRange(1, 3).Draw(rt, "minutes"),
		}
	})
	rapid.Check(t, func(rt *rapid.T) {
		options := rapid.SliceOfNDistinct(option, 0, 8, func(o CarrierOption) string { return o.CarrierID }).Draw(rt, "options") // Observation O4: equal carrier ids tie by declaration order
		got, ok := ChooseCarrier(options)
		if ok != (len(options) > 0) {
			rt.Fatalf("ok = %v for %d options", ok, len(options))
		}
		if !ok {
			return
		}
		shuffled := rapid.Permutation(options).Draw(rt, "order")
		if again, _ := ChooseCarrier(shuffled); again != got {
			rt.Fatalf("the order of the options changed the choice: %+v vs %+v", got, again)
		}
		member := false
		for _, o := range options {
			member = member || o == got
			if propBeats(o, got) {
				rt.Fatalf("%+v beats the chosen %+v", o, got)
			}
		}
		if !member {
			rt.Fatalf("%+v is not one of the options", got)
		}
	})
}

// propBeats is the ADR 0015 order, restated: cheaper, then the LONGER transit, then the smaller carrier id.
func propBeats(a, b CarrierOption) bool {
	if a.CostPerPackageCents != b.CostPerPackageCents {
		return a.CostPerPackageCents < b.CostPerPackageCents
	}
	if a.TransitMinutes != b.TransitMinutes {
		return a.TransitMinutes > b.TransitMinutes
	}
	return a.CarrierID < b.CarrierID
}

// TestRestoreRefusesEveryDocumentedCorruptionProp: a valid snapshot (open or closed, ship-to or pickup) that is
// corrupted in exactly one documented way is always refused with ErrInvalidSnapshot, and the untouched snapshot
// is always accepted. Each corruption breaks one invariant of Restore (identity, version, scans, closing, ETA,
// carrier choice, pickup pair, point flag).
func TestRestoreRefusesEveryDocumentedCorruptionProp(t *testing.T) {
	corruptions := map[string]func(s *Snapshot){
		"bad tracking number":      func(s *Snapshot) { s.TrackingNumber = "a b" },
		"bad tier":                 func(s *Snapshot) { s.Tier = "FAST" },
		"unknown state":            func(s *Snapshot) { s.State = "LOST_AT_SEA" },
		"zero startedAt":           func(s *Snapshot) { s.StartedAt = time.Time{} },
		"version below scans":      func(s *Snapshot) { s.Version = int64(len(s.Scans)) },
		"duplicate scan id":        func(s *Snapshot) { s.Scans = append(s.Scans, s.Scans[0]) },
		"lastScanAt moved":         func(s *Snapshot) { s.LastScanAt = s.LastScanAt.Add(time.Minute) },
		"lastNodeId changed":       func(s *Snapshot) { s.LastNodeID = "node-other" },
		"handedOverAt moved":       func(s *Snapshot) { s.HandedOverAt = s.HandedOverAt.Add(time.Minute) },
		"state not reachable":      func(s *Snapshot) { s.State = StateDelivered; s.ClosedAt = s.LastScanAt },
		"open state with closedAt": func(s *Snapshot) { s.ClosedAt = s.LastScanAt },
		"eta half set":             func(s *Snapshot) { s.EtaStart, s.EtaEnd, s.EtaAssignedAt = at(1), time.Time{}, at(1) },
		"eta start after end":      func(s *Snapshot) { s.EtaStart, s.EtaEnd, s.EtaAssignedAt = at(5), at(4), at(1) },
		"carrier half set":         func(s *Snapshot) { s.ChosenCarrierID = "crr-a" },
		"carrier id not an id":     func(s *Snapshot) { s.ChosenCarrierID, s.HandoffNodeID, s.AreaVersion = "-x", "node-h", 1 },
		"flag reason unknown":      func(s *Snapshot) { s.PointFlagReason, s.PointFlaggedAt = "LOST", at(2) },
		"flag half set":            func(s *Snapshot) { s.PointFlagReason = "" },
		"unknown destination kind": func(s *Snapshot) { s.DestinationKind = "LOCKER" },
		"ship-to with a point":     func(s *Snapshot) { s.DestinationKind, s.PickupPointID = "SHIP_TO", "node-p" },
		"pickup without a point":   func(s *Snapshot) { s.DestinationKind, s.PickupPointID, s.HoldUntil = "PICKUP_POINT", "", at(100) },
		"pickup without a hold": func(s *Snapshot) {
			s.DestinationKind, s.PickupPointID, s.HoldUntil = "PICKUP_POINT", "node-p", time.Time{}
		},
	}
	names := make([]string, 0, len(corruptions))
	for name := range corruptions {
		names = append(names, name)
	}
	slices.Sort(names)
	rapid.Check(t, func(rt *rapid.T) {
		s := fuzzBaseSnapshot(t)
		if rapid.Bool().Draw(rt, "pickup") {
			s.DestinationKind, s.PickupPointID, s.HoldUntil = "PICKUP_POINT", "node-p", at(200)
		}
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
