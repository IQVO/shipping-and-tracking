# ADR 0022: Fleet observability standard v2

## Status

Accepted (2026-12-25). Extends ADR 0008; supersedes its probe rule (only `/healthz` was left out of spans and
metrics), the location of the request logger and "the relay adds no span of its own".

## Context

The fleet standard v2 (reference: order-management) closes gaps ADR 0008 left: no database or outbound-HTTP client
spans, no producer spans, no MCP tool spans, `/readyz` in traces and RED metrics, client-chosen text in span names and
payload-quoting decode errors in logs.

## Decision

- One HTTP chain, `internal/adapters/httpobs.UseObservability`, on the REST, reports, MCP, A2A and projector admin
  routers: RequestID, otelchi, request duration, active requests, request log, Recoverer. `/healthz` and `/readyz`
  are left out of spans, metrics and logs.
- `otelhttp` on the customer-ordering client; a query or fragment on the configured base URL is dropped.
- `otelpgx` tracer (statement text, never argument values) and pool statistics on every pgxpool;
  `outbound/pgtrace` reduces query errors to their SQLSTATE.
- A producer span `<topic> publish` for every relayed message and dead letter; its `traceparent` replaces the stored
  one, so a consumer parents on the publish.
- A failed handling attempt's log lines and dead-letter publish join its consumer span.
- One span per MCP `tools/call` (`mcp.tool <name>`) and A2A skill. Names a client chose report as `unknown`; spans
  carry a fixed status text or the problem title, never error or detail text.
- A decoding or validation error is logged and recorded as its class (with the JSON field or offset), never its text.
  The dead letter's `x-dlq-error` header uses the same text.
- A fitness test fails on an unwrapped JSON log handler or an untraced pgxpool.

## Consequences

- One trace shows the request, its queries, the outbound call, the publish and the consumer.
- A poller's queries (outbox relay, jobs) have no parent span and are not traced.
- Diagnosing a bad event needs the dead-letter record's payload, not only the log line.
