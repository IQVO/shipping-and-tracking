package kafka

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/claudioed/shipping-and-tracking/internal/application/errdesc"

	"github.com/claudioed/shipping-and-tracking/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/shipping-and-tracking/internal/analytics/report"
	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// Event-derived values (CloudEvent ids, types, subjects, payload fields, decode
// and use-case errors) are external input: strip CR and LF before they reach a
// log attribute so a crafted event cannot forge a log line.

// sanitizeLog strips CR and LF from s before it is logged.
func sanitizeLog(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", "")
}

// describeErr is the text of err that may be logged or put on a span. A
// decoding or validation error quotes the payload, so it is replaced by a fixed
// class (plus the JSON field or offset), and a Postgres error by its SQLSTATE; the
// dead letter's x-dlq-error header uses the same text, next to the payload. Any
// other error keeps its sanitized text.
func describeErr(err error) string {
	var (
		typeErr   *json.UnmarshalTypeError
		syntaxErr *json.SyntaxError
		timeErr   *time.ParseError
		pgErr     interface{ SQLState() string }
	)
	switch {
	case err == nil:
		return ""
	case errors.As(err, &pgErr):
		return "postgres error, SQLSTATE " + pgErr.SQLState()
	case errors.As(err, &typeErr):
		return "malformed payload: wrong JSON type for field " + sanitizeLog(typeErr.Field)
	case errors.As(err, &syntaxErr):
		return fmt.Sprintf("malformed payload: invalid JSON at offset %d", syntaxErr.Offset)
	case errors.As(err, &timeErr):
		return "malformed payload: invalid timestamp"
	case errors.Is(err, cloudevents.ErrNotCloudEvent):
		return cloudevents.ErrNotCloudEvent.Error()
	case errors.Is(err, errBadPayload):
		return errBadPayload.Error()
	case errors.Is(err, shared.ErrValidation):
		return shared.ErrValidation.Error()
	case errors.Is(err, report.ErrRejected):
		return report.ErrRejected.Error()
	default:
		return sanitizeLog(errdesc.Safe(err))
	}
}
