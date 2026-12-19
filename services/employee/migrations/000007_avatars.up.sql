CREATE TABLE employee_avatars (
 object_key text PRIMARY KEY DEFAULT ('employees/' || gen_random_uuid()::text),
 employee_id uuid NOT NULL REFERENCES employees,
 content_type text NOT NULL CHECK (content_type IN ('image/png','image/jpeg')),
 size integer NOT NULL CHECK (size BETWEEN 1 AND 5242880),
 status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','ready','retired')),
 updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE UNIQUE INDEX employee_avatar_ready ON employee_avatars(employee_id) WHERE status='ready';
CREATE INDEX employee_avatar_cleanup ON employee_avatars(updated_at) WHERE status<>'ready';
GRANT SELECT, INSERT, UPDATE, DELETE ON employee_avatars TO employee;
