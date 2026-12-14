DROP INDEX talent_outbox_aggregate;
ALTER TABLE outbox DROP COLUMN sequence, DROP COLUMN next_attempt_at, DROP COLUMN lock_owner,
 DROP COLUMN locked_until, DROP COLUMN correlation_id;
DROP TABLE assessments,career_goals,employee_projection,department_projection,career_transitions,
 profile_requirements,position_profile_versions,position_profiles,competency_scale_levels,competencies,competency_groups;
