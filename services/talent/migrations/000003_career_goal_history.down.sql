ALTER TABLE employee_projection DROP COLUMN position_id;
ALTER TABLE department_projection DROP COLUMN parent_id;
DELETE FROM career_goals WHERE ended_at IS NOT NULL;
DROP INDEX career_goals_one_current;
ALTER TABLE career_goals DROP CONSTRAINT career_goals_pkey,
 DROP CONSTRAINT career_goal_period,
 DROP CONSTRAINT career_goals_employee_id_revision_key,
 DROP COLUMN ended_at,
 ADD PRIMARY KEY(employee_id),
 ADD UNIQUE(id);
ALTER TABLE career_goals RENAME COLUMN started_at TO updated_at;
