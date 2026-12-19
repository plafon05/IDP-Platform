DROP TRIGGER keep_scale_name ON competency_scale_levels;
DROP FUNCTION keep_scale_name();
REVOKE UPDATE(name) ON competency_scale_levels FROM talent;
