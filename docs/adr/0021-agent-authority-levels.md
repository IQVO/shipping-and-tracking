# ADR 0021: Agent authority levels on every MCP tool and A2A skill (AS-1)

## Status

Accepted (2026-12-06). Adopts the fleet rule `agent-authority` (Agentic Standard v2, AS-1) for this context. It changes
no tool, skill, argument, annotation or use case: it adds a declaration to the surfaces
[ADR 0006](./0006-mcp-server-adoption.md) and [ADR 0009](./0009-a2a-inbound-adapter.md) already define.

## Context

The fleet capability graph (warehouse-docs `docs/architecture/agent-capability-graph.json`) resolves an agent intent
against every context's tools and skills and derives the confirmation a caller must apply from each route's authority
level. Both routes of this context were listed as `unclassified`: the MCP tool `get_journey` and the A2A skill
`get_journey` declared no level.

The levels (fleet rule): **L1** inform, reads facts and changes nothing; **L2** recommend, returns a proposal or a
ranking and changes nothing (read-only, raises no event); **L3** act on approval, changes state (idempotency key, a
human confirmation between the proposal and the call); **L4** acts within an envelope, only where an ADR of the owning
context grants it. The level documents the gating the CALLER applies: these surfaces are unauthenticated (fleet-wide
revert 2026-09-11), so the level is a declaration, not access control.

Both agent surfaces are read-only by charter (ADR 0006, ADR 0009): labels, voids, scans, handoffs and pickups are
written only through REST and the event consumers of `cmd/api`, so neither `cmd/mcp` nor `cmd/a2a` holds a write use
case (`TestMCPServerIsReadOnly` pins it). shipping-and-tracking makes no agent call to a sibling context, so there is
no outbound route to classify.

## Decision

1. **MCP.** The `get_journey` `mcp.Tool` registers `Meta: authorityL1Meta()`, i.e. `_meta["com.warehouse/authority"]`
   on `tools/list` (`internal/adapters/inbound/mcp/authority.go`). Only L1 is in use, so only the L1 constant and a
   no-argument helper exist (the unused/unparam linters reject dead levels); a future L2/L3 tool adds its own.
2. **A2A.** The Agent Card skill carries exactly one `authority:L<n>` tag beside its existing `read` tag.
3. **Levels.**

   | Surface | Tool / skill | ReadOnlyHint / tag | Level | Why |
   | --- | --- | --- | --- | --- |
   | MCP | `get_journey` | true | L1 | Returns the recorded journey of one package (`GetJourney`): state, label identity, handover/delivery instants, the day-of ETA window and every stored scan. |
   | A2A | `get_journey` | read | L1 | Same use case and output as the MCP tool. |

   **Why the ETA window is L1, not L2.** The day-of ETA window ([ADR 0013](./0013-day-of-eta-window-on-the-journey.md))
   is the only forward-looking value on the surface, so it was weighed against L2. It is a fact received from
   last-mile-delivery and stored on the journey before any read; the tool only returns it, and only while the package
   is out for delivery. No tool or skill proposes, ranks or suggests an action, so none is L2. There is no write, so
   nothing is L3, and no ADR grants L4.
4. **No surface change.** The MCP tool already declared `ReadOnlyHint: true`, so no hint changed; the skill keeps its
   `read` tag and description.
5. **Pinned.** `testdata/tool_registry.golden.json` (this repo's golden is the full `tools/list` JSON, not a TSV)
   gains `_meta.com.warehouse/authority` on the tool. `TestEveryAgentToolDeclaresAuthority` runs in both adapter
   packages: the MCP half lists the whole registry over the real server and asserts exactly one valid level per tool,
   ReadOnlyHint false ⇒ L3, read-only ⇒ L1 or L2, and the level of the table above (an unknown or missing tool fails
   too); the A2A half asserts the same on the Agent Card (`write` tag ⇒ L3, otherwise L1/L2). Each half has a table
   test proving the sensor fails on a missing, duplicated, unknown, L4 or mismatched level. Deleting the declaration
   turns the fitness test and the golden red.

## Consequences

- The fleet catalogue can classify this context's two routes instead of listing them `unclassified`: both become
  confirmation `none`.
- A new tool or skill cannot ship untagged: the fitness tests reject an undeclared or unlisted one, and the golden
  makes every level change a reviewed diff.
- A future write tool or skill needs its own ADR amending the read-only charter (ADR 0006, ADR 0009) and lands as L3;
  a future recommendation lands as L2 and must stay read-only.
- Not done here: agent attribution (AS-3) has nothing to stamp without a write; the MCP handler, resources and
  prompts are unchanged. A released system bundle is a snapshot of that release and is not edited; the next release
  bundle carries the tags.
