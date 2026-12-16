CREATE TABLE checkpoint_notices (
 recipient_id uuid NOT NULL,
 event_id uuid NOT NULL,
 checkpoint_id uuid NOT NULL,
 plan_id uuid NOT NULL,
 reached_at timestamptz NOT NULL,
 PRIMARY KEY(recipient_id,checkpoint_id)
);
CREATE INDEX checkpoint_notices_recent ON checkpoint_notices(recipient_id,reached_at DESC,checkpoint_id);
GRANT SELECT,INSERT ON checkpoint_notices TO notification;
