CREATE TABLE reserve_criteria (
 profile_id uuid NOT NULL,
 profile_version integer NOT NULL,
 revision bigint NOT NULL CHECK(revision > 0),
 max_gap integer NOT NULL CHECK(max_gap >= 0),
 min_results integer NOT NULL CHECK(min_results >= 0),
 active boolean NOT NULL,
 author_id uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(profile_id,revision),
 FOREIGN KEY(profile_id,profile_version) REFERENCES position_profile_versions
);

CREATE TABLE reserve_recommendations (
 command_id uuid PRIMARY KEY,
 employee_id uuid NOT NULL,
 profile_id uuid NOT NULL,
 profile_version integer NOT NULL,
 author_id uuid NOT NULL,
 reason text NOT NULL CHECK(length(reason) BETWEEN 1 AND 2000),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 FOREIGN KEY(profile_id,profile_version) REFERENCES position_profile_versions
);
CREATE INDEX reserve_recommendations_target ON reserve_recommendations(profile_id,employee_id,created_at DESC);

CREATE TABLE reserve_decisions (
 command_id uuid PRIMARY KEY,
 employee_id uuid NOT NULL,
 profile_id uuid NOT NULL,
 profile_version integer NOT NULL,
 revision bigint NOT NULL CHECK(revision > 0),
 included boolean NOT NULL,
 author_id uuid NOT NULL,
 reason text NOT NULL CHECK(length(reason) BETWEEN 1 AND 2000),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 UNIQUE(profile_id,employee_id,revision),
 FOREIGN KEY(profile_id,profile_version) REFERENCES position_profile_versions
);

CREATE TABLE development_projection (
 plan_id uuid PRIMARY KEY,
 employee_id uuid NOT NULL,
 revision bigint NOT NULL CHECK(revision > 0),
 adaptation boolean NOT NULL,
 status text NOT NULL CHECK(status IN ('draft','active','completed','cancelled')),
 progress numeric CHECK(progress BETWEEN 0 AND 100),
 occurred_at timestamptz NOT NULL,
 synced_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX development_projection_employee ON development_projection(employee_id);
GRANT SELECT,INSERT ON reserve_criteria,reserve_recommendations,reserve_decisions TO talent;
GRANT SELECT,INSERT,UPDATE ON development_projection TO talent;
