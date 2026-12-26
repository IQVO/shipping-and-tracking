package mcp_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Every tools/call has one span, refused calls included; a client-chosen name
// or argument never reaches it.
func TestToolCallsAreTraced(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(tp) })
	h := newHarness(t)
	seedJourney(t, h)

	for _, p := range []*sdk.CallToolParams{
		{Name: "get_journey", Arguments: map[string]any{"trackingNumber": "RN0123456789ABCDEF"}},
		{Name: "get_journey", Arguments: map[string]any{"trackingNumber": "private-value"}},
		{Name: "private-tool", Arguments: map[string]any{}},
	} {
		_, _ = h.session.CallTool(context.Background(), p)
	}

	spans := rec.Ended()
	if len(spans) != 3 {
		t.Fatalf("spans = %d, want 3", len(spans))
	}
	want := []string{"mcp.tool get_journey", "mcp.tool get_journey", "mcp.tool unknown"}
	for i, s := range spans {
		failed := s.Status().Code == codes.Error
		if s.Name() != want[i] || failed != (i > 0) {
			t.Errorf("span %d = %s %v", i, s.Name(), s.Status())
		}
		if strings.Contains(fmt.Sprint(s.Attributes(), s.Events(), s.Status()), "private") {
			t.Errorf("span %d carries client text", i)
		}
	}
}
