# ADR 0023: a held package is not silent

## Status

Accepted (2026-12-27). Narrows ADR 0002 A7 for one state.

## Context

A shopper may move a delivery to a later day. last-mile-delivery then accepts a delivery hold (its ADR
0026): no delivery wave dated before a station local date takes the packages of the assignment, so a
package that arrives early waits at its station with no scan. ExceptionOnSilence would raise `NO_SCAN`
after the tier window, and delivery-promise would flag the promise at risk.

## Decision

- **Consume** `com.retailnetwork.logistics.last-mile-delivery.deliveryhold.DeliveryHoldAccepted`
  (`assignmentId`, `notBeforeDate`; other fields ignored) in the last-mile consumer group, deduplicated in
  the inbox. `DeliveryHoldRefused` stays ignored: nothing is held.
- **Copy** it into `delivery_holds(assignment_id, not_before)`. A later hold of the same assignment replaces
  the earlier one, as in last-mile-delivery. The key is the assignment, so a label issued after the hold is
  covered too.
- **Silence.** For an `AT_STATION` journey only, the window starts at the later of the last applied scan and
  the lift of the hold. Transit, the route, carrier custody and the loss rule (`IN_TRANSIT` only) are unchanged.
- **Lift.** The hold lifts at 12:00 UTC of `not_before`, the start of that date at UTC-12. This context does
  not know the station's time zone; reading the westernmost one, as last-mile-delivery does when it does not
  know it either, means no exception is raised before the date has started at the station.
- Nothing is published and no journey is written.

## Consequences

- A held package that does go missing at its station is reported one tier window after the lift.
- East of UTC-12 the window starts some hours later than the station's local midnight.
- An exception already raised for the current silence stays; the hold does not withdraw it.
- Holds published before this consumer is deployed are not read again, so the policy that asks for changes
  (customer-ordering) stays off until then.
- Rows are not purged: one small row per held assignment, no personal data.
