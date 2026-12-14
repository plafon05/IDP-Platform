CREATE TABLE positions (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 name text NOT NULL CHECK(length(btrim(name)) BETWEEN 1 AND 200),
 qualification text CHECK(length(btrim(qualification)) BETWEEN 1 AND 255),
 revision bigint NOT NULL DEFAULT 1
);
CREATE UNIQUE INDEX positions_name_qualification ON positions(name, COALESCE(qualification,''));
ALTER TABLE employees ADD COLUMN position_id uuid REFERENCES positions(id);
INSERT INTO positions(name)
SELECT DISTINCT position FROM employees WHERE btrim(position)<>'';
UPDATE employees e SET position_id=p.id FROM positions p
WHERE p.name=e.position AND p.qualification IS NULL;
CREATE INDEX employees_position_id ON employees(position_id);

ALTER TABLE position_profile_mappings ADD COLUMN position_id uuid REFERENCES positions(id);
INSERT INTO positions(name,qualification)
SELECT DISTINCT position_code,NULLIF(btrim(qualification_code),'') FROM position_profile_mappings
ON CONFLICT DO NOTHING;
UPDATE position_profile_mappings m SET position_id=p.id FROM positions p
WHERE p.name=m.position_code AND p.qualification IS NOT DISTINCT FROM NULLIF(btrim(m.qualification_code),'');
ALTER TABLE position_profile_mappings ALTER COLUMN position_id SET NOT NULL;

ALTER TABLE departments ADD COLUMN parent_id uuid REFERENCES departments(id),
 ADD CONSTRAINT department_not_own_parent CHECK(parent_id IS DISTINCT FROM id);
CREATE INDEX departments_parent_id ON departments(parent_id);
GRANT SELECT,INSERT,UPDATE,DELETE ON positions TO employee;
