ALTER TABLE employees ADD COLUMN hire_id uuid NOT NULL DEFAULT gen_random_uuid() UNIQUE;
CREATE TABLE employee_history (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 employee_id uuid NOT NULL REFERENCES employees(id),
 actor_id uuid NOT NULL REFERENCES accounts(id),
 revision bigint NOT NULL,
 occurred_at timestamptz NOT NULL DEFAULT now(),
 change jsonb NOT NULL,
 UNIQUE(employee_id,revision)
);
GRANT SELECT,INSERT ON employee_history TO employee;
