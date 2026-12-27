package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/claudioed/shipping-and-tracking/internal/application/ports"
)

// DeliveryHoldRepo is the pgx-backed ports.DeliveryHolds (delivery_holds,
// ADR 0023).
type DeliveryHoldRepo struct{ pool *pgxpool.Pool }

// NewDeliveryHoldRepo constructs the repo over pool.
func NewDeliveryHoldRepo(pool *pgxpool.Pool) *DeliveryHoldRepo { return &DeliveryHoldRepo{pool} }

var _ ports.DeliveryHolds = (*DeliveryHoldRepo)(nil)

// Put implements ports.DeliveryHolds.
func (r *DeliveryHoldRepo) Put(ctx context.Context, assignmentID string, notBefore time.Time) error {
	if assignmentID == "" || notBefore.IsZero() {
		return fmt.Errorf("delivery hold put: blank assignment id or date")
	}
	_, err := queryFor(ctx, r.pool).Exec(ctx, `
		INSERT INTO delivery_holds (assignment_id, not_before)
		VALUES ($1, $2)
		ON CONFLICT (assignment_id) DO UPDATE SET not_before = EXCLUDED.not_before, updated_at = now()`,
		assignmentID, notBefore.UTC())
	return err
}

// Get implements ports.DeliveryHolds.
func (r *DeliveryHoldRepo) Get(ctx context.Context, assignmentID string) (time.Time, error) {
	var d time.Time
	err := queryFor(ctx, r.pool).QueryRow(ctx,
		`SELECT not_before FROM delivery_holds WHERE assignment_id = $1`, assignmentID).Scan(&d)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, fmt.Errorf("%w: delivery hold of %s", ports.ErrNotFound, assignmentID)
	}
	return d.UTC(), err
}
