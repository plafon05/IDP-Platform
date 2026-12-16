CREATE TABLE lms_courses (
 source_id text NOT NULL,
 course_id text NOT NULL,
 title text NOT NULL,
 url text NOT NULL,
 revision bigint NOT NULL CHECK(revision>0),
 active boolean NOT NULL,
 PRIMARY KEY(source_id,course_id)
);
CREATE TABLE lms_course_competencies (
 source_id text NOT NULL,
 course_id text NOT NULL,
 competency_id uuid NOT NULL REFERENCES competencies,
 PRIMARY KEY(source_id,course_id,competency_id),
 FOREIGN KEY(source_id,course_id) REFERENCES lms_courses
);
CREATE TABLE lms_employee_mappings (
 source_id text NOT NULL,
 external_id text NOT NULL,
 employee_id uuid NOT NULL REFERENCES employee_projection,
 PRIMARY KEY(source_id,external_id),
 UNIQUE(source_id,employee_id)
);
CREATE TABLE lms_results (
 source_id text NOT NULL,
 result_id text NOT NULL,
 course_id text NOT NULL,
 external_id text NOT NULL,
 revision bigint NOT NULL,
 completed boolean NOT NULL,
 result_at timestamptz NOT NULL,
 score integer,
 assignment_id text,
 PRIMARY KEY(source_id,result_id),
 FOREIGN KEY(source_id,course_id) REFERENCES lms_courses
);
CREATE TABLE lms_result_publications (
 source_id text NOT NULL,
 result_id text NOT NULL,
 revision bigint NOT NULL,
 employee_id uuid NOT NULL,
 PRIMARY KEY(source_id,result_id,revision,employee_id),
 FOREIGN KEY(source_id,result_id) REFERENCES lms_results
);
CREATE TABLE lms_sync_state (
 source_id text NOT NULL,
 feed text NOT NULL CHECK(feed IN ('courses','results')),
 cursor text NOT NULL DEFAULT '',
 last_success timestamptz,
 last_error text,
 PRIMARY KEY(source_id,feed)
);
GRANT SELECT,INSERT,UPDATE ON lms_courses,lms_results,lms_sync_state,lms_employee_mappings,lms_course_competencies,lms_result_publications TO talent;
GRANT DELETE ON lms_course_competencies TO talent;
