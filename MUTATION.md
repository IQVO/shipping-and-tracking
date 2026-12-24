# Mutation testing: known equivalent mutants

Gate: `.gremlins.yaml` (`efficacy: 97`, `mutant-coverage: 99`), run per
package by `make mutation` (CI `mutation-fast`: every `internal/domain/*`
package plus `internal/analytics/report`) and on `./internal/domain` by
`make mutation-full` (CI `mutation`). gremlins v0.6.0.

Measured 2026-11-15, after the ratchet tests: 0 not covered everywhere; the only
lived mutants are the two below, both in `journey`.

| Package | File:line | Mutator | Why it is equivalent |
|---|---|---|---|
| `internal/domain/journey` | `journey_carrier.go:33` | `CONDITIONALS_BOUNDARY` (`<` -> `<=`) | `x.CostPerPackageCents < y.CostPerPackageCents` is only reached inside `if x.CostPerPackageCents != y.CostPerPackageCents`, so the two costs are never equal there and `<` and `<=` return the same value. |
| `internal/domain/journey` | `journey_carrier.go:36` | `CONDITIONALS_BOUNDARY` (`>` -> `>=`) | Same shape: `x.TransitMinutes > y.TransitMinutes` is only reached inside `if x.TransitMinutes != y.TransitMinutes`. |

Effect on the gate: journey measures 88 killed / 2 lived = 97.78% efficacy,
so `efficacy` is 97 (strictly below it). Reaching 99 would need production code
changed to drop the redundant guard (or to compare differently), which a
test-only ratchet does not do. Every other package measures 100% / 100%.

## Wave 2: model-based tests and mutation on every PR (2026-12-19)

The `mutation-fast` CI job and `make mutation` already loop over every
`internal/domain/*` package (both class-A aggregates `journey` and `label`,
plus `shared`) and `internal/analytics/report`, with `|| exit 1`; the list is
unchanged. Added: `ulimit -v 4000000` in `mutation-fast` and in the weekly
`mutation` job of `scheduled.yml`, so a runaway mutant ends as killed instead
of exhausting the runner. Thresholds unchanged (plain numbers, 97 / 99).

Measured with gremlins v0.6.0 and this `.gremlins.yaml`, `go clean -testcache`
first, a private GOCACHE, per package (`gremlins unleash <pkg>`):

| Package | Before (origin/develop) | After (this branch) |
|---|---|---|
| `internal/domain/journey` | 88 killed, 2 lived, 0 not covered: efficacy 97.78%, mutator coverage 100% | 88 killed, 2 lived, 0 not covered: 97.78% / 100% |
| `internal/domain/label` | 52 killed, 0 lived: 100% / 100% | 52 killed, 0 lived: 100% / 100% |
| `internal/domain/shared` | 31 killed, 0 lived: 100% / 100% | 31 killed, 0 lived: 100% / 100% |
| `internal/analytics/report` | 44 killed, 0 lived: 100% / 100% | 44 killed, 0 lived: 100% / 100% |

Every package passes the gate before and after. The two journey survivors are
the equivalent `ChooseCarrier` mutants above. gremlins' own mutators were
already all killed, so the new model tests do not move the score; their
strength was checked with 31 hand mutants gremlins does not generate (event
fields, UTC normalisation in Restore, slice aliasing, idempotent replays, the
claim skip of a redelivered CloudEvent), all killed (PBT.md, "Model-based
coverage").
