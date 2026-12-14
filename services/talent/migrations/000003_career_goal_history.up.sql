ALTER TABLE career_goals DROP CONSTRAINT career_goals_pkey,
 ADD PRIMARY KEY(id),
 ADD COLUMN ended_at timestamptz,
 ADD CONSTRAINT career_goal_period CHECK(ended_at IS NULL OR ended_at > updated_at),
 ADD UNIQUE(employee_id,revision);
ALTER TABLE career_goals DROP CONSTRAINT career_goals_id_key;
ALTER TABLE career_goals RENAME COLUMN updated_at TO started_at;
CREATE UNIQUE INDEX career_goals_one_current ON career_goals(employee_id) WHERE ended_at IS NULL;

ALTER TABLE employee_projection ADD COLUMN position_id uuid;
ALTER TABLE department_projection ADD COLUMN parent_id uuid;
