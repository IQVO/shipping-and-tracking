package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/shipping-and-tracking/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

func TestDescribeErrNeverQuotesThePayload(t *testing.T) {
	const pii = "10 Sample Street"
	var n struct {
		At time.Time `json:"at"`
		N  int       `json:"n"`
	}
	_, decodeErr := cloudevents.Decode([]byte(`{"specversion":"` + pii + `"}`))
	cases := []error{
		decodeErr,
		fmt.Errorf("%w: %w", errBadPayload, json.Unmarshal([]byte(`{"at":"`+pii+`"}`), &n)),
		fmt.Errorf("%w: %w", errBadPayload, json.Unmarshal([]byte(`{"n":"`+pii+`"}`), &n)),
		fmt.Errorf("%w: %w", errBadPayload, errors.New(pii)),
		fmt.Errorf("%w: bad value %q", shared.ErrValidation, pii),
	}
	for _, err := range cases {
		if got := describeErr(err); got == "" || strings.Contains(got, "Sample") {
			t.Errorf("describeErr(%v) = %q", err, got)
		}
	}
	if got := describeErr(errors.New("db down\n")); got != "db down" {
		t.Errorf("transient = %q", got)
	}
}

// A failed attempt's error carries its consumer span, and the dead-letter
// publish made under it is a producer span of the same trace.
func TestDeadLetterPublishJoinsTheFailedConsumeTrace(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(tp) })

	msg := kafkago.Message{Topic: "t"}
	err := processTraced(context.Background(), "t", msg, func(context.Context) error {
		return fmt.Errorf("%w: %w", errBadPayload, errors.New("secret-value"))
	})
	if !errors.Is(err, errBadPayload) {
		t.Fatalf("err = %v, want it to unwrap to errBadPayload", err)
	}
	ctx := withFailedSpan(context.Background(), err)
	if derr := publishDeadLetter(ctx, discardWriter{}, "t.dlq", msg, err); derr != nil {
		t.Fatal(derr)
	}
	spans := rec.Ended()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	consume, publish := spans[0], spans[1]
	if publish.SpanKind() != trace.SpanKindProducer || publish.Parent().SpanID() != consume.SpanContext().SpanID() {
		t.Errorf("publish span %s is not a child of the consume span", publish.Name())
	}
	if strings.Contains(consume.Status().Description+fmt.Sprint(consume.Events()), "secret-value") {
		t.Error("the consume span quotes the payload")
	}
}

type discardWriter struct{}

func (discardWriter) WriteMessages(context.Context, ...kafkago.Message) error { return nil }
func (discardWriter) Close() error                                            { return nil }
