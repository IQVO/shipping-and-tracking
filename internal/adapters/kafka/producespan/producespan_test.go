package producespan_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/shipping-and-tracking/internal/adapters/kafka/producespan"
)

const stored = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func TestPublishSpanContinuesTheStoredTraceAndReplacesTraceparent(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp, prop := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(tp); otel.SetTextMapPropagator(prop) })

	in := []kafkago.Header{{Key: "content-type", Value: []byte("x")}, {Key: "traceparent", Value: []byte(stored)}}
	out, end := producespan.Start(producespan.Extract(context.Background(), in), "topic", in)
	end(errors.New("broker said no"))

	spans := rec.Ended()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans))
	}
	s := spans[0]
	if s.Name() != "topic publish" || s.SpanKind() != trace.SpanKindProducer || s.Status().Code != codes.Error {
		t.Errorf("span = %s %s %v", s.Name(), s.SpanKind(), s.Status())
	}
	if s.Parent().SpanID().String() != "00f067aa0ba902b7" {
		t.Errorf("parent = %s", s.Parent().SpanID())
	}
	if len(out) != 2 || out[1].Key != "traceparent" || !strings.Contains(string(out[1].Value), s.SpanContext().SpanID().String()) {
		t.Errorf("headers = %v", out)
	}
	if string(in[1].Value) != stored {
		t.Error("the input headers were modified")
	}
}
