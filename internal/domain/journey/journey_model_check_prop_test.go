package journey

import (
	"fmt"
	"reflect"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// advance runs the REAL next legal command of the current state through the same checked helpers, so
// deep states (WITH_CARRIER, READY_FOR_COLLECTION, COLLECTED) are reached at the default 100 checks.
// A closed journey is replaced by a fresh one (ship-to and pickup alternate).
func (h *jmHarness) advance(t *rapid.T) {
	if jmTerminal[h.m.state] {
		closers := []func(*rapid.T){h.returnToSender, h.returnUncollected, h.declareLost, h.void, h.exception, h.legalEta, h.legalFlag}
		rapid.SampledFrom(closers).Draw(t, "closedCommand")(t) // refused: the journey is closed
		h.start(t, !h.m.pickup)
		h.cov.ran("advance:next-journey")
		return
	}
	menu := h.advanceMenu()
	rapid.SampledFrom(menu).Draw(t, "advanceStep")(t)
}

func (h *jmHarness) advanceMenu() []func(*rapid.T) {
	sc := func(typ ScanType) func(*rapid.T) { return func(t *rapid.T) { h.legalScan(t, typ) } }
	switch h.m.state {
	case StateLabelled:
		return []func(*rapid.T){sc(ScanPickupDeparture), sc(ScanPickupDeparture), sc(ScanPickupDeparture), sc(ScanShipmentConfirmed), h.void}
	case StateHandedOver:
		return []func(*rapid.T){sc(ScanDeparture), sc(ScanTransitArrival), sc(ScanStationArrival), h.declareLost}
	case StateInTransit:
		return []func(*rapid.T){sc(ScanTransitArrival), sc(ScanStationArrival), sc(ScanStationArrival), sc(ScanStationArrival), h.exception, h.declareLost}
	case StateAtStation:
		m := []func(*rapid.T){sc(ScanOutForDelivery), sc(ScanOutForDelivery), h.legalCarrier}
		m = append(m, sc(ScanCarrierHandoff)) // refused as a validation error while no choice is noted
		if h.m.carrier() {
			m = append(m, sc(ScanCarrierHandoff))
		}
		if !h.m.pickup {
			m = append(m, h.returnToSender)
		}
		return m
	case StateWithCarrier:
		return []func(*rapid.T){sc(ScanOutForDelivery)}
	case StateOutForDelivery:
		done := ScanDelivered
		if h.m.pickup {
			done = ScanPointDeposited
		}
		return []func(*rapid.T){sc(done), sc(done), sc(ScanDeliveryFailed), h.legalEta, h.legalFlag}
	}
	// READY_FOR_COLLECTION
	return []func(*rapid.T){sc(ScanCollected), sc(ScanCollected), h.returnUncollected}
}

// legalScan sends a scan of typ with a fresh id at or after the last applied scan.
func (h *jmHarness) legalScan(t *rapid.T, typ ScanType) {
	h.adv++
	base := h.m.lastAt
	if base.IsZero() {
		base = jmBase
	}
	at := base.Add(time.Duration(rapid.IntRange(0, 90).Draw(t, "legalDeltaMin")) * time.Minute).In(jmZone(t))
	h.doScan(t, ScanInput{ID: fmt.Sprintf("adv-%d", h.adv), NodeID: "node-adv", Type: typ, At: at,
		DestinationPostalPrefix: "013", ProofCode: rapid.SampledFrom([]string{"", "PC-9"}).Draw(t, "legalProof")})
}

func (h *jmHarness) legalCarrier(t *rapid.T) {
	h.doCarrier(t, rapid.SampledFrom([]string{"crr-a", "crr-b"}).Draw(t, "legalCarrierId"), "node-h1",
		rapid.SampledFrom([]int64{1, 7}).Draw(t, "legalAreaVersion"))
}

func (h *jmHarness) legalEta(t *rapid.T) {
	assigned := h.clock.Add(time.Duration(rapid.IntRange(0, 60).Draw(t, "legalEtaMin")) * time.Minute)
	if !h.m.etaAt.IsZero() && rapid.IntRange(0, 2).Draw(t, "legalEtaRepeat") == 0 {
		assigned = h.m.etaAt // a re-sent assignment: stale
	}
	start := assigned.Add(time.Hour)
	h.doEta(t, start, start.Add(2*time.Hour), assigned)
}

func (h *jmHarness) legalFlag(t *rapid.T) {
	h.doFlag(t, rapid.SampledFrom([]string{"NOT_HOME", "ACCESS_PROBLEM"}).Draw(t, "legalReason"),
		h.clock.Add(time.Duration(rapid.IntRange(0, 60).Draw(t, "legalFlagMin"))*time.Minute))
}

// jmView is what the getters say; the model's view is built from model fields only.
type jmView struct {
	Tracking                                   TrackingNumber
	LabelRef, PO, Assignment, Order            string
	Tier                                       shared.Tier
	State                                      State
	Version                                    int64
	Scans                                      []Scan
	Started, LastAt, Handed, Delivered, Closed time.Time
	Except, EtaStart, EtaEnd, EtaAt, FlagAt    time.Time
	LastNode, FlagReason, Carrier, Handoff     string
	AreaVersion                                int64
	Chosen, EtaCurrent                         bool
	DestKind, Point                            string
	Hold, Ready                                time.Time
}

func jmViewOf(j *Journey) jmView {
	return jmView{
		Tracking: j.TrackingNumber(), LabelRef: j.LabelRef(), PO: j.PONumber(), Assignment: j.AssignmentID(), Order: j.OrderID(),
		Tier: j.Tier(), State: j.State(), Version: j.Version(), Scans: j.Scans(), Started: j.StartedAt(), LastAt: j.LastScanAt(),
		Handed: j.HandedOverAt(), Delivered: j.DeliveredAt(), Closed: j.ClosedAt(), Except: j.LastExceptionAt(),
		EtaStart: j.EtaStart(), EtaEnd: j.EtaEnd(), EtaAt: j.EtaAssignedAt(), FlagAt: j.PointFlaggedAt(), LastNode: j.LastNodeID(),
		FlagReason: j.PointFlagReason(), Carrier: j.ChosenCarrierID(), Handoff: j.HandoffNodeID(), AreaVersion: j.AreaVersion(),
		Chosen: j.CarrierChosen(), EtaCurrent: j.EtaCurrent(), DestKind: j.DestinationKind(), Point: j.PickupPointID(),
		Hold: j.HoldUntil(), Ready: j.ReadyForCollectionAt(),
	}
}

func (m *jmModel) view() jmView {
	s := m.snapshot()
	return jmView{
		Tracking: s.TrackingNumber, LabelRef: s.LabelRef, PO: s.PONumber, Assignment: s.AssignmentID, Order: s.OrderID,
		Tier: s.Tier, State: s.State, Version: s.Version, Scans: s.Scans, Started: s.StartedAt, LastAt: s.LastScanAt,
		Handed: s.HandedOverAt, Delivered: s.DeliveredAt, Closed: s.ClosedAt, Except: s.LastExceptionAt,
		EtaStart: s.EtaStart, EtaEnd: s.EtaEnd, EtaAt: s.EtaAssignedAt, FlagAt: s.PointFlaggedAt, LastNode: s.LastNodeID,
		FlagReason: s.PointFlagReason, Carrier: s.ChosenCarrierID, Handoff: s.HandoffNodeID, AreaVersion: s.AreaVersion,
		Chosen: m.carrier(), EtaCurrent: m.state == StateOutForDelivery && !m.etaAt.IsZero() && !m.etaAt.Before(m.lastAt),
		DestKind: s.DestinationKind, Point: s.PickupPointID, Hold: s.HoldUntil, Ready: s.ReadyForCollectionAt,
	}
}

// check holds after every step: every getter and the snapshot agree with the model, the state helpers
// agree with the documented tables, HasScan knows exactly the model's scans, the journey survives a
// Snapshot/Restore round trip (also re-zoned) without sharing slices, and silence/lost stay inside their
// documented windows.
func (h *jmHarness) check(t *rapid.T) {
	want := h.m.snapshot()
	if got := h.j.Snapshot(); !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot\n%+v\nthe model says\n%+v", got, want)
	}
	if got, wantV := jmViewOf(h.j), h.m.view(); !reflect.DeepEqual(got, wantV) {
		t.Fatalf("getters\n%+v\nthe model says\n%+v", got, wantV)
	}
	h.checkStateTables(t)
	h.checkHasScan(t)
	h.checkRestore(t, want)
	h.checkSilence(t)
	h.cov.reached(string(h.m.state))
}

