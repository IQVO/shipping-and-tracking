---
id: domain-events
title: Domain events
sidebar_label: Domain events
description: "Every event Shipping & Tracking publishes and consumes: full CloudEvents types, topics, keys, data fields, producing use cases, consumers and idempotency."
---

# Domain events

Every event this context publishes and consumes, from `internal/adapters/outbound/kafka/encoder.go` (payloads), `internal/adapters/inbound/kafka/handlers.go` (consumed payloads) and the contract `apis/asyncapi.yaml`. The catalogue with failure behaviour is on [Event catalogue](/docs/api-reference/events); the domain-wide rules are on the central [event standard](https://iqvo.github.io/warehouse-docs/network/strategic-design/event-standard-cloudevents).

## Envelope

Every Kafka message is a CloudEvents 1.0 event in structured JSON mode, built only by `internal/adapters/kafka/cloudevents/cloudevents.go`.

| Attribute | Value |
| --- | --- |
| `specversion` | `1.0` |
| `id` | A UUID minted once when the outbox row is written (`outbox_events.event_id`): a relay retry re-sends the same `id` |
| `source` | `/retailnetwork/shipping-and-tracking` |
| `type` | `com.retailnetwork.logistics.shipping-and-tracking.<entity>.<EventName>`, entity `label` or `journey` |
| `subject` | The aggregate root id: `labelRef` for `label` events, `trackingNumber` for `journey` events |
| `time` | The instant of the change from the service clock (`OccurredAt`), UTC |
| `datacontenttype` | `application/json` |
| `dataschema` | `urn:retailnetwork:shipping-and-tracking:events:<EventName>:v1` |
| Kafka topic | `retailnetwork.shipping-and-tracking.events` |
| Kafka key | Same as `subject`, so one journey's events stay in order on one partition |

Every event leaves through the transactional outbox, in the same transaction as the aggregate change. No event carries a ship-to address or any part of it. Payload timestamps are RFC 3339 UTC strings; `data` is camelCase.

## Published

| Event | Full `type` | Subject and key | Producing use case | Consumers (per the AsyncAPI) |
| --- | --- | --- | --- | --- |
| `LabelIssued` | `com.retailnetwork.logistics.shipping-and-tracking.label.LabelIssued` | `labelRef` | `IssueLabel` | linehaul-transportation, customer-ordering, last-mile-delivery |
| `LabelVoided` | `...label.LabelVoided` | `labelRef` | `VoidLabel` | customer-ordering, linehaul-transportation |
| `PackageScanned` | `...journey.PackageScanned` | `trackingNumber` | `RecordScan`, `ApplyScans` (every applied scan) | none named |
| `PackageHandedOver` | `...journey.PackageHandedOver` | `trackingNumber` | a scan taking `LABELLED` to `HANDED_OVER` | node-performance |
| `PackageDelivered` | `...journey.PackageDelivered` | `trackingNumber` | a scan taking `OUT_FOR_DELIVERY` to `DELIVERED` | delivery-promise, order-sourcing, customer-ordering |
| `PackageExceptionRaised` | `...journey.PackageExceptionRaised` | `trackingNumber` | `SweepSilence` (`RaiseException`) | delivery-promise, customer-ordering |
| `PackageReturned` | `...journey.PackageReturned` | `trackingNumber` | `ReturnToSender` | delivery-promise |
| `PackageLost` | `...journey.PackageLost` | `trackingNumber` | `SweepSilence` (`DeclareLost`) | delivery-promise |
| `PackageEtaWindowAssigned` | `...journey.PackageEtaWindowAssigned` | `trackingNumber` | `ApplyEtaWindows` (`AssignEta`) | customer-ordering (tracking view) |
| `PackageDeliveryPointFlagged` | `...journey.PackageDeliveryPointFlagged` | `trackingNumber` | `RelayDeliveryPointFlag`, one per package of the stop | customer-ordering |
| `PackageHandedToCarrier` | `...journey.PackageHandedToCarrier` | `trackingNumber` | a scan taking `AT_STATION` to `WITH_CARRIER` | delivery-promise |
| `PackageReadyForCollection` | `...journey.PackageReadyForCollection` | `trackingNumber` | a scan taking the journey to `READY_FOR_COLLECTION` | delivery-promise |
| `PackageCollected` | `...journey.PackageCollected` | `trackingNumber` | a scan taking the journey to `COLLECTED` | none named |

The consumer column comes from the AsyncAPI descriptions; this repository does not verify that each consumer is deployed. In the table `...` abbreviates `com.retailnetwork.logistics.shipping-and-tracking`.

### LabelIssued

Source: `internal/domain/label/events.go`, `labelIssuedData`.

| Field | Type | Meaning |
| --- | --- | --- |
| `labelRef` | string | Identity of the label |
| `trackingNumber` | string | The package's network-wide unique id |
| `poNumber` | string | The purchase order the package belongs to |
| `assignmentId` | string | The fulfillment assignment behind the purchase order |
| `orderId` | string | The customer order (additive field, ADR 0002 A12) |
| `packageNo` | integer | Package number within the purchase order |
| `tier` | enum `SAME_DAY`, `NEXT_DAY`, `TWO_DAY`, `STANDARD` | Service tier printed on the label |
| `carrier` | string | `RN-EXPRESS` or `RN-GROUND` |
| `stopKey` | string | Opaque HMAC-SHA-256 of the normalised ship-to address, 64 lower-case hex characters. The address itself never leaves this context |
| `destinationPostalPrefix` | string | The first five letters or digits of the normalised postal code |
| `destinationStationNodeId` | string, optional | The delivery station of the area covering `destinationPostalPrefix` (ADR 0019): a node id only, omitted when no station is known for the prefix and on a reverse label |

### LabelVoided

| Field | Type | Meaning |
| --- | --- | --- |
| `labelRef` | string | Identity of the label |
| `trackingNumber` | string | Tracking number of the voided label |
| `reason` | string | Why it was voided, 1 to 500 characters |

### PackageScanned

Source: `internal/domain/journey/events.go`, `packageScannedData`.

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `scanId` | string | Identity of the applied scan |
| `nodeId` | string | Where the package was observed |
| `scanType` | enum, the eight scan types | Kind of observation |
| `at` | timestamp | When it was observed (the scan's own time) |
| `state` | enum, the nine journey states | Journey state after the scan |

### PackageHandedOver

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `poNumber` | string | The purchase order, so node-performance can compare with its required ship-by |
| `nodeId` | string | The vendor node it left (origin of the pickup departure) |
| `handedOverAt` | timestamp | The handover instant |

### PackageDelivered

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `assignmentId` | string | The assignment, for order-sourcing |
| `orderId` | string | The customer order |
| `deliveredAt` | timestamp | Time of the successful attempt |

### PackageExceptionRaised

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `assignmentId` | string | The assignment |
| `orderId` | string | The customer order |
| `reason` | string | `NO_SCAN`, the only reason |
| `at` | timestamp | When the exception was raised (the sweep's clock) |

### PackageReturned

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `orderId` | string | The customer order |
| `returnedAt` | timestamp | The `at` of the consumed `PackageReturnInitiated` |

### PackageLost

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `orderId` | string | The customer order |
| `declaredAt` | timestamp | When the sweep declared the package lost |

### PackageEtaWindowAssigned

Source: `internal/domain/journey/journey_eta.go`, `packageEtaWindowAssignedData` (ADR 0013). Not a scan: the state does not change.

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `assignmentId` | string | The assignment |
| `orderId` | string | The customer order |
| `etaStart` | timestamp | Start of the day-of ETA window, as last-mile-delivery stated it |
| `etaEnd` | timestamp | End of the window, after `etaStart` |
| `assignedAt` | timestamp | The route start instant: the CloudEvents `time` of the consumed `StopEtaWindowAssigned`. A window is current only while the journey is `OUT_FOR_DELIVERY` and `assignedAt` is not before the last applied scan |

### PackageDeliveryPointFlagged

Source: `internal/adapters/outbound/kafka/encoder_point_flag.go`, `packageDeliveryPointFlaggedData` (ADR 0014). Not a scan: the state does not change. A newer flag replaces an older one.

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `assignmentId` | string | The assignment |
| `orderId` | string | The customer order, so customer-ordering can warn the shopper |
| `reason` | enum `NOT_HOME`, `ACCESS_PROBLEM` | Why last-mile-delivery flagged the delivery point |
| `flaggedAt` | timestamp | When the flag was raised, from the consumed `DeliveryPointFlagged` |

### PackageHandedToCarrier

Source: `internal/adapters/outbound/kafka/encoder_carrier.go`, `packageHandedToCarrierData` (ADR 0015). Raised once per journey.

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `assignmentId` | string | The assignment |
| `orderId` | string | The customer order |
| `carrierId` | string | The carrier chosen at the station (ADR 0015) |
| `handoffNodeId` | string | The handoff node of the chosen carrier option |
| `destinationPostalPrefix` | string | The label's postal prefix |
| `handedAt` | timestamp | The time of the handoff scan |

### PackageReadyForCollection

Source: `internal/adapters/outbound/kafka/encoder_pickup.go`, `readyForCollectionData` (ADR 0016).

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `assignmentId` | string | The assignment |
| `orderId` | string | The customer order |
| `pickupPointId` | string | The pickup point the package was deposited at |
| `readyForCollectionAt` | timestamp | The time of the deposit scan |
| `holdUntil` | timestamp | The retention deadline the uncollected sweep returns the package after |

### PackageCollected

Source: `internal/adapters/outbound/kafka/encoder_pickup.go`, `collectedData` (ADR 0016). `COLLECTED` is terminal.

| Field | Type | Meaning |
| --- | --- | --- |
| `trackingNumber` | string | The package |
| `assignmentId` | string | The assignment |
| `orderId` | string | The customer order |
| `pickupPointId` | string | The pickup point |
| `collectedAt` | timestamp | The time of the collection scan |
| `proofCode` | string | Optional; omitted when no proof was taken |

### Example envelope: PackageDelivered

`PackageDelivered` closes the journey and is what delivery-promise and order-sourcing react to. The values are synthetic.

```json
{
  "specversion": "1.0",
  "id": "5b6f2a0e-8d1c-4f7a-9c3e-2a41d7e9b0c4",
  "source": "/retailnetwork/shipping-and-tracking",
  "type": "com.retailnetwork.logistics.shipping-and-tracking.journey.PackageDelivered",
  "subject": "RN7K3Q2M4B6D5F2XAB",
  "time": "2026-10-22T17:42:12Z",
  "datacontenttype": "application/json",
  "dataschema": "urn:retailnetwork:shipping-and-tracking:events:PackageDelivered:v1",
  "data": {
    "trackingNumber": "RN7K3Q2M4B6D5F2XAB",
    "assignmentId": "asg-7f3c21",
    "orderId": "ord-20261021-0091",
    "deliveredAt": "2026-10-22T17:42:10Z"
  }
}
```

## Consumed

Source: `internal/adapters/inbound/kafka/handlers.go`, `handlers_lastmile.go` and `handlers_nodetopology.go`. Consumers dispatch on the full `type` string, never on a suffix; unknown types and unknown fields are ignored.

| Producer | Full `type` | Topic | Fields used | What this context does |
| --- | --- | --- | --- | --- |
| vendor-connectivity | `com.retailnetwork.partner.vendor-connectivity.purchaseorder.VendorShipmentConfirmed` | `retailnetwork.vendor-connectivity.events` | `poNumber`, `nodeId`, `trackingNumbers`, `shippedAt` | One `SHIPMENT_CONFIRMED` scan per tracking number at `nodeId`. It is applied and raises `PackageScanned`, but a `LABELLED` journey stays `LABELLED` (handover comes from the pickup scan) |
| linehaul-transportation | `com.retailnetwork.logistics.linehaul-transportation.load.LoadDeparted` | `retailnetwork.linehaul-transportation.events` | `originNodeId`, `trackingNumbers`, `departedAt`, `departureKind` | One scan per tracking number at `originNodeId`. Kind `PICKUP` (or no kind on a `LABELLED` journey) is `PICKUP_DEPARTURE`, the handover. Any other kind is `DEPARTURE` |
| linehaul-transportation | `...load.LoadArrived` | same topic | `destinationNodeId`, `trackingNumbers`, `arrivedAt`, `nodeType` (or `destinationNodeType`) | `STATION_ARRIVAL` when the node type is `DELIVERY_STATION`, otherwise `TRANSIT_ARRIVAL` |
| last-mile-delivery | `com.retailnetwork.logistics.last-mile-delivery.route.PackageOutForDelivery` | `retailnetwork.last-mile-delivery.events` | `trackingNumber`, `stationNodeId`, `at` | `OUT_FOR_DELIVERY` scan at `stationNodeId` |
| last-mile-delivery | `...route.DeliveryAttempted` | same topic | `trackingNumber`, `outcome`, `at` | Outcome `DELIVERED` gives a `DELIVERED` scan, any other outcome `DELIVERY_FAILED`. The event has no node id: the scan takes the node of the journey's last applied scan |
| last-mile-delivery | `...packageattempthistory.PackageReturnInitiated` (the `route` spelling is accepted) | same topic | `trackingNumber`, `at` | `ReturnToSender`: `AT_STATION` to `RETURNED`, raising `PackageReturned` |
| last-mile-delivery | `...route.StopEtaWindowAssigned` | same topic | `trackingNumbers`, `etaStart`, `etaEnd`; the CloudEvents `time` is the `assignedAt` | `ApplyEtaWindows`: `AssignEta` on every package of the stop, raising `PackageEtaWindowAssigned`. A stale window, a closed journey and an unknown tracking number are counted and acknowledged; `stopNo`, `stopKey` and `routeId` are not kept |
| last-mile-delivery | `...deliverypointprofile.DeliveryPointFlagged` (ADR 0014) | same topic | `trackingNumbers`, `reason` (`NOT_HOME` or `ACCESS_PROBLEM`), `flaggedAt`; `stopKey` and `failures` are not used | `RelayDeliveryPointFlag`: stores the flag on every journey of the stop and raises `PackageDeliveryPointFlagged` per package. A stale flag, a closed journey and an unknown tracking number are counted and acknowledged |
| offer-availability | `com.retailnetwork.commerce.offer-availability.catalogitem.CatalogItemCreated` | `retailnetwork.offer-availability.events` | `catalogItemId`, `title`, `lengthMm`, `widthMm`, `heightMm`, `weightG`, `hazmat`, `fragile` | Upsert of `catalog_dimensions` |
| node-topology | `com.retailnetwork.logistics.node-topology.servicearea.ServiceAreaAssigned` (ADR 0015) | `retailnetwork.node-topology.events` | `postalPrefix`, `assignmentVersion`, `deliveryMode`, `carriers`, `deliveryStationNodeId` (kept, ADR 0019); `regionId` is read and dropped | Upsert of `area_modes`, only when `assignmentVersion` is newer than the stored row; an equal version also fills a station the stored row lacks (ADR 0019). An absent `deliveryMode` and `carriers` mean `NETWORK_ROUTE` with no options |
| node-topology | `...node.NodeRegistered` (ADR 0016, ADR 0018) | same topic | every node type: `nodeId`, `postalCode`; a pickup point also: `nodeType`, `servingStationNodeId` | `NoteNodeDestination`: upserts the node's row of `node_destinations` with the prefix derived from `postalCode` (`shipto.NodePrefix`: the first five characters from A-Z 0-9; an unusable code keeps the node with an empty prefix). Then, for a `PICKUP_POINT` node only, `NotePickupPoint` adds a pickup-point row in state `PROPOSED`. A registration without a `nodeId` is dead-lettered |
| node-topology | `...node.NodeActivated`, `...node.NodeSuspended`, `...node.NodeRetired` (ADR 0016) | same topic | `nodeId` | Sets the state of the pickup-point row the view holds to `ACTIVE`, `SUSPENDED` or `RETIRED` and changes nothing else: station and prefix come from `NodeRegistered` alone. A node with no pickup-point row (every node of another type) is acknowledged without an effect and no row is made; a `RETIRED` row is kept and never revived (`usecases/points.go`, `NotePickupPoint.ExecuteStatus`; ADR 0016 addendum 2026-11-18). They never reach `node_destinations`: a status fact can neither demote nor erase a node's prefix |
| last-mile-delivery | `...deliveryhold.DeliveryHoldAccepted` (ADR 0023) | `retailnetwork.last-mile-delivery.events` | `assignmentId`, `notBeforeDate` | `NoteDeliveryHold`: upsert of `delivery_holds`. Nothing is published |

### Idempotency

- **Inbox.** `ApplyScans` and `ReturnToSender` claim `(consumer, CloudEvents id)` in `processed_events` first, in the same transaction as every journey change of the event. A message whose id is already claimed is acknowledged and skipped. `RecordCatalogItem` claims the same way.
- **Per-scan dedupe.** One load event names many tracking numbers. The scan id is `<CloudEvents id>:<trackingNumber>`, so a scan is applied once per package even if the claim were lost. A duplicate scan is counted and acknowledged, never retried.
- **Out of order and no edge.** Stored with `applied=false`, counted, acknowledged.
- **Closed journeys.** Counted and acknowledged; a scan after delivery is a producer-side anomaly, not a retry case.
- **Unknown tracking number.** One this context never issued is counted and acknowledged. There is no dead-letter for it.
- **Read model.** `catalog_dimensions` is an upsert on `catalogItemId` and is naturally idempotent.
- **One inbox identity per fold of `NodeRegistered`.** The pickup-point fold claims the event id as consumer `node-topology`, the node destination fold as `node-topology.node-destinations` (`internal/adapters/inbound/kafka/handlers.go`), each in its own transaction. A redelivered id is skipped by whichever fold already claimed it; an id the older fold claimed before ADR 0018 is still new to the node destination fold, which is what lets a replay of the topic fill `node_destinations` (see the [runbook](/docs/operations/runbook)).
- **Dead letters.** A transient failure retries with capped backoff and is then written to `<topic>.dlq`; a handled type whose payload can never be applied is dead-lettered at once.
