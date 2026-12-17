CREATE TABLE report_jobs (
 id uuid PRIMARY KEY,
 owner_id uuid NOT NULL,
 format text NOT NULL CHECK(format IN ('xlsx','pdf')),
 filters jsonb NOT NULL,
 state text NOT NULL DEFAULT 'queued' CHECK(state IN ('queued','running','succeeded','failed')),
 attempts integer NOT NULL DEFAULT 0,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 started_at timestamptz,
 finished_at timestamptz,
 expires_at timestamptz,
 available_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 lease_id uuid,
 lease_until timestamptz,
 object_key text,
 employee_ids uuid[] NOT NULL DEFAULT '{}',
 updated_at timestamptz,
 error_code text,
 CHECK((state='running')=(lease_id IS NOT NULL AND lease_until IS NOT NULL)),
 CHECK(state<>'succeeded' OR (object_key IS NOT NULL AND expires_at IS NOT NULL))
);
CREATE INDEX report_jobs_claim ON report_jobs(available_at,id) WHERE state IN ('queued','running');
CREATE INDEX report_jobs_expired ON report_jobs(expires_at) WHERE object_key IS NOT NULL;
CREATE INDEX report_jobs_owner ON report_jobs(owner_id,created_at DESC);
GRANT SELECT,INSERT,UPDATE ON report_jobs TO analytics;
