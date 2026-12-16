CREATE TABLE competency_rule_executions (
 id uuid PRIMARY KEY,
 plan_id uuid NOT NULL,
 rule_id uuid NOT NULL,
 rule_revision bigint NOT NULL,
 employee_id uuid NOT NULL,
 occurred_at timestamptz NOT NULL,
 evidence jsonb NOT NULL,
 outcome text NOT NULL,
 assessment_id bigint REFERENCES assessments,
 UNIQUE(plan_id,rule_id,rule_revision)
);
GRANT SELECT,INSERT,UPDATE ON competency_rule_executions TO talent;
