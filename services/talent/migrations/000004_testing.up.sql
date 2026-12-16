CREATE TABLE test_templates (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 owner_id uuid NOT NULL,
 version integer NOT NULL DEFAULT 1 CHECK(version>0),
 published boolean NOT NULL DEFAULT false,
 revision bigint NOT NULL DEFAULT 1
);
CREATE TABLE test_versions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 template_id uuid NOT NULL REFERENCES test_templates,
 version integer NOT NULL,
 title text NOT NULL,
 form jsonb NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(template_id,version)
);
CREATE TABLE test_assignments (
 id uuid PRIMARY KEY,
 employee_id uuid NOT NULL,
 assigned_by uuid NOT NULL,
 test_version_id uuid NOT NULL REFERENCES test_versions,
 deadline timestamptz NOT NULL,
 duration integer NOT NULL CHECK(duration BETWEEN 1 AND 604800),
 revision bigint NOT NULL DEFAULT 1 CHECK(revision>0),
 plan_id uuid,
 task_id uuid,
 cancelled boolean NOT NULL DEFAULT false,
 CHECK ((plan_id IS NULL) = (task_id IS NULL))
);
CREATE INDEX test_assignments_employee ON test_assignments(employee_id,deadline DESC,id);
CREATE TABLE test_attempts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 assignment_id uuid NOT NULL UNIQUE REFERENCES test_assignments,
 started_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 submitted_at timestamptz,
 finalized_at timestamptz,
 score integer
);
CREATE TABLE test_answers (
 attempt_id uuid NOT NULL REFERENCES test_attempts,
 question integer NOT NULL CHECK(question>=0),
 answer jsonb NOT NULL,
 points integer CHECK(points>=0),
 PRIMARY KEY(attempt_id,question)
);
GRANT SELECT,INSERT,UPDATE ON test_templates,test_assignments,test_attempts,test_answers TO talent;
GRANT SELECT,INSERT ON test_versions TO talent;
