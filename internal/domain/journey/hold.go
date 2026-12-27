package journey

import "time"

// A delivery hold (ADR 0023) is last-mile-delivery's promise that no delivery
// wave dated before a station local date takes the packages of an assignment.
// A held package waiting at its station is therefore not silent.

// holdLiftHours is how far after 00:00 UTC of the hold date the hold is over. This
// context does not know the station's time zone, so it reads the westernmost
// one (UTC-12), as last-mile-delivery does: the date has then started at every
// station and no exception is raised early.
const holdLiftHours = 12

// silenceFrom is the instant the silence window starts: the last applied scan,
// or for a held AT_STATION package the lift of the hold when that is later. The
// zero notBefore means no hold.
func (j *Journey) silenceFrom(notBefore time.Time) time.Time {
	if j.state != StateAtStation || notBefore.IsZero() {
		return j.lastScanAt
	}
	if lift := notBefore.Add(hours(holdLiftHours)); lift.After(j.lastScanAt) {
		return lift
	}
	return j.lastScanAt
}
