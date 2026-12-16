CREATE TABLE lms_task_matches (
 plan_id uuid NOT NULL REFERENCES plans,
 task_id uuid NOT NULL,
 source_id text NOT NULL,
 result_id text NOT NULL,
 revision bigint NOT NULL,
 evidence_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE,
 PRIMARY KEY(plan_id,task_id,source_id,result_id,revision)
);
CREATE TABLE reached_checkpoints (
 plan_id uuid NOT NULL REFERENCES plans,
 checkpoint_id uuid NOT NULL,
 reached_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(plan_id,checkpoint_id)
);
CREATE TABLE fired_competency_rules (
 id uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
 plan_id uuid NOT NULL REFERENCES plans,
 rule_id uuid NOT NULL,
 outcome text,
 PRIMARY KEY(plan_id,rule_id)
);
GRANT SELECT,INSERT ON lms_task_matches,reached_checkpoints TO development_plan;
GRANT SELECT,INSERT,UPDATE ON fired_competency_rules TO development_plan;
