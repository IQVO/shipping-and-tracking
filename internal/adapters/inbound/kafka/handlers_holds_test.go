package kafka_test

import (
	"context"
	"errors"
	"testing"
	"time"

	inbound "github.com/claudioed/shipping-and-tracking/internal/adapters/inbound/kafka"
	"github.com/claudioed/shipping-and-tracking/internal/application/usecases"
)

const deliveryHoldAcceptedType = "com.retailnetwork.logistics.last-mile-delivery.deliveryhold.DeliveryHoldAccepted"

func holdConsumer(holds *fakeHolds) *inbound.Consumer {
	return consumerOf(inbound.LastMileHandlers(&fakeScans{}, &fakeReturner{}, &fakeEtas{}, &fakeFlagger{}, holds, quiet), true)
}

func TestDeliveryHoldAcceptedIsDispatchedOnTheFullTypeAndMapped(t *testing.T) {
	if inbound.TypeDeliveryHoldAccepted != deliveryHoldAcceptedType {
		t.Fatalf("type = %q", inbound.TypeDeliveryHoldAccepted)
	}
	holds := &fakeHolds{}
	data := `{"changeId":"c-9001","orderId":"o-1001","groupNo":1,"assignmentId":"asg-5531","notBeforeDate":"2026-10-26"}`
	if err := holdConsumer(holds).HandleMessage(context.Background(), envelope(t, "ev-hold", deliveryHoldAcceptedType, data)); err != nil {
		t.Fatal(err)
	}
	want := usecases.NoteDeliveryHoldCmd{Consumer: inbound.ConsumerLastMile, EventID: "ev-hold", AssignmentID: "asg-5531",
		NotBefore: time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)}
	if len(holds.cmds) != 1 || holds.cmds[0] != want {
		t.Fatalf("cmds = %+v, want %+v", holds.cmds, want)
	}
}

func TestDeliveryHoldAcceptedBadPayloadsAreDeadLettered(t *testing.T) {
	bad := map[string]string{
		"no assignment":    `{"notBeforeDate":"2026-10-26"}`,
		"no date":          `{"assignmentId":"asg-1"}`,
		"an instant":       `{"assignmentId":"asg-1","notBeforeDate":"2026-10-26T00:00:00Z"}`,
		"the zero date":    `{"assignmentId":"asg-1","notBeforeDate":"0001-01-01"}`,
		"date wrong type":  `{"assignmentId":"asg-1","notBeforeDate":7}`,
		"blank assignment": `{"assignmentId":"  ","notBeforeDate":"2026-10-26"}`,
	}
	for name, data := range bad {
		t.Run(name, func(t *testing.T) {
			holds := &fakeHolds{}
			if err := holdConsumer(holds).HandleMessage(context.Background(), envelope(t, "ev-bad", deliveryHoldAcceptedType, data)); err == nil {
				t.Fatalf("%s: a poison payload must surface to the loop so it is dead-lettered", name)
			}
			if len(holds.cmds) != 0 {
				t.Fatalf("cmds = %+v, want none", holds.cmds)
			}
		})
	}
}

func TestDeliveryHoldAcceptedFailureIsReturned(t *testing.T) {
	boom := errors.New("boom")
	data := `{"assignmentId":"asg-1","notBeforeDate":"2026-10-26"}`
	err := holdConsumer(&fakeHolds{err: boom}).HandleMessage(context.Background(), envelope(t, "ev-hold", deliveryHoldAcceptedType, data))
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want boom", err)
	}
}

type fakeHolds struct {
	cmds []usecases.NoteDeliveryHoldCmd
	err  error
}

func (f *fakeHolds) Execute(_ context.Context, cmd usecases.NoteDeliveryHoldCmd) error {
	f.cmds = append(f.cmds, cmd)
	return f.err
}
