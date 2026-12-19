ALTER TABLE test_versions ADD COLUMN instructions text NOT NULL DEFAULT '',
 ADD COLUMN topics text[] NOT NULL DEFAULT '{}',
 ADD COLUMN competency_ids uuid[] NOT NULL DEFAULT '{}',
 ADD COLUMN profile_ids uuid[] NOT NULL DEFAULT '{}',
 ADD COLUMN difficulty text NOT NULL DEFAULT '' CHECK (difficulty IN ('','easy','medium','hard')),
 ADD COLUMN author_name text;
