ALTER TABLE departments DROP COLUMN parent_id;
ALTER TABLE position_profile_mappings DROP COLUMN position_id;
ALTER TABLE employees DROP COLUMN position_id;
DROP TABLE positions;
