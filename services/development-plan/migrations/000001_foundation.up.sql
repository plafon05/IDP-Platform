CREATE TABLE outbox (
 event_id uuid PRIMARY KEY,
 event_type text NOT NULL,
 aggregate_id uuid NOT NULL,
 aggregate_version bigint NOT NULL CHECK (aggregate_version > 0),
 schema_version integer NOT NULL CHECK (schema_version > 0),
 occurred_at timestamptz NOT NULL,
 payload jsonb NOT NULL,
 published_at timestamptz,
 attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0)
);
CREATE INDEX outbox_pending ON outbox (occurred_at) WHERE published_at IS NULL;
CREATE TABLE processed_events (
 event_id uuid PRIMARY KEY,
 processed_at timestamptz NOT NULL DEFAULT now()
);
GRANT SELECT ON schema_migrations TO development_plan;
GRANT SELECT, INSERT, UPDATE, DELETE ON outbox, processed_events TO development_plan;
