CREATE TABLE programs (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), author_id uuid NOT NULL, creation_id uuid NOT NULL UNIQUE,
 version bigint NOT NULL DEFAULT 1, published boolean NOT NULL DEFAULT false,
 archived boolean NOT NULL DEFAULT false, content jsonb NOT NULL
);
CREATE TABLE program_versions (
 program_id uuid NOT NULL REFERENCES programs, version bigint NOT NULL,
 author_id uuid NOT NULL, occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 reason text NOT NULL, content jsonb NOT NULL, published boolean NOT NULL, PRIMARY KEY(program_id,version)
);
CREATE TABLE plans (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), employee_id uuid NOT NULL,
 author_id uuid NOT NULL, revision bigint NOT NULL DEFAULT 1,
 status text NOT NULL CHECK(status IN ('draft','active','completed','cancelled')),
 shared boolean NOT NULL DEFAULT false,
 source_program_id uuid, source_version bigint, basis jsonb,
 content jsonb NOT NULL,
 FOREIGN KEY(source_program_id,source_version) REFERENCES program_versions(program_id,version)
);
CREATE INDEX plans_employee ON plans(employee_id,id);
CREATE TABLE plan_revisions (
 plan_id uuid NOT NULL REFERENCES plans, revision bigint NOT NULL,
 actor_id uuid NOT NULL, occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 action text NOT NULL, reason text NOT NULL, snapshot jsonb NOT NULL,
 PRIMARY KEY(plan_id,revision)
);
CREATE TABLE plan_commands (
 plan_id uuid NOT NULL REFERENCES plans, command_id uuid NOT NULL,
 fingerprint text NOT NULL, response jsonb NOT NULL, PRIMARY KEY(plan_id,command_id)
);
CREATE TABLE task_results (
 id uuid PRIMARY KEY, plan_id uuid NOT NULL REFERENCES plans, task_id uuid NOT NULL,
 author_id uuid NOT NULL, occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 body text NOT NULL, attachments jsonb NOT NULL
);
CREATE TABLE plan_comments (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), plan_id uuid NOT NULL REFERENCES plans,
 task_id uuid, author_id uuid NOT NULL, kind text NOT NULL CHECK(kind IN ('comment','proposal','review')),
 body text NOT NULL, occurred_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE attachments (
 id uuid PRIMARY KEY, plan_id uuid REFERENCES plans, program_id uuid REFERENCES programs,
 author_id uuid NOT NULL, filename text NOT NULL, content_type text NOT NULL,
 size bigint NOT NULL, object_key text NOT NULL, CHECK ((plan_id IS NULL)<>(program_id IS NULL)), created_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE outbox ADD COLUMN correlation_id uuid, ADD COLUMN locked_until timestamptz,
 ADD COLUMN lock_owner uuid, ADD COLUMN next_attempt_at timestamptz NOT NULL DEFAULT now(),
 ADD COLUMN sequence bigint GENERATED ALWAYS AS IDENTITY;
CREATE INDEX development_outbox_order ON outbox(aggregate_id,sequence) WHERE published_at IS NULL;
GRANT SELECT,INSERT,UPDATE ON programs,plans TO development_plan;
GRANT SELECT,INSERT ON program_versions,plan_revisions,plan_commands,task_results,plan_comments,attachments TO development_plan;
CREATE TABLE program_commands (
 program_id uuid NOT NULL REFERENCES programs, command_id uuid NOT NULL,
 fingerprint text NOT NULL, response jsonb NOT NULL, PRIMARY KEY(program_id,command_id)
);
GRANT SELECT,INSERT ON program_commands TO development_plan;
