DELETE FROM employee_history WHERE actor_id IS NULL;
ALTER TABLE employee_history ALTER COLUMN actor_id SET NOT NULL;
DROP TABLE hris_records,sync_state,hris_hires,field_source_policies,position_profile_mappings,external_department_mappings,external_employee_mappings,external_identities;
ALTER TABLE employees DROP COLUMN hris_employed, DROP COLUMN position_profile_id;
ALTER TABLE departments DROP COLUMN revision;
