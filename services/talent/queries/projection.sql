-- name: PutPersonnel :exec
INSERT INTO employee_projection(employee_id,hire_id,department_id,manager_id,position,profile_id,active,revision)
VALUES(
 sqlc.arg(employee_id)::text::uuid, sqlc.arg(hire_id)::text::uuid, sqlc.narg(department_id)::text::uuid,
 sqlc.narg(manager_id)::text::uuid, sqlc.arg(position), sqlc.narg(profile_id)::text::uuid, sqlc.arg(active), sqlc.arg(revision)
)
ON CONFLICT(employee_id) DO UPDATE SET
 hire_id=excluded.hire_id,department_id=excluded.department_id,manager_id=excluded.manager_id,position=excluded.position,
 profile_id=excluded.profile_id,active=excluded.active,revision=excluded.revision,synced_at=clock_timestamp()
WHERE employee_projection.revision<excluded.revision;

-- name: PutDepartment :exec
INSERT INTO department_projection(department_id,name,revision) VALUES(sqlc.arg(department_id)::text::uuid,sqlc.arg(name),sqlc.arg(revision))
ON CONFLICT(department_id) DO UPDATE SET name=excluded.name,revision=excluded.revision
WHERE department_projection.revision<excluded.revision;

-- name: RequirePositionProfile :one
SELECT id::text FROM position_profiles WHERE id=sqlc.arg(profile_id)::text::uuid;
