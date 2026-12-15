ALTER TABLE plans DROP CONSTRAINT plans_task_weights;
ALTER TABLE program_versions DROP CONSTRAINT program_versions_task_weights;
ALTER TABLE programs DROP CONSTRAINT programs_task_weights;
DROP FUNCTION development_task_weights_valid(jsonb);
