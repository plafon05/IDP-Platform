CREATE TABLE plan_reminders (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 plan_id uuid NOT NULL REFERENCES plans,
 object_id uuid NOT NULL,
 object_type text NOT NULL CHECK (object_type IN ('task','stage')),
 kind text NOT NULL CHECK (kind IN ('due','overdue')),
 deadline timestamptz NOT NULL,
 fire_at timestamptz NOT NULL,
 emitted_at timestamptz,
 cancelled_at timestamptz
);
CREATE UNIQUE INDEX reminders_current ON plan_reminders(plan_id,object_id,object_type,kind,deadline,fire_at)
 WHERE cancelled_at IS NULL;
CREATE INDEX reminders_due ON plan_reminders(fire_at,plan_id) WHERE cancelled_at IS NULL AND emitted_at IS NULL;
GRANT SELECT,INSERT,UPDATE ON plan_reminders TO development_plan;
