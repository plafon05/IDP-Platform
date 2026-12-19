REVOKE UPDATE(published) ON program_versions FROM development_plan;
ALTER TABLE program_commands DROP COLUMN actor_id;
ALTER TABLE programs DROP CONSTRAINT programs_publication_consistent,
 DROP CONSTRAINT programs_published_version_fk;
UPDATE programs p SET published=false
WHERE p.published AND NOT EXISTS (
 SELECT 1 FROM program_versions v WHERE v.program_id=p.id AND v.version=p.version AND v.published AND v.content=p.content
);
ALTER TABLE programs DROP COLUMN published_version;
