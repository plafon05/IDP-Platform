ALTER TABLE departments ADD COLUMN revision bigint NOT NULL DEFAULT 1;
ALTER TABLE employee_history ALTER COLUMN actor_id DROP NOT NULL;
ALTER TABLE employees ADD COLUMN hris_employed boolean NOT NULL DEFAULT true,
 ADD COLUMN position_profile_id uuid;

CREATE TABLE external_identities (
 issuer text NOT NULL, subject text NOT NULL, account_id uuid NOT NULL REFERENCES accounts(id),
 PRIMARY KEY(issuer,subject), UNIQUE(issuer,account_id)
);
CREATE TABLE external_employee_mappings (
 source text NOT NULL, external_id text NOT NULL, employee_id uuid NOT NULL REFERENCES employees(id),
 last_version bigint NOT NULL DEFAULT 0, last_hire_key text,
 PRIMARY KEY(source,external_id), UNIQUE(source,employee_id)
);
CREATE TABLE external_department_mappings (
 source text NOT NULL, external_id text NOT NULL, department_id uuid NOT NULL REFERENCES departments(id),
 last_version bigint NOT NULL DEFAULT 0,
 PRIMARY KEY(source,external_id), UNIQUE(source,department_id)
);
CREATE TABLE position_profile_mappings (
 source text NOT NULL, position_code text NOT NULL, qualification_code text NOT NULL,
 profile_id uuid NOT NULL, PRIMARY KEY(source,position_code,qualification_code)
);
CREATE TABLE field_source_policies (
 source text NOT NULL, field_group text NOT NULL CHECK(field_group IN ('name','organization','position','employment')),
 owner text NOT NULL CHECK(owner IN ('LOCAL','HRIS')), PRIMARY KEY(source,field_group)
);
CREATE TABLE hris_hires (
 source text NOT NULL, external_id text NOT NULL, hire_key text NOT NULL, hire_id uuid NOT NULL,
 PRIMARY KEY(source,external_id,hire_key)
);
CREATE TABLE sync_state (
 source text PRIMARY KEY, checkpoint text NOT NULL DEFAULT '', attempted_at timestamptz,
 successful_at timestamptz, operation_id text, error_code text, running boolean NOT NULL DEFAULT false
);
CREATE TABLE hris_records (
 source text NOT NULL, record_id text NOT NULL, target text NOT NULL, external_id text NOT NULL,
 version bigint NOT NULL, payload jsonb NOT NULL, status text NOT NULL,
 detail jsonb NOT NULL DEFAULT '{}', received_at timestamptz NOT NULL DEFAULT now(),
 resolved_by uuid REFERENCES accounts(id), PRIMARY KEY(source,record_id)
);
CREATE INDEX hris_records_review ON hris_records(source,status,received_at DESC,record_id);
GRANT SELECT,INSERT,UPDATE,DELETE ON external_identities,external_employee_mappings,external_department_mappings,position_profile_mappings,field_source_policies,hris_hires,sync_state,hris_records TO employee;
CREATE INDEX hris_records_entity_version ON hris_records(source,target,external_id,version);
