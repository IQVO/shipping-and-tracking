package kafka

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	kafkago "github.com/segmentio/kafka-go"
)

// Decode and validation errors quote the payload: neither the log nor the
// dead-letter headers may carry it.
func TestPoisonEvent_ErrorTextCarriesNoPayload(t *testing.T) {
	for name, data := range map[string]map[string]any{
		"wrong type":       {"trackingNumber": "STT1", "declaredAt": "s3cret"},
		"subject mismatch": {"trackingNumber": "s3cret", "declaredAt": businessRFC},
	} {
		var logs bytes.Buffer
		dlq := &runDLQ{}
		msg := kafkago.Message{Topic: OwnEventsTopic, Value: ownEvent(t, entityJourney, "PackageLost", "STT1", data)}
		c := analyticsConsumer(&fakeProjection{}, dlq, slog.New(slog.NewJSONHandler(&logs, nil)))
		if err := c.HandleMessage(context.Background(), msg); err != nil || len(dlq.msgs) != 1 {
			t.Fatalf("%s: err %v, dead letters %d", name, err, len(dlq.msgs))
		}
		telemetry := logs.String()
		for _, h := range dlq.msgs[0].Headers {
			telemetry += " " + string(h.Value)
		}
		if strings.Contains(telemetry, "s3cret") {
			t.Errorf("%s: payload leaked: %s", name, telemetry)
		}
	}
}

func TestDescribeErr_PostgresTextIsReducedToItsSQLState(t *testing.T) {
	got := describeErr(fmt.Errorf("apply: %w", &pgconn.PgError{Code: "22P02", Message: `invalid input: "s3cret"`}))
	if got != "postgres error, SQLSTATE 22P02" {
		t.Errorf("describeErr = %q", got)
	}
}
