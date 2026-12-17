CREATE TABLE notifications (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 event_id uuid NOT NULL,
 recipient_id uuid NOT NULL,
 category text NOT NULL CHECK(category IN ('plans','plan_status','deadlines','review','assessments','checkpoints')),
 kind text NOT NULL,
 title text NOT NULL,
 plan_id uuid,
 reminder_id uuid,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 read_at timestamptz,
 visible boolean NOT NULL DEFAULT true,
 UNIQUE(event_id,recipient_id,kind)
);
CREATE INDEX notifications_visible ON notifications(recipient_id,id DESC) WHERE visible;
CREATE INDEX notifications_unread ON notifications(recipient_id) WHERE read_at IS NULL AND visible;
CREATE TABLE notification_settings (
 recipient_id uuid NOT NULL,
 category text NOT NULL CHECK(category IN ('plans','plan_status','deadlines','review','assessments','checkpoints')),
 in_app boolean NOT NULL,
 email boolean NOT NULL,
 PRIMARY KEY(recipient_id,category)
);
ALTER TABLE delivery_jobs ADD COLUMN notification_id bigint UNIQUE REFERENCES notifications,
 ADD COLUMN lease_id uuid;
INSERT INTO notifications(event_id,recipient_id,category,kind,title,plan_id,created_at)
SELECT event_id,recipient_id,'checkpoints','checkpoint','Достигнута контрольная точка',plan_id,reached_at
FROM checkpoint_notices ORDER BY reached_at,checkpoint_id ON CONFLICT DO NOTHING;
GRANT SELECT,INSERT,UPDATE ON notifications,notification_settings TO notification;
