CREATE FUNCTION development_task_weights_valid(content jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE STRICT
AS $$
 SELECT NOT EXISTS (
  SELECT 1
  FROM jsonb_path_query(content, '$.stages[*].tasks[*]') AS tasks(task)
  WHERE CASE
   WHEN jsonb_typeof(task->'weight') = 'number'
   THEN (task->>'weight')::numeric NOT BETWEEN 1 AND 1000000
     OR (task->>'weight')::numeric <> trunc((task->>'weight')::numeric)
   ELSE true
  END
 )
$$;

ALTER TABLE programs ADD CONSTRAINT programs_task_weights CHECK (development_task_weights_valid(content));
ALTER TABLE program_versions ADD CONSTRAINT program_versions_task_weights CHECK (development_task_weights_valid(content));
ALTER TABLE plans ADD CONSTRAINT plans_task_weights CHECK (development_task_weights_valid(content));
