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
GRANT SELECT,INSERT,UPDATE ON kafka_consumer_progress,kafka_quarantine TO analytics;

CREATE TABLE analytics_facts (
 kind text NOT NULL,
 object_key text NOT NULL,
 revision bigint NOT NULL CHECK(revision>0),
 employee_id uuid,
 occurred_at timestamptz NOT NULL,
 payload jsonb NOT NULL,
 PRIMARY KEY(kind,object_key,revision)
);
CREATE INDEX analytics_facts_by_employee ON analytics_facts(kind,employee_id,occurred_at DESC);
CREATE INDEX analytics_facts_by_time ON analytics_facts(kind,occurred_at DESC);
CREATE TABLE analytics_sources (
 source text PRIMARY KEY CHECK(source IN ('employee','talent','development')),
 seeded_at timestamptz,
 observed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
GRANT SELECT,INSERT ON analytics_facts TO analytics;
GRANT SELECT,INSERT,UPDATE ON analytics_sources TO analytics;
