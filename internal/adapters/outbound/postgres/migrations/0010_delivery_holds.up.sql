-- ADR 0023: the delivery holds last-mile-delivery accepted, one per
-- assignment. The silence sweep starts the AT_STATION window after the date.
CREATE TABLE delivery_holds (
    assignment_id TEXT        PRIMARY KEY,
    not_before    DATE        NOT NULL,
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
