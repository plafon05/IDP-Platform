DROP TABLE program_commands,attachments,plan_comments,task_results,plan_commands,plan_revisions,plans,program_versions,programs;
ALTER TABLE outbox DROP COLUMN correlation_id,DROP COLUMN locked_until,DROP COLUMN lock_owner,DROP COLUMN next_attempt_at,DROP COLUMN sequence;
