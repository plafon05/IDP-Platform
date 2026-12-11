ALTER TABLE outbox DROP COLUMN topic, DROP COLUMN correlation_id, DROP COLUMN locked_until, DROP COLUMN lock_owner, DROP COLUMN expires_at;
DROP TABLE rate_limits,challenges,refresh_tokens,sessions,role_assignments,accounts,employees,departments;
