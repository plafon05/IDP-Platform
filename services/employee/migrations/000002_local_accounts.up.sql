CREATE TABLE departments (id uuid PRIMARY KEY DEFAULT gen_random_uuid(), name text NOT NULL CHECK(length(name) BETWEEN 1 AND 200));
CREATE TABLE employees (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), full_name text NOT NULL CHECK(length(full_name) BETWEEN 1 AND 200),
 department_id uuid REFERENCES departments(id), manager_id uuid REFERENCES employees(id),
 position text NOT NULL DEFAULT '', active boolean NOT NULL DEFAULT true, revision bigint NOT NULL DEFAULT 1
);
CREATE TABLE accounts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), employee_id uuid NOT NULL UNIQUE REFERENCES employees(id),
 email text NOT NULL UNIQUE, password_hash text, confirmed boolean NOT NULL DEFAULT false, pending_email text
);
CREATE TABLE role_assignments (
 account_id uuid REFERENCES accounts(id), role text CHECK(role IN ('employee','manager','hr_admin')),
 department_id uuid REFERENCES departments(id), PRIMARY KEY(account_id,role)
);
CREATE TABLE sessions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), account_id uuid NOT NULL REFERENCES accounts(id),
 absolute_expires_at timestamptz NOT NULL, revoked boolean NOT NULL DEFAULT false
);
CREATE TABLE refresh_tokens (
 hash text PRIMARY KEY, session_id uuid NOT NULL REFERENCES sessions(id), used boolean NOT NULL DEFAULT false,
 expires_at timestamptz NOT NULL
);
CREATE TABLE challenges (
 hash text PRIMARY KEY, account_id uuid NOT NULL REFERENCES accounts(id), purpose text NOT NULL,
 target_email text NOT NULL, expires_at timestamptz NOT NULL, used boolean NOT NULL DEFAULT false
);
CREATE TABLE rate_limits (key text PRIMARY KEY, count integer NOT NULL, expires_at timestamptz NOT NULL);
ALTER TABLE outbox ADD COLUMN topic text NOT NULL DEFAULT 'employee.events.v1';
ALTER TABLE outbox ADD COLUMN correlation_id text NOT NULL DEFAULT '';
ALTER TABLE outbox ADD COLUMN locked_until timestamptz;
ALTER TABLE outbox ADD COLUMN lock_owner uuid;
ALTER TABLE outbox ADD COLUMN expires_at timestamptz;
GRANT SELECT,INSERT,UPDATE,DELETE ON departments,employees,accounts,role_assignments,sessions,refresh_tokens,challenges,rate_limits TO employee;
