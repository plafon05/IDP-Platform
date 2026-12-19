GRANT UPDATE(name) ON competency_scale_levels TO talent;
CREATE FUNCTION keep_scale_name() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF OLD.name IS NOT NULL AND OLD.name IS DISTINCT FROM NEW.name THEN
  RAISE EXCEPTION 'existing scale name is immutable' USING ERRCODE='23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE TRIGGER keep_scale_name BEFORE UPDATE OF name ON competency_scale_levels
 FOR EACH ROW EXECUTE FUNCTION keep_scale_name();
