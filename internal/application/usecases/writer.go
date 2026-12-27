// Package usecases holds the application's use cases, one per command or query
// of the model and per operation of apis/openapi.yaml. Every command follows one
// shape inside ONE ports.UnitOfWork: load the aggregates, call the domain, save
// them and append the raised events to the outbox, then return a view. Domain,
// shared and port errors pass through unchanged (errors.Is keeps working): the
// HTTP adapter maps them to problem types.
package usecases

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/claudioed/shipping-and-tracking/internal/application/ports"
	"github.com/claudioed/shipping-and-tracking/internal/domain/shared"
)

// Deps bundles the ports the use cases need.
type Deps struct {
	Labels    ports.LabelRepository
	Snapshots ports.ShipToSnapshots
	Journeys  ports.JourneyRepository
	Catalog   ports.CatalogDimensionsView
	Inbox     ports.ProcessedEvents
	Outbox    ports.EventOutbox
	UoW       ports.UnitOfWork
	Clock     ports.Clock
	IDs       ports.IDGenerator
	ShipTo    ports.ShipToGateway
	Sealer    ports.ShipToSealer
	StopKeys  ports.StopKeyer
	// PickupHoldDays is the retention window of an uncollected pickup
	// package (ADR 0016); zero means the default of seven days.
	PickupHoldDays int
	// AreaModes is the local read model of node-topology's service-area
	// delivery mode (ADR 0015); nil disables the carrier-choice branch (tests).
	AreaModes ports.AreaModeView
	// PickupPoints is the local copy of node-topology's pickup points (ADR 0016).
	PickupPoints ports.PickupPointView
	// NodeDestinations is the local copy of the destination prefix of every
	// node of node-topology (ADR 0018); only a return label that names its
	// destination by node reads it.
	NodeDestinations ports.NodeDestinationView
	// Holds is the delivery holds of last-mile-delivery (ADR 0023).
	Holds ports.DeliveryHolds
	// Metrics records the business outcome of each label-issue attempt; nil
	// records nothing, so unit tests need no wiring.
	Metrics ports.LabelMetrics
}

// metrics returns the configured LabelMetrics or a no-op.
func (d Deps) metrics() ports.LabelMetrics {
	if d.Metrics != nil {
		return d.Metrics
	}
	return noMetrics{}
}

// noMetrics is the LabelMetrics of a Deps without one.
type noMetrics struct{}

func (noMetrics) LabelIssued(context.Context)           {}
func (noMetrics) LabelRejected(context.Context, string) {}

// writer is what every command embeds.
type writer struct{ Deps }

// DefaultPickupHoldDays is the retention window of an uncollected pickup
// package when no configuration names one (ADR 0016).
const DefaultPickupHoldDays = 7

func (w writer) holdDays() int {
	if w.PickupHoldDays > 0 {
		return w.PickupHoldDays
	}
	return DefaultPickupHoldDays
}

// now returns the clock's current time in UTC.
func (w writer) now() time.Time { return w.Clock.Now().UTC() }

// publish appends the raised events to the outbox, on the ctx of the unit of work.
func (w writer) publish(ctx context.Context, events []shared.Event) error {
	if err := w.Outbox.Append(ctx, events...); err != nil {
		return fmt.Errorf("append events to outbox: %w", err)
	}
	return nil
}

// maxAttempts bounds how often a unit is rerun after ErrConcurrentUpdate
// (ADR 0002 A15).
const maxAttempts = 3

// transact runs attempt in a unit of work. A ports.ErrConcurrentUpdate means
// another writer got in between the load and the save, so the whole attempt
// (load, domain call, save, outbox) runs again on fresh state, up to
// maxAttempts times, before the conflict is reported.
func transact[T any](ctx context.Context, uow ports.UnitOfWork, attempt func(ctx context.Context) (T, error)) (T, error) {
	var out T
	run := func(ctx context.Context) error {
		v, err := attempt(ctx)
		if err != nil {
			return err
		}
		out = v
		return nil
	}
	var err error
	for i := 0; i < maxAttempts; i++ {
		err = uow.Do(ctx, run)
		if !errors.Is(err, ports.ErrConcurrentUpdate) {
			break
		}
	}
	if err != nil {
		var zero T
		return zero, err
	}
	return out, nil
}

// found reports whether a lookup hit: a nil error is a hit, ports.ErrNotFound
// a miss, anything else a failure.
func found(err error) (bool, error) {
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ports.ErrNotFound):
		return false, nil
	default:
		return false, err
	}
}
