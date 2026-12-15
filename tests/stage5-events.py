"""Check ACLs, replay and outbox on the isolated stage 5 Compose project."""
import datetime
import json
import os
from pathlib import Path
import subprocess
import time
import uuid

env_file = os.environ.get("BOOTSTRAP_ENV_FILE", ".env.bootstrap")
compose = ["docker", "compose", "--env-file", env_file, "-f", "docker-compose.yml"]
if override := os.environ.get("STAGE5_COMPOSE_OVERRIDE"):
    compose += ["-f", override]
if project := os.environ.get("COMPOSE_PROJECT_NAME"):
    compose += ["-p", project]

if project != "idp-stage5-verify":
    raise RuntimeError("Synthetic replay fixtures are allowed only in idp-stage5-verify")

def run(*args, input_=None, check=True, env=None):
    result = subprocess.run(compose + list(args), input=input_, text=True, capture_output=True, env=env)
    if check and result.returncode:
        raise RuntimeError(f"Compose command {args[:3]} returned {result.returncode}\n{result.stderr}")
    return result

def sql(query):
    return run("exec", "-T", "talent-db", "psql", "-U", "postgres", "-d", "talent", "-Atqc", query).stdout.strip()

settings = dict(line.split("=", 1) for line in Path(env_file).read_text().splitlines()
                if line and not line.startswith("#") and "=" in line)
probe_env = dict(os.environ, KAFKA_PROBE_PASSWORD=settings["KAFKA_TALENT_PASSWORD"])
probe = run("run", "--rm", "-T", "--no-deps", "--entrypoint", "/bin/bash", "-e", "KAFKA_PROBE_PASSWORD", "kafka-init", "-ec", '''
    umask 077
    config=$(mktemp)
    trap 'rm -f "$config"' EXIT
    cat >"$config" <<PROPERTIES
security.protocol=SASL_PLAINTEXT
sasl.mechanism=PLAIN
sasl.jaas.config=org.apache.kafka.common.security.plain.PlainLoginModule required username="talent" password="$KAFKA_PROBE_PASSWORD";
PROPERTIES
    /opt/kafka/bin/kafka-topics.sh --bootstrap-server kafka:9092 --command-config "$config" --list
    /opt/kafka/bin/kafka-console-consumer.sh --bootstrap-server kafka:9092 --consumer.config "$config" \
        --topic employee.auth-mail --group talent-v1 --max-messages 1 --timeout-ms 5000
''', check=False, env=probe_env)
assert "employee.events.v1" in probe.stdout.splitlines(), probe.stderr
assert "TOPIC_AUTHORIZATION_FAILED" in probe.stderr or "TopicAuthorizationException" in probe.stderr, "Talent could request auth-mail"

employee, hire = str(uuid.uuid4()), str(uuid.uuid4())
def personnel(revision, active):
    return {
        "event_id": str(uuid.uuid4()),
        "event_type": "employee.updated.v1" if active else "employee.deactivated.v1",
        "aggregate_id": employee,
        "aggregate_version": revision,
        "schema_version": 1,
        "occurred_at": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "correlation_id": str(uuid.uuid4()),
        "causation_id": None,
        "payload": {"employee_id": employee, "hire_id": hire, "department_id": None, "manager_id": None,
                    "position": "Kafka replay fixture", "position_profile_id": None, "active": active,
                    "auth_revision": revision},
    }

new, old = personnel(2, False), personnel(1, True)
messages = "".join(employee + "|" + json.dumps(event) + "\n" for event in [new, new, old])
run("run", "--rm", "-T", "--no-deps", "--entrypoint", "/bin/bash", "kafka-init", "-ec", '''
    umask 077
    config=$(mktemp)
    trap 'rm -f "$config"' EXIT
    cat >"$config" <<PROPERTIES
security.protocol=SASL_PLAINTEXT
sasl.mechanism=PLAIN
sasl.jaas.config=org.apache.kafka.common.security.plain.PlainLoginModule required username="admin" password="$KAFKA_ADMIN_PASSWORD";
PROPERTIES
    /opt/kafka/bin/kafka-console-producer.sh --bootstrap-server kafka:9092 --producer.config "$config" \
        --topic employee.events.v1 --property parse.key=true --property 'key.separator=|'
''', input_=messages)
for _ in range(30):
    processed = sql(f"SELECT count(*) FROM processed_events WHERE event_id IN ('{new['event_id']}','{old['event_id']}')")
    if processed == "2":
        break
    time.sleep(1)
else:
    raise AssertionError("Replay fixture was not consumed")
assert sql(f"SELECT revision || '/' || active FROM employee_projection WHERE employee_id='{employee}'") == "2/false"

# Real Employee operations from the API/browser scenario must have reached Talent.
source = json.loads(run("exec", "-T", "employee-db", "psql", "-U", "postgres", "-d", "employee", "-Atqc",
    "SELECT COALESCE(jsonb_agg(event_id),'[]') FROM outbox WHERE topic='employee.events.v1' AND published_at IS NOT NULL").stdout)
assert source, "Run stage5.cjs first"
ids = ",".join("'" + str(uuid.UUID(value)) + "'" for value in source)
for _ in range(30):
    if sql(f"SELECT count(*) FROM processed_events WHERE event_id IN ({ids})") == str(len(source)):
        break
    time.sleep(1)
else:
    raise AssertionError("Current real Employee events were not all committed in Talent")
for _ in range(30):
    outstanding = run("exec", "-T", "development-plan-db", "psql", "-U", "postgres", "-d", "development_plan", "-Atqc",
        "SELECT count(*) FROM outbox WHERE published_at IS NULL").stdout.strip()
    if outstanding == "0": break
    time.sleep(1)
else: raise AssertionError("Development outbox is not drained")
print("Stage 5 Kafka: all real Employee events committed; duplicate/late events safe; auth-mail denied; Development outbox drained")
