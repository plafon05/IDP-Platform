CREATE TABLE competency_groups (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 name text NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 200)
);
CREATE TABLE competencies (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 group_id uuid NOT NULL REFERENCES competency_groups,
 name text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
 description text NOT NULL,
 revision bigint NOT NULL DEFAULT 1,
 UNIQUE(group_id, name)
);
CREATE TABLE competency_scale_levels (
 competency_id uuid NOT NULL REFERENCES competencies,
 level integer NOT NULL CHECK (level BETWEEN 1 AND 20),
 description text NOT NULL CHECK (length(description) BETWEEN 1 AND 1000),
 PRIMARY KEY(competency_id, level)
);
CREATE TABLE position_profiles (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 name text NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 200),
 version integer NOT NULL DEFAULT 1
);
CREATE TABLE position_profile_versions (
 profile_id uuid NOT NULL REFERENCES position_profiles,
 version integer NOT NULL,
 created_by uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(profile_id, version)
);
CREATE TABLE profile_requirements (
 profile_id uuid NOT NULL,
 version integer NOT NULL,
 competency_id uuid NOT NULL,
 level integer NOT NULL,
 PRIMARY KEY(profile_id, version, competency_id),
 FOREIGN KEY(profile_id, version) REFERENCES position_profile_versions,
 FOREIGN KEY(competency_id, level) REFERENCES competency_scale_levels
);
CREATE TABLE career_transitions (
 from_profile_id uuid NOT NULL REFERENCES position_profiles,
 to_profile_id uuid NOT NULL REFERENCES position_profiles,
 description text NOT NULL,
 CHECK (from_profile_id <> to_profile_id),
 PRIMARY KEY(from_profile_id,to_profile_id)
);
CREATE TABLE employee_projection (
 employee_id uuid PRIMARY KEY,
 hire_id uuid NOT NULL,
 department_id uuid,
 manager_id uuid,
 position text NOT NULL,
 profile_id uuid,
 active boolean NOT NULL,
 revision bigint NOT NULL CHECK (revision > 0),
 synced_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TABLE department_projection (
 department_id uuid PRIMARY KEY,
 name text NOT NULL,
 revision bigint NOT NULL CHECK (revision > 0)
);
CREATE TABLE career_goals (
 employee_id uuid PRIMARY KEY REFERENCES employee_projection,
 id uuid NOT NULL UNIQUE DEFAULT gen_random_uuid(),
 profile_id uuid NOT NULL,
 version integer NOT NULL,
 revision bigint NOT NULL DEFAULT 1,
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 FOREIGN KEY(profile_id, version) REFERENCES position_profile_versions
);
CREATE TABLE assessments (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 request_id uuid NOT NULL UNIQUE,
 employee_id uuid NOT NULL REFERENCES employee_projection,
 competency_id uuid NOT NULL,
 level integer NOT NULL,
 mode text NOT NULL CHECK (mode IN ('self','pending','final','rejected')),
 author_id uuid NOT NULL,
 basis text NOT NULL CHECK (mode = 'self' OR length(basis) > 0),
 profile_id uuid NOT NULL,
 profile_version integer NOT NULL,
 resolves_id bigint UNIQUE REFERENCES assessments,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 CHECK (resolves_id IS NULL OR mode IN ('final','rejected')),
 CHECK (mode <> 'rejected' OR resolves_id IS NOT NULL),
 FOREIGN KEY(profile_id, profile_version, competency_id) REFERENCES profile_requirements,
 FOREIGN KEY(competency_id, level) REFERENCES competency_scale_levels
);
CREATE INDEX assessments_current ON assessments(employee_id, competency_id, mode, id DESC);
CREATE INDEX assessments_history ON assessments(employee_id, id DESC);
ALTER TABLE outbox ADD COLUMN correlation_id uuid, ADD COLUMN locked_until timestamptz,
 ADD COLUMN lock_owner uuid, ADD COLUMN next_attempt_at timestamptz NOT NULL DEFAULT now(),
 ADD COLUMN sequence bigint GENERATED ALWAYS AS IDENTITY;
CREATE INDEX talent_outbox_aggregate ON outbox(aggregate_id, sequence) WHERE published_at IS NULL;
GRANT SELECT, INSERT, UPDATE ON competency_groups,competencies,position_profiles,career_goals,employee_projection,department_projection TO talent;
GRANT SELECT, INSERT ON competency_scale_levels,position_profile_versions,profile_requirements,assessments TO talent;
GRANT SELECT, INSERT, UPDATE, DELETE ON career_transitions TO talent;
