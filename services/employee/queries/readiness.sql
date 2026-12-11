-- name: MigrationState :one
SELECT version, dirty FROM schema_migrations;
