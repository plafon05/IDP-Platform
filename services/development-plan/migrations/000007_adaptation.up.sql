CREATE TABLE adaptation_templates (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 position_id uuid NOT NULL,
 department_id uuid,
 version bigint NOT NULL DEFAULT 1,
 active boolean NOT NULL,
 author_id uuid NOT NULL
);
CREATE UNIQUE INDEX adaptation_template_scope ON adaptation_templates(position_id,department_id)
 NULLS NOT DISTINCT WHERE active;
CREATE TABLE adaptation_template_versions (
 template_id uuid NOT NULL REFERENCES adaptation_templates,
 version bigint NOT NULL,
 content jsonb NOT NULL,
 author_id uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(template_id,version)
);
CREATE TABLE adaptation_hires (
 hire_id uuid PRIMARY KEY,
 employee_id uuid NOT NULL,
 position_id uuid,
 department_id uuid,
 hired_at timestamptz NOT NULL,
 state text NOT NULL CHECK (state IN ('no_template','assigned','inactive')),
 examined_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
ALTER TABLE plans ADD COLUMN hire_id uuid UNIQUE REFERENCES adaptation_hires,
 ADD COLUMN adaptation_template_id uuid, ADD COLUMN adaptation_template_version bigint,
 ADD FOREIGN KEY(adaptation_template_id,adaptation_template_version) REFERENCES adaptation_template_versions,
 ADD CHECK ((hire_id IS NULL AND adaptation_template_id IS NULL AND adaptation_template_version IS NULL)
 OR (hire_id IS NOT NULL AND adaptation_template_id IS NOT NULL AND adaptation_template_version IS NOT NULL AND source_program_id IS NULL));
GRANT SELECT, INSERT, UPDATE ON adaptation_templates,adaptation_hires TO development_plan;
GRANT SELECT, INSERT ON adaptation_template_versions TO development_plan;
