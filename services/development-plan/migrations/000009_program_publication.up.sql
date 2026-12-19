ALTER TABLE programs ADD COLUMN published_version bigint;
UPDATE programs SET published_version=version WHERE published AND NOT archived;
ALTER TABLE programs
 ADD CONSTRAINT programs_published_version_fk FOREIGN KEY (id,published_version) REFERENCES program_versions(program_id,version) DEFERRABLE INITIALLY DEFERRED,
 ADD CONSTRAINT programs_publication_consistent CHECK (published=(published_version IS NOT NULL) AND NOT (archived AND published));
ALTER TABLE program_commands ADD COLUMN actor_id uuid;
GRANT UPDATE(published) ON program_versions TO development_plan;
