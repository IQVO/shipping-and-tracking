package usecases_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/shipping-and-tracking/internal/domain/journey"
	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// check compares the store with the model after every step: every label's status and version, every
// journey's state, version and scan count, and the size of every table (labels, journeys, claimed ids,
// outbox) plus the version sum, so a refusal that changed anything is caught.
func (h *smHarness) check(t *rapid.T) {
	ctx := context.Background()
	var versions int64
	for ref, ml := range h.m.labels {
		l, err := h.store.Labels().Get(ctx, ref)
		if err != nil || l.Status() != ml.status || l.Version() != ml.version || l.TrackingNumber() != ml.tracking {
			t.Fatalf("label %s: %v (stored %v), the model says %+v", ref, err, l, ml)
		}
		versions += ml.version
	}
	for tn, mj := range h.m.journeys {
		j, err := h.store.Journeys().Get(ctx, tn)
		if err != nil || j.State() != mj.state || j.Version() != mj.version || len(j.Scans()) != len(mj.scans) ||
			j.LastNodeID() != mj.lastNode || !j.LastScanAt().Equal(mj.lastAt) {
			t.Fatalf("journey %s: %v, the model says %+v", tn, err, mj)
		}
		versions += mj.version
		h.cov.reached(string(mj.state))
	}
	c := h.store.Counts()
	got := fmt.Sprintf("%d %d %d %d %d", c.Labels, c.Journeys, c.Processed, c.OutboxEvents, c.VersionSum)
	want := fmt.Sprintf("%d %d %d %d %d", len(h.m.labels), len(h.m.journeys), len(h.m.claimed), len(h.m.outbox), versions)
	if got != want {
		t.Fatalf("store counts (labels journeys claims outbox versions) %s, the model says %s", got, want)
	}
}

// advance runs the next legal command of one open journey (REST scan or a consumed fact with a fresh id),
// so the deep states (AT_STATION, OUT_FOR_DELIVERY, DELIVERED, RETURNED) are reached at 100 checks.
func (h *smHarness) advance(t *rapid.T) {
	var open []int
	for i, tn := range h.tns {
		if !smClosed[h.m.journeys[tn].state] {
			open = append(open, i)
		}
	}
	if len(open) == 0 {
		h.issue(t)
		return
	}
	i := rapid.SampledFrom(open).Draw(t, "openJourney")
	tn := h.tns[i]
	next := map[journey.State][]journey.ScanType{
		journey.StateLabelled:       {journey.ScanPickupDeparture},
		journey.StateHandedOver:     {journey.ScanDeparture, journey.ScanStationArrival},
		journey.StateInTransit:      {journey.ScanStationArrival},
		journey.StateAtStation:      {journey.ScanOutForDelivery},
		journey.StateOutForDelivery: {journey.ScanDelivered, journey.ScanDeliveryFailed},
	}[h.m.journeys[tn].state]
	switch rapid.IntRange(0, 5).Draw(t, "advanceKind") {
	case 0:
		if h.m.journeys[tn].state == journey.StateLabelled {
			h.doVoid(t, h.refs[i], "vendor cancelled")
			return
		}
		h.evN++
		h.doReturn(t, fmt.Sprintf("rt-a%d", h.evN), tn)
	case 1, 2:
		h.evN++
		h.doApply(t, "lmd-scans", fmt.Sprintf("ev-a%d", h.evN), []smFact{{tn: tn, typ: rapid.SampledFrom(next).Draw(t, "factType"),
			at: h.legalAt(t, tn), node: "node-k"}})
	default:
		h.evN++
		h.doRecordScan(t, tn, fmt.Sprintf("ra-%d", h.evN), rapid.SampledFrom(next).Draw(t, "scanType"), h.legalAt(t, tn))
	}
}

// legalAt is an instant at or after the journey's last applied scan.
func (h *smHarness) legalAt(t *rapid.T, tn shared.TrackingNumber) time.Time {
	base := t0
	if j := h.m.journeys[tn]; !j.lastAt.IsZero() {
		base = j.lastAt
	}
	return base.Add(time.Duration(rapid.IntRange(0, 120).Draw(t, "legalAtMin")) * time.Minute)
}

func runServiceModel(t *testing.T, cov *modelCoverage) {
	rapid.Check(t, func(rt *rapid.T) {
		h := newSMHarness(cov)
		h.issue(rt)
		rt.Repeat(map[string]func(*rapid.T){
			"issue": h.issue, "void": h.void, "scan": h.recordScan, "apply": h.applyScans, "return": h.returnToSender, "retry": h.retry,
			"advance": h.advance, "advance2": h.advance, "advance3": h.advance, "": h.check,
		})
	})
}

// TestServiceModelProp: random use-case calls (IssueLabel, VoidLabel, RecordScan, ApplyScans, ReturnToSender),
// legal and illegal, over the in-memory adapters next to an independent model: every answer and error is
// the model's, a refused unit changes nothing, a redelivered CloudEvents id is skipped and publishes
// nothing, a repeated void answers the voided label and publishes nothing, and every published CloudEvent
// has the model's type, subject, version and count on the wire.
func TestServiceModelProp(t *testing.T) { runServiceModel(t, nil) }

// TestServiceModelPropCoverage is the generator check: every outcome ran and every reachable journey
// state was reached; three pooled runs keep it stable at the default 100 checks.
func TestServiceModelPropCoverage(t *testing.T) {
	cov := newModelCoverage()
	for range 3 {
		runServiceModel(t, cov)
	}
	cov.require(t, []string{
		"issue:ok", "issue:validation", "issue:already-issued", "issue:unknown-order",
		"void:ok", "void:replay", "void:not-found", "void:after-handover", "void:closed", "void:validation",
		"scan:not-found", "scan:handoff-without-area", "scan:validation", "scan:closed", "scan:duplicate",
		"scan:out-of-order", "scan:no-edge", "scan:applied",
		"apply:applied", "apply:stored", "apply:duplicate", "apply:closed", "apply:unknown", "apply:skipped", "apply:validation",
		"return:ok", "return:skipped", "return:unknown", "return:closed", "return:illegal",
	}, []string{"LABELLED", "HANDED_OVER", "IN_TRANSIT", "AT_STATION", "OUT_FOR_DELIVERY", "DELIVERED", "RETURNED", "VOIDED"})
}
