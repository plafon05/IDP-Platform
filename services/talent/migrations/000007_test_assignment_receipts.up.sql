CREATE TABLE test_assignment_receipts (
 id uuid PRIMARY KEY,
 plan_id uuid NOT NULL,
 task_id uuid NOT NULL,
 employee_id uuid NOT NULL,
 test_version_id uuid NOT NULL,
 revision bigint NOT NULL CHECK(revision>0),
 cancelled boolean NOT NULL
);
INSERT INTO test_assignment_receipts(id,plan_id,task_id,employee_id,test_version_id,revision,cancelled)
SELECT id,plan_id,task_id,employee_id,test_version_id,revision,cancelled FROM test_assignments WHERE plan_id IS NOT NULL;
GRANT SELECT,INSERT,UPDATE ON test_assignment_receipts TO talent;
