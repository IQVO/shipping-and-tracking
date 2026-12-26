package a2a

import (
	"fmt"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// A client-chosen skill id never names the span or reaches its status.
func TestSkillSpansCarryNoClientText(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	tp := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(tp) })
	w := newWire(t, depsOver(seededJourneys(t)))

	w.skill(t, "private-skill", map[string]any{})

	spans := rec.Ended()
	if len(spans) != 1 || spans[0].Name() != "a2a.skill unknown" || spans[0].Status().Code != codes.Error {
		t.Fatalf("spans = %v", spans)
	}
	if strings.Contains(fmt.Sprint(spans[0].Attributes(), spans[0].Status()), "private") {
		t.Error("the span carries client text")
	}
}
