CREATE TABLE kafka_consumer_progress (
 consumer_group text NOT NULL,
 topic text NOT NULL,
 partition_id integer NOT NULL CHECK(partition_id>=0),
 last_offset bigint NOT NULL CHECK(last_offset>=0),
 PRIMARY KEY(consumer_group,topic,partition_id)
);
CREATE TABLE kafka_quarantine (
 id uuid PRIMARY KEY,
 consumer_group text NOT NULL,
 topic text NOT NULL,
 partition_id integer NOT NULL CHECK(partition_id>=0),
 message_offset bigint NOT NULL CHECK(message_offset>=0),
 code text NOT NULL CHECK(code IN ('invalid_message','retry_exhausted')),
 attempts integer NOT NULL CHECK(attempts>0),
 created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 purge_at timestamptz,
 original bytea,
 replacement bytea,
 request_action text NOT NULL DEFAULT '' CHECK(request_action IN ('','retry','replace','retire_expired')),
 incident text,
 generation bigint NOT NULL DEFAULT 0,
 last_replay_code text,
 resolved_at timestamptz,
 disposition text,
 UNIQUE(consumer_group,topic,partition_id,message_offset),
 CHECK ((topic='employee.auth-mail') = (purge_at IS NOT NULL))
);
CREATE UNIQUE INDEX kafka_quarantine_open_group ON kafka_quarantine(consumer_group) WHERE resolved_at IS NULL;
GRANT SELECT,INSERT,UPDATE ON kafka_consumer_progress,kafka_quarantine TO development_plan;