func (h *jmHarness) checkStateTables(t *rapid.T) {
	st := h.m.state
	if !st.Valid() || st.Terminal() != jmTerminal[st] {
		t.Fatalf("state %s: Valid %v Terminal %v", st, st.Valid(), st.Terminal())
	}
	if w := time.Duration(jmWindowHours(h.m.tier, st)) * time.Hour; SilenceWindow(h.m.tier, st) != w {
		t.Fatalf("SilenceWindow(%s, %s) = %v, want %v", h.m.tier, st, SilenceWindow(h.m.tier, st), w)
	}
}

func (h *jmHarness) checkHasScan(t *rapid.T) {
	for _, s := range h.m.scans {
		if !h.j.HasScan(s.ID) {
			t.Fatalf("HasScan(%s) = false for a stored scan", s.ID)
		}
	}
	for _, id := range []string{"s0", "s7", "adv-1", "nope"} {
		if h.j.HasScan(id) != h.m.seen(id) {
			t.Fatalf("HasScan(%s) = %v, the model says %v", id, h.j.HasScan(id), h.m.seen(id))
		}
	}
}

// jmZoned moves every non-zero instant of a snapshot (scans included) into zone z.
func jmZoned(s Snapshot, z *time.Location) Snapshot {
	in := func(t time.Time) time.Time {
		if t.IsZero() {
			return t
		}
		return t.In(z)
	}
	s.StartedAt, s.LastScanAt, s.HandedOverAt, s.DeliveredAt = in(s.StartedAt), in(s.LastScanAt), in(s.HandedOverAt), in(s.DeliveredAt)
	s.ClosedAt, s.LastExceptionAt, s.EtaStart, s.EtaEnd = in(s.ClosedAt), in(s.LastExceptionAt), in(s.EtaStart), in(s.EtaEnd)
	s.EtaAssignedAt, s.PointFlaggedAt, s.ReadyForCollectionAt = in(s.EtaAssignedAt), in(s.PointFlaggedAt), in(s.ReadyForCollectionAt)
	s.HoldUntil, s.CollectedAt = in(s.HoldUntil), in(s.CollectedAt)
	scans := make([]Scan, len(s.Scans))
	for i, sc := range s.Scans {
		sc.At = in(sc.At)
		scans[i] = sc
	}
	s.Scans = scans
	return s
}

