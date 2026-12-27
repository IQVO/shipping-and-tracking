package usecases

import (
	"context"
	"time"
)

// NoteDeliveryHoldCmd is one consumed DeliveryHoldAccepted of
// last-mile-delivery (ADR 0023). NotBefore is 00:00 UTC of the station local
// date the hold runs until.
type NoteDeliveryHoldCmd struct {
	Consumer     string
	EventID      string
	AssignmentID string
	NotBefore    time.Time
}

// NoteDeliveryHold copies an accepted delivery hold, so that the silence sweep
// does not take a held package for a silent one (ADR 0023). It publishes
// nothing and touches no journey: the assignment may have none yet.
type NoteDeliveryHold struct{ writer }

// NewNoteDeliveryHold builds the use case.
func NewNoteDeliveryHold(d Deps) *NoteDeliveryHold { return &NoteDeliveryHold{writer{d}} }

// Execute claims the event id and stores the hold in one unit; a later hold of
// the same assignment replaces the earlier one. Errors: infrastructure only.
func (u *NoteDeliveryHold) Execute(ctx context.Context, cmd NoteDeliveryHoldCmd) error {
	_, err := transact(ctx, u.UoW, func(ctx context.Context) (struct{}, error) {
		claimed, err := u.Inbox.Claim(ctx, cmd.Consumer, cmd.EventID)
		if err != nil || !claimed {
			return struct{}{}, err
		}
		return struct{}{}, u.Holds.Put(ctx, cmd.AssignmentID, cmd.NotBefore)
	})
	return err
}
