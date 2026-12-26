package customerordering_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/shipping-and-tracking/internal/adapters/outbound/customerordering"
)

// The call has a client span, propagates its context, and neither a query on
// the configured base nor the ship-to response reaches the span.
func TestGetShipToIsTracedWithoutQueryOrPII(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp, prop := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(tp); otel.SetTextMapPropagator(prop) })

	var traceparent, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceparent, query = r.Header.Get("traceparent"), r.URL.RawQuery
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	g, err := customerordering.New(srv.URL+"?token=hidden", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.GetShipTo(context.Background(), "ord-1"); err != nil {
		t.Fatal(err)
	}

	spans := rec.Ended()
	if len(spans) != 1 || spans[0].SpanKind() != trace.SpanKindClient {
		t.Fatalf("spans = %d, want one client span", len(spans))
	}
	if query != "" || !strings.Contains(traceparent, spans[0].SpanContext().TraceID().String()) {
		t.Errorf("query = %q, traceparent = %q", query, traceparent)
	}
	for _, kv := range spans[0].Attributes() {
		for _, banned := range []string{"?", "hidden", "Ana Example", "Sample Street"} {
			if strings.Contains(kv.Value.String(), banned) {
				t.Errorf("attribute %s = %q carries %q", kv.Key, kv.Value.String(), banned)
			}
		}
	}
}
