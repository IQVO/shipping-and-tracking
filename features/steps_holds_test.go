package features_test

import (
	"context"
	"time"

	"github.com/cucumber/godog"

	"github.com/claudioed/shipping-and-tracking/internal/application/usecases"
)

// registerHolds registers the delivery-hold step of silence_rules.feature (ADR 0023).
func (r *rules) registerHolds(sc *godog.ScenarioContext) {
	sc.Step(`^event "([^"]*)" accepts a delivery hold on assignment "([^"]*)" until "([^"]*)"$`, func(event, assignment, date string) error {
		notBefore, err := time.Parse(time.DateOnly, date)
		if err != nil {
			return err
		}
		return usecases.NewNoteDeliveryHold(r.w.deps).Execute(context.Background(), usecases.NoteDeliveryHoldCmd{
			Consumer: "last-mile-delivery", EventID: event, AssignmentID: assignment, NotBefore: notBefore,
		})
	})
}
