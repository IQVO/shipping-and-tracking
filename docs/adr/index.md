---
id: index
title: Architecture decision records
sidebar_label: ADR index
slug: /
sidebar_position: 0
---

# Architecture decision records

The decisions of `shipping-and-tracking`, in the order they were taken. The ADR bodies
are immutable; a changed decision gets a new ADR that supersedes the old one.
The *Status* column is copied from each ADR's own `## Status` section.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](./0001-shipping-and-tracking-bounded-context.md) | Shipping & Tracking is a bounded context of the retail network | Accepted (bootstrap) |
| [0002](./0002-aggregates-and-invariants.md) | the ShippingLabel and PackageJourney aggregates, their invariants and the assumptions the model left open | Accepted (2026-10-23) |
| [0003](./0003-consumed-contracts-and-local-read-models.md) | consumed contracts, local read models, relationships and the one synchronous call | Accepted (2026-10-23) |
| [0004](./0004-cloudevents-envelope-and-type-catalogue.md) | CloudEvents envelope and type catalogue | Accepted (2026-10-23) |
| [0005](./0005-runtime-configuration-jobs-and-retention.md) | runtime: configuration, periodic jobs and retention of the technical tables | Accepted (2026-10-23) |
| [0006](./0006-mcp-server-adoption.md) | a read-only MCP server | Accepted (2026-10-24) |
| [0007](./0007-console-remote.md) | the console remote (shipping_mfe): a read-only screen over the existing REST | Accepted (2026-10-24) |
| [0008](./0008-fleet-observability-standard.md) | adopt the fleet observability standard (logs, metrics, traces) | Accepted (2026-10-26) |
| [0009](./0009-a2a-inbound-adapter.md) | an A2A inbound adapter: one read-only skill over the existing query | Accepted (2026-10-29) |
| [0010](./0010-adopt-the-fleet-rest-api-guideline.md) | adopt the fleet REST API guideline | Accepted (2026-11-01) |
| [0011](./0011-label-time-address-deliverability-check.md) | label-time address deliverability check | Accepted (2026-11-05) |
| [0012](./0012-analytics-read-side.md) | analytics read side | Accepted (2026-11-08) |
| [0013](./0013-day-of-eta-window-on-the-journey.md) | day-of ETA window on the journey | Accepted (2026-11-11) |
| [0014](./0014-relay-the-delivery-point-flag-by-order-id.md) | relay the delivery-point flag by orderId | Accepted (2026-11-11) |
| [0015](./0015-carrier-handoff-and-carrier-events-webhook.md) | carrier handoff and the external carrier webhook (C4) | Accepted (2026-11-13) |
| [0016](./0016-pickup-collection.md) | pickup collection - deposit, collect and the uncollected hold | Accepted (2026-11-13) |
| [0017](./0017-reverse-return-labels.md) | reverse labels for customer returns (C8): purpose, return-authorization link and the /return-labels route | Accepted (2026-11-14) |
| [0018](./0018-return-destination-prefix-from-the-destination-node.md) | the label owner derives the return destination prefix from the destination node (supersedes one part of 0017) | Accepted (2026-11-18) |
| [0019](./0019-destination-station-on-label-issued.md) | the delivery station of an area is kept and published as the destination station of `LabelIssued` (supersedes one part of 0015) | Accepted (2026-11-18) |
| [0020](./0020-every-problem-type-has-a-replay-class.md) | every problem type has a replay class; the not-stored list becomes the class (supersedes the 4xx storage rule of 0005 and 0010) | Accepted (2026-11-19) |
| [0021](./0021-agent-authority-levels.md) | Agent authority levels on every MCP tool and A2A skill (AS-1) | Accepted (2026-12-06) |
| [0022](./0022-fleet-observability-standard-v2.md) | Fleet observability standard v2 | Accepted (2026-12-25) |
| [0023](./0023-a-held-package-is-not-silent.md) | a held package is not silent: the delivery hold delays the AT_STATION window | Accepted (2026-12-27) |
