CREATE TABLE test_version_projection (
 id uuid PRIMARY KEY, owner_id uuid NOT NULL, published boolean NOT NULL, revision bigint NOT NULL
);
CREATE TABLE plan_test_assignments (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 plan_id uuid NOT NULL REFERENCES plans,
 task_id uuid NOT NULL,
 test_version_id uuid NOT NULL,
 revision bigint NOT NULL,
 deadline timestamptz NOT NULL,
 duration integer NOT NULL,
 active boolean NOT NULL DEFAULT true,
 state text NOT NULL DEFAULT 'preparing',
 result_id uuid UNIQUE
);
CREATE UNIQUE INDEX plan_active_test ON plan_test_assignments(plan_id,task_id) WHERE active;
GRANT SELECT,INSERT,UPDATE ON test_version_projection,plan_test_assignments TO development_plan;
