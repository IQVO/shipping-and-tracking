package kafka_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	inbound "github.com/claudioed/shipping-and-tracking/internal/adapters/inbound/kafka"
	"github.com/claudioed/shipping-and-tracking/internal/adapters/outbound/memory"
	"github.com/claudioed/shipping-and-tracking/internal/application/shipto"
	"github.com/claudioed/shipping-and-tracking/internal/application/usecases"
	"github.com/claudioed/shipping-and-tracking/internal/domain/journey"
	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// fuzzRig is the five domain consumers over the real use cases and the in-memory store (never-failing fakes), with
// one journey issued and driven to a fuzz-chosen state.
type fuzzRig struct {
	store     *memory.Store
	consumers []*inbound.Consumer
	tracking  shared.TrackingNumber
}

const fuzzTime = "2026-11-14T10:00:00Z"

func newFuzzRig(tb testing.TB, stage uint8) *fuzzRig {
	tb.Helper()
	s := memory.NewStore()
	gw := memory.NewShipToGateway()
	gw.Put("ord-1", shipto.Address{Name: "Ana Example", Line1: "10 Sample Street", City: "Sampletown", Region: "SP", PostalCode: "01310-100", CountryCode: "BR"})
	d := usecases.Deps{
		Labels: s.Labels(), Snapshots: s.Snapshots(), Journeys: s.Journeys(), Catalog: s.Catalog(), Inbox: s.Inbox(), Outbox: s.Outbox(),
		UoW: s.UnitOfWork(), Clock: memory.NewClock(time.Date(2026, 11, 14, 11, 0, 0, 0, time.UTC)), IDs: &memory.SequentialIDs{}, ShipTo: gw,
		Sealer: memory.MarkSealer{}, StopKeys: memory.HashKeyer{}, AreaModes: s.Areas(), PickupPoints: s.Points(), NodeDestinations: s.NodeDestinations(), Holds: s.Holds(),
	}
	v, err := usecases.NewIssueLabel(d).Execute(context.Background(), usecases.IssueLabelCmd{
		PONumber: "PO-1", PackageNo: 1, AssignmentID: "asg-1", OrderID: "ord-1", Tier: shared.TierNextDay})
	if err != nil {
		tb.Fatalf("IssueLabel: %v", err)
	}
	tn := shared.TrackingNumber(v.TrackingNumber)
	path := []journey.ScanType{journey.ScanPickupDeparture, journey.ScanDeparture, journey.ScanStationArrival, journey.ScanOutForDelivery}
	for i, typ := range path[:int(stage)%(len(path)+1)] {
		at := time.Date(2026, 11, 14, 1+i, 0, 0, 0, time.UTC)
		if _, err := usecases.NewRecordScan(d).Execute(context.Background(), usecases.RecordScanCmd{
			TrackingNumber: tn, ScanID: "seed-" + string(typ), NodeID: "node-seed", Type: typ, At: at}); err != nil {
			tb.Fatalf("seed scan %s: %v", typ, err)
		}
	}
	mk := func(name, topic string, handlers map[string]inbound.HandlerFunc) *inbound.Consumer {
		return &inbound.Consumer{Name: name, Topic: topic, Handlers: handlers, Logger: quiet, DLQ: &fakeDLQ{}, DeadLetterInvalid: true}
	}
	scans, returner := usecases.NewApplyScans(d), usecases.NewReturnToSender(d)
	etas, flags := usecases.NewApplyEtaWindows(d), usecases.NewRelayDeliveryPointFlag(d)
	return &fuzzRig{store: s, tracking: tn, consumers: []*inbound.Consumer{
		mk("vendor", inbound.VendorTopic, inbound.VendorHandlers(scans, quiet)),
		mk("linehaul", inbound.LinehaulTopic, inbound.LinehaulHandlers(scans, quiet)),
		mk("last-mile", inbound.LastMileTopic, inbound.LastMileHandlers(scans, returner, etas, flags, usecases.NewNoteDeliveryHold(d), quiet)),
		mk("catalog", inbound.CatalogTopic, inbound.CatalogHandlers(usecases.NewRecordCatalogItem(d), quiet)),
		mk("node-topology", inbound.NodeTopologyTopic, inbound.NodeTopologyHandlers(usecases.NewApplyAreaAssignment(d), quiet,
			usecases.NewNotePickupPoint(d), usecases.NewNoteNodeDestination(d))),
	}}
}

// fuzzTypes are the types the consumer has a handler for, plus one it does not.
func fuzzTypes(c *inbound.Consumer) []string {
	types := make([]string, 0, len(c.Handlers)+1)
	for typ := range c.Handlers {
		types = append(types, typ)
	}
	slices.Sort(types)
	return append(types, "com.retailnetwork.somebody.else.Unrelated")
}

// fuzzEnvelope is a valid CloudEvents 1.0 structured-mode message around ANY data.
func fuzzEnvelope(typ string, data []byte) ([]byte, bool) {
	env := map[string]any{
		"specversion": "1.0", "id": "ev-1", "source": "/fuzz", "type": typ, "subject": "subject-1",
		"time": fuzzTime, "datacontenttype": "application/json",
	}
	if json.Valid(data) {
		env["data"] = json.RawMessage(data)
	} else {
		env["data"] = string(data)
	}
	raw, err := json.Marshal(env)
	return raw, err == nil
}

// retryableByDesign is the one legitimate transient error a consumer returns for a well-formed event: a
// PackageReturnInitiated that arrives before the failed-attempt scan puts the package AT_STATION is an illegal
// transition the consumer deliberately retries (ReturnToSender doc, ADR 0003; Observation O5 in PBT.md).
func retryableByDesign(c *inbound.Consumer, typ string, err error) bool {
	return c.Name == "last-mile" && errors.Is(err, shared.ErrIllegalTransition) &&
		(typ == inbound.TypePackageReturnInitiated || typ == inbound.TypePackageReturnInitiatedOnRoute)
}

