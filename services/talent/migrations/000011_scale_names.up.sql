ALTER TABLE competency_scale_levels ADD COLUMN name text CHECK (length(btrim(name)) BETWEEN 1 AND 200);