// checkRestore: Restore(Snapshot()) is the same journey, a snapshot in another zone restores to the UTC
// one, and neither the snapshot, Scans() nor Restore's input shares its slice with the aggregate.
func (h *jmHarness) checkRestore(t *rapid.T, want Snapshot) {
	back, err := Restore(h.j.Snapshot())
	if err != nil {
		t.Fatalf("Restore(Snapshot()) refused a journey the aggregate itself built: %v", err)
	}
	if !reflect.DeepEqual(back.Snapshot(), want) {
		t.Fatalf("Snapshot/Restore changed the journey:\n%+v\n%+v", want, back.Snapshot())
	}
	zoned := jmZoned(want, time.FixedZone("z", -3*3600))
	again, err := Restore(zoned)
	if err != nil {
		t.Fatalf("Restore of the re-zoned snapshot: %v", err)
	}
	if !reflect.DeepEqual(again.Snapshot(), want) {
		t.Fatalf("Restore did not bring every instant back to UTC:\n%+v\n%+v", again.Snapshot(), want)
	}
	if len(zoned.Scans) == 0 {
		return
	}
	zoned.Scans[0].ID = "zz"
	snap := h.j.Snapshot()
	snap.Scans[0].ID = "zz"
	h.j.Scans()[0].ID = "zz"
	if !reflect.DeepEqual(again.Snapshot(), want) || !reflect.DeepEqual(h.j.Snapshot(), want) {
		t.Fatal("a journey shares its scans slice with a snapshot, Scans() or Restore's input")
	}
}

// checkSilence restates ADR 0002 A7/A8 from model fields: silent exactly at the window after the last
// applied scan unless a NO_SCAN is unanswered; lost exactly 48h after an unanswered exception in transit.
func (h *jmHarness) checkSilence(t *rapid.T) {
	m := h.m
	w := time.Duration(jmWindowHours(m.tier, m.state)) * time.Hour
	far := h.clock.Add(1000 * time.Hour)
	switch {
	case w == 0 || m.lastAt.IsZero() || m.unanswered():
		if h.j.Silent(far) {
			t.Fatalf("a %s journey (last scan %v, exception %v) is silent", m.state, m.lastAt, m.exceptAt)
		}
	case !h.j.Silent(m.lastAt.Add(w)) || h.j.Silent(m.lastAt.Add(w-time.Nanosecond)):
		t.Fatalf("%s %s: silence must start exactly %v after %v", m.tier, m.state, w, m.lastAt)
	}
	if m.state != StateInTransit || !m.unanswered() {
		if h.j.Lost(far) {
			t.Fatalf("Lost in %s with an exception at %v and a last scan at %v", m.state, m.exceptAt, m.lastAt)
		}
		return
	}
	if !h.j.Lost(m.exceptAt.Add(48*time.Hour)) || h.j.Lost(m.exceptAt.Add(48*time.Hour-time.Nanosecond)) {
		t.Fatalf("an exception at %v must be lost exactly 48h later", m.exceptAt)
	}
}
