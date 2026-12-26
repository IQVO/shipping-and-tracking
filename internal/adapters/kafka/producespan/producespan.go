// Package producespan is the producer span of one published Kafka message,
// shared by the outbox relay sink and the dead-letter writers.
package producespan

import (
	"context"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "shipping-and-tracking/kafka/producer"

// Start begins the "<topic> publish" span under the span context of ctx and
// returns a copy of headers carrying that span's traceparent, so consumers
// parent on the publish. headers itself is never modified. end records err and
// ends the span.
func Start(ctx context.Context, topic string, headers []kafkago.Header) (out []kafkago.Header, end func(error)) {
	ctx, span := otel.Tracer(tracerName).Start(ctx, topic+" publish",
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(topic),
			semconv.MessagingOperationName("publish"),
		),
	)
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	out = make([]kafkago.Header, 0, len(headers)+len(carrier))
	for _, h := range headers {
		if _, replaced := carrier[h.Key]; !replaced {
			out = append(out, h)
		}
	}
	for _, key := range carrier.Keys() {
		out = append(out, kafkago.Header{Key: key, Value: []byte(carrier[key])})
	}
	return out, func(err error) {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "publish failed")
		}
		span.End()
	}
}

// Extract returns ctx parented on the trace context carried in headers.
func Extract(ctx context.Context, headers []kafkago.Header) context.Context {
	carrier := propagation.MapCarrier{}
	for _, h := range headers {
		carrier[h.Key] = string(h.Value)
	}
	return otel.GetTextMapPropagator().Extract(ctx, carrier)
}
