package kafka

import (
	"encoding/json"
	"testing"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/shipping-and-tracking/internal/adapters/kafka/cloudevents"
)

// FuzzAnalyticsConsumerHandleMessage: a well-formed CloudEvent of any of this context's types (or a foreign one),
// with any subject and any data, never panics and is never retried (nil: a never-failing projection and dead-letter
// writer). A valid CloudEvent of a projected type lands in exactly one place: the projection (a valid event of the
// right kind for that subject) or the dead letters; every other message lands in neither.
func FuzzAnalyticsConsumerHandleMessage(f *testing.F) {
	f.Add(uint8(0), "lbl-1", []byte(`{"labelRef":"lbl-1","trackingNumber":"STT1","tier":"NEXT_DAY"}`))
	f.Add(uint8(1), "STT1", []byte(`{"trackingNumber":"STT1","scanId":"s1","scanType":"DEPARTURE","at":"2026-11-03T11:30:00Z"}`))
	f.Add(uint8(2), "STT1", []byte(`{"trackingNumber":"STT1","deliveredAt":"2026-11-03T11:30:00Z"}`))
	f.Add(uint8(3), "STT1", []byte(`{"trackingNumber":"STT1","returnedAt":"2026-11-03T11:30:00Z"}`))
	f.Add(uint8(4), "STT1", []byte(`{"trackingNumber":"STT1","declaredAt":"2026-11-03T11:30:00Z"}`))
	f.Add(uint8(4), "STT2", []byte(`{"trackingNumber":"STT1","declaredAt":"2026-11-03T11:30:00Z"}`))
	f.Add(uint8(1), "", []byte(`null`))
	f.Add(uint8(5), "STT1", []byte(`[1]`))
	f.Add(uint8(9), "STT1", []byte(`{}`))
	f.Fuzz(func(t *testing.T, typeIdx uint8, subject string, data []byte) {
		typ := fuzzOwnType(typeIdx)
		raw, ok := fuzzOwnEnvelope(typ, subject, data)
		if !ok {
			t.Skip()
		}
		p, dlq := &fakeProjection{}, &runDLQ{}
		c := analyticsConsumer(p, dlq, nil)
		if err := c.HandleMessage(t.Context(), kafkago.Message{Topic: OwnEventsTopic, Value: raw}); err != nil {
			t.Fatalf("%s subject %q data %q: returned %v, which the loop would retry forever", typ, subject, data, err)
		}
		kind, projected := projectedKinds()[typ]
		want := 0
		// a message that is not a valid CloudEvent (e.g. a blank subject) is skipped, and committed past
		if _, derr := cloudevents.Decode(raw); derr == nil && projected {
			want = 1
		}
		if len(p.events)+len(dlq.msgs) != want {
			t.Fatalf("%s: %d projected + %d dead-lettered, want %d in total", typ, len(p.events), len(dlq.msgs), want)
		}
		for _, e := range p.events {
			subjectOK := e.TrackingNumber == subject
			if kind == "LabelIssued" {
				subjectOK = e.LabelRef == subject
			}
			if err := e.Validate(); err != nil || !subjectOK || e.Kind != kind {
				t.Fatalf("projected %+v for %s subject %q (validate: %v)", e, typ, subject, err)
			}
		}
	})
}

var fuzzOwnNames = []string{"LabelIssued", "PackageScanned", "PackageDelivered", "PackageReturned", "PackageLost", "LabelVoided", "PackageHandedOver"}

// fuzzOwnType is one of this context's types, or (past the end) a foreign one.
func fuzzOwnType(idx uint8) string {
	i := int(idx) % (len(fuzzOwnNames) + 1)
	if i == len(fuzzOwnNames) {
		return "com.retailnetwork.somebody.else.Unrelated"
	}
	entity := entityJourney
	if fuzzOwnNames[i] == "LabelIssued" || fuzzOwnNames[i] == "LabelVoided" {
		entity = entityLabel
	}
	return cloudevents.Type(entity, fuzzOwnNames[i])
}

// fuzzOwnEnvelope is a well-formed CloudEvents 1.0 message of typ around any subject and any data.
func fuzzOwnEnvelope(typ, subject string, data []byte) ([]byte, bool) {
	env := map[string]any{
		"specversion": "1.0", "id": "ev-1", "source": "/fuzz", "type": typ, "subject": subject,
		"time": "2026-11-03T12:00:00Z", "datacontenttype": "application/json",
	}
	if json.Valid(data) {
		env["data"] = json.RawMessage(data)
	} else {
		env["data"] = string(data)
	}
	raw, err := json.Marshal(env)
	return raw, err == nil
}
