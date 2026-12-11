CREATE TABLE delivery_jobs (
 event_id uuid PRIMARY KEY, correlation_id text NOT NULL, recipient text,
 subject text, body text, expires_at timestamptz NOT NULL,
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','processing','delivered','failed')),
 attempts integer NOT NULL DEFAULT 0, next_attempt_at timestamptz NOT NULL DEFAULT now(), locked_until timestamptz,
 delivered_at timestamptz, error_code text
);
GRANT SELECT,INSERT,UPDATE,DELETE ON delivery_jobs TO notification;
