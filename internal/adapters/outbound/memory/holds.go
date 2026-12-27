package memory

import (
	"context"
	"fmt"
	"time"

	"github.com/claudioed/shipping-and-tracking/internal/application/ports"
)

// DeliveryHolds is the in-memory twin of ports.DeliveryHolds (ADR 0023).
type DeliveryHolds struct{ s *Store }

var _ ports.DeliveryHolds = (*DeliveryHolds)(nil)

// Holds returns the DeliveryHolds double.
func (s *Store) Holds() *DeliveryHolds { return &DeliveryHolds{s} }

// Put implements ports.DeliveryHolds.
func (r *DeliveryHolds) Put(ctx context.Context, assignmentID string, notBefore time.Time) error {
	defer r.s.enter(ctx)()
	if assignmentID == "" || notBefore.IsZero() {
		return fmt.Errorf("delivery hold put: blank assignment id or date")
	}
	r.s.st.holds[assignmentID] = notBefore.UTC()
	return nil
}

// Get implements ports.DeliveryHolds.
func (r *DeliveryHolds) Get(ctx context.Context, assignmentID string) (time.Time, error) {
	defer r.s.enter(ctx)()
	d, ok := r.s.st.holds[assignmentID]
	if !ok {
		return time.Time{}, fmt.Errorf("%w: delivery hold of %s", ports.ErrNotFound, assignmentID)
	}
	return d, nil
}