// FuzzConsumersHandleEventData drives the five real consumers (real use cases over the in-memory store, a journey in
// a fuzz-chosen state) with a well-formed CloudEvent around ANY data: it never panics, and the outcome is nil or
// poison (dead-lettered) - plus the one retry by design. Delivering the same event again gives the same outcome
// class, and the journey stays readable.
func FuzzConsumersHandleEventData(f *testing.F) {
	const tn = "RN000000000000001"
	seeds := []struct {
		consumer, typ, stage uint8 // typ indexes the consumer's sorted handler types
		data                 string
	}{
		{0, 0, 0, `{"poNumber":"PO-1","nodeId":"node-v","trackingNumbers":["` + tn + `"],"shippedAt":"2026-11-14T00:30:00Z"}`},
		{1, 1, 1, `{"originNodeId":"node-o","trackingNumbers":["` + tn + `"],"departedAt":"2026-11-14T02:00:00Z","departureKind":"PICKUP"}`},
		{1, 0, 2, `{"destinationNodeId":"node-s","trackingNumbers":["` + tn + `"],"arrivedAt":"2026-11-14T03:00:00Z","nodeType":"DELIVERY_STATION"}`},
		{2, 4, 3, `{"trackingNumber":"` + tn + `","stationNodeId":"node-s","at":"2026-11-14T05:00:00Z"}`},
		{2, 3, 4, `{"trackingNumber":"` + tn + `","outcome":"DELIVERED","at":"2026-11-14T06:00:00Z"}`},
		{2, 2, 3, `{"trackingNumber":"` + tn + `","at":"2026-11-14T06:00:00Z"}`},
		{2, 5, 0, `{"trackingNumber":"` + tn + `","at":"2026-11-14T06:00:00Z"}`}, // not AT_STATION yet: retried by design (O5)
		{2, 6, 4, `{"trackingNumbers":["` + tn + `"],"etaStart":"2026-11-14T12:00:00Z","etaEnd":"2026-11-14T14:00:00Z"}`},
		{2, 1, 4, `{"trackingNumbers":["` + tn + `"],"reason":"NOT_HOME","flaggedAt":"2026-11-14T06:30:00Z"}`},
		{2, 0, 0, `{"assignmentId":"asg-1","notBeforeDate":"2026-11-20"}`},
		{3, 0, 0, `{"catalogItemId":"sku-1","title":"Widget","lengthMm":100,"widthMm":50,"heightMm":20,"weightG":300}`},
		{4, 4, 0, `{"postalPrefix":"01310","deliveryMode":"CARRIER_HANDOFF","assignmentVersion":2,"carriers":[{"carrierId":"crr-a","handoffNodeId":"node-h","transitMinutes":60}]}`},
		{4, 1, 0, `{"nodeId":"node-p","nodeType":"PICKUP_POINT","postalCode":"01310-000","servingStationNodeId":"node-s"}`},
		{0, 0, 0, `[1]`}, {1, 0, 0, `null`}, {2, 1, 0, `{"trackingNumber":7}`}, {3, 0, 0, `{"lengthMm":"x"}`}, {4, 0, 0, `{"carriers":[{}],"postalPrefix":"1","assignmentVersion":1}`},
	}
	for _, s := range seeds {
		f.Add(s.consumer, s.typ, s.stage, []byte(s.data))
	}
	f.Fuzz(func(t *testing.T, which, typeIdx, stage uint8, data []byte) {
		rig := newFuzzRig(t, stage)
		c := rig.consumers[int(which)%len(rig.consumers)]
		types := fuzzTypes(c)
		typ := types[int(typeIdx)%len(types)]
		raw, ok := fuzzEnvelope(typ, data)
		if !ok {
			t.Skip()
		}
		first := c.HandleMessage(t.Context(), raw)
		if first != nil && !errors.Is(first, inbound.ErrPoison) && !retryableByDesign(c, typ, first) {
			t.Fatalf("%s returned a retryable error %v for %s data %q", c.Name, first, typ, data)
		}
		again := c.HandleMessage(t.Context(), raw)
		if (first == nil) != (again == nil) {
			t.Fatalf("%s: delivery 1 = %v, delivery 2 = %v for %s data %q", c.Name, first, again, typ, data)
		}
		if _, err := rig.store.Journeys().Get(t.Context(), rig.tracking); err != nil {
			t.Fatalf("%s %s data %q left the journey unreadable: %v", c.Name, typ, data, err)
		}
	})
}

// FuzzConsumersHandleRawMessage: any bytes on the topic never panic a consumer and are skipped (nil).
func FuzzConsumersHandleRawMessage(f *testing.F) {
	f.Add(uint8(0), []byte(`{}`))
	f.Add(uint8(1), []byte(`not json`))
	f.Add(uint8(2), []byte{0x00, 0xff, '{'})
	f.Add(uint8(3), []byte(`{"specversion":"1.0","id":"1","source":"/s","type":"t"}`))
	f.Add(uint8(4), []byte(`{"specversion":"0.3","id":"1","source":"/s","type":"t"}`))
	f.Fuzz(func(t *testing.T, which uint8, raw []byte) {
		rig := newFuzzRig(t, 0)
		c := rig.consumers[int(which)%len(rig.consumers)]
		if err := c.HandleMessage(t.Context(), raw); err != nil && !errors.Is(err, inbound.ErrPoison) {
			t.Fatalf("%s returned %v for raw %q", c.Name, err, raw)
		}
	})
}
