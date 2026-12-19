"""Exercise all deployed Kafka readers in a dedicated Compose project."""
import datetime as dt
import json
import os
import subprocess
import time
import urllib.error
import urllib.request
import uuid

project = os.environ.get("COMPOSE_PROJECT_NAME", "")
if not project.startswith("idp-kafka-recovery-"):
    raise RuntimeError("Use a dedicated idp-kafka-recovery-* project")
env = os.environ.get("KAFKA_RECOVERY_ENV", ".env.bootstrap")
compose = ["docker", "compose", "--env-file", env, "-p", project, "-f", "docker-compose.yml"]
if override := os.environ.get("KAFKA_RECOVERY_OVERRIDE"):
    compose += ["-f", override]


def run(*args, data=None, check=True):
    result = subprocess.run(compose + list(args), input=data, text=True, capture_output=True, timeout=45)
    if check and result.returncode:
        raise RuntimeError(f"Compose {args[0]} failed with status {result.returncode}")
    return result


def sql(service, query):
    db = service.replace("-", "_")
    return run("exec", "-T", service + "-db", "psql", "-U", "postgres", "-d", db, "-v", "ON_ERROR_STOP=1", "-Atqc", query).stdout.strip()


def until(predicate, label):
    for _ in range(120):
        value = predicate()
        if value:
            return value
        time.sleep(0.4)
    raise AssertionError(label)


def produce(topic, *messages):
    data = "".join(f"{key}|{json.dumps(event, ensure_ascii=True)}\n" for key, event in messages)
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
            --topic "$1" --sync --property parse.key=true --property 'key.separator=|'
    ''', "producer", topic, data=data)


def partition_end(topic, partition):
    output = run("run", "--rm", "-T", "--no-deps", "kafka-init", "get-offsets",
                 "--topic", topic, "--partitions", str(partition), "--time", "latest").stdout.strip()
    prefix = f"{topic}:{partition}:"
    assert output.startswith(prefix), f"Missing Kafka log end for {topic} partition {partition}: {output}"
    return int(output[len(prefix):])


def uid():
    return str(uuid.uuid4())


def event(kind, key, payload, revision=1):
    return {
        "event_id": uid(), "event_type": kind, "aggregate_id": key, "aggregate_version": revision,
        "schema_version": 1, "occurred_at": dt.datetime.now(dt.timezone.utc).isoformat(),
        "correlation_id": uid(), "causation_id": None, "payload": payload,
    }


def status(service):
    url = os.environ.get("KAFKA_RECOVERY_" + service.upper().replace("-", "_") + "_URL")
    if not url:
        raise AssertionError("Missing isolated consumer health URL")
    try:
        with urllib.request.urlopen(url + "/health/ready", timeout=4) as response:
            return response.status
    except urllib.error.HTTPError as error:
        with error:
            return error.code
    except urllib.error.URLError:
        return 0


def entries(service):
    return json.loads(run("exec", "-T", service, "/server", "kafka-quarantine", "list").stdout)


def pending(service, group):
    return next((row for row in entries(service) if row["consumer_group"] == group and not row["resolved_at"]), None)


def inspect_offset(group, entry):
    for _ in range(6):
        desc = run("run", "--rm", "-T", "--no-deps", "kafka-init", "consumer-groups",
                   "--describe", "--group", group, check=False).stdout
        for line in desc.splitlines():
            fields = line.split()
            if fields[:3] == [group, entry["topic"], str(entry["partition_id"])]:
                offset = int(fields[3])
                if offset >= entry["message_offset"] + 1:
                    assert offset == entry["message_offset"] + 1, "Dependent event committed while blocked"
                    return
        time.sleep(0.4)
    raise AssertionError("Quarantined offset was not committed")


def replace(service, row, key, corrected, before=()):
    run("exec", "-T", service, "/server", "kafka-quarantine", "replace", row["id"], "fixture-original",
        data=json.dumps({"key": key, "value": corrected, "before": [{"key": k, "value": v} for k, v in before]}))


analytics_enabled = bool(os.environ.get("KAFKA_RECOVERY_ANALYTICS_URL"))
services = ["talent", "development-plan", "notification"]
if analytics_enabled:
    services.append("analytics")
for service in services:
    until(lambda: status(service) == 200, f"{service} initial readiness")


# A data-changing successor on the same partition must stay behind the repair,
# even after a process restart with a committed quarantine offset.
department = uid()
def organization(name, revision):
    return event("employee.organization_changed.v1", department,
                 {"department_id": department, "name": name, "revision": revision, "parent_id": None}, revision)

prerequisite = organization("source snapshot", 1)
original = organization("original", 2)
bad = dict(original, payload={"department_id": department, "name": "", "revision": 2})
later = organization("successor", 3)
produce("employee.events.v1", (department, bad), (department, later))
row = until(lambda: pending("talent", "talent-v1"), "personnel quarantine")
assert row["code"] == "invalid_message" and row["attempts"] == 1
until(lambda: status("talent") == 503, "Talent readiness during personnel quarantine")
inspect_offset("talent-v1", row)
assert sql("talent", f"SELECT count(*) FROM department_projection WHERE department_id='{department}'") == "0"
run("restart", "talent")
until(lambda: status("talent") == 503, "quarantine gate after restart")
assert pending("talent", "talent-v1")["id"] == row["id"]
run("exec", "-T", "talent", "/server", "kafka-quarantine", "retry", row["id"], "fixture-invalid")
until(lambda: (p := pending("talent", "talent-v1")) and p["last_replay_code"] == "invalid_message"
      and not p["request_action"], "failed repeat must retain the gate")
replace("talent", row, department, original, before=[(department, prerequisite)])
until(lambda: sql("talent", f"SELECT name || '/' || revision FROM department_projection WHERE department_id='{department}'") == "successor/3",
      "personnel correction and ordered successor")
topic, partition = row["topic"], row["partition_id"]
# Other records in the same partition can consume offsets before the duplicates.
intervening = [organization(prerequisite["payload"]["name"], 1) for _ in range(3)]
produce(topic, *((department, item) for item in intervening))
before = partition_end(topic, partition)
assert before >= row["message_offset"] + 2 + len(intervening), "Intervening records reached the fixture partition"

produce(topic, (department, original), (department, later))
end = partition_end(topic, partition)
assert end >= before + 2, f"Expected two acknowledged duplicate records in {topic} partition {partition}"
# Kafka reports the next offset, whereas PostgreSQL stores the last persisted offset.
required_offset = end - 1
watermark = f"""SELECT last_offset FROM kafka_consumer_progress
 WHERE consumer_group='talent-v1' AND topic='{topic}' AND partition_id={partition}"""
try:
    until(lambda: int(sql("talent", watermark) or "-1") >= required_offset,
          f"Duplicate events did not reach {topic} partition {partition} offset {required_offset}")
except AssertionError as error:
    raise AssertionError(f"{error}, last_offset={sql('talent', watermark) or 'missing'}") from error
assert sql("talent", f"SELECT name || '/' || revision FROM department_projection WHERE department_id='{department}'") == "successor/3"
assert sql("talent", f"SELECT count(*) FROM processed_events WHERE event_id IN ('{prerequisite['event_id']}','{original['event_id']}','{later['event_id']}')") == "3"
print(f"Talent personnel: durable watermark {sql('talent', watermark)} covers duplicate delivery through offset {required_offset} in partition {partition}")
until(lambda: status("talent") == 200, "Talent ready after ordered replay")
print("Talent personnel: permanent error, committed quarantine, restart, rejected replay, repair and dependent order passed")

if analytics_enabled:
    group = "analytics-employee-v1"
    blocked = until(lambda: pending("analytics", group), "Analytics quarantine for the same personnel event")
    assert blocked["code"] == "invalid_message"
    until(lambda: status("analytics") == 503, "Analytics readiness reflects its own quarantine")
    inspect_offset(group, blocked)
    facts = f"FROM analytics_facts WHERE kind='department' AND object_key='{department}'"
    assert sql("analytics", "SELECT count(*) " + facts) == "0"
    replace("analytics", blocked, department, original, before=[(department, prerequisite)])
    until(lambda: sql("analytics", "SELECT count(*) " + facts) == "3", "Analytics repaired projection and consumed the stored successor")
    until(lambda: status("analytics") == 200, "Analytics ready after ordered replay")
    print("Analytics personnel: independent quarantine, ordered repair and deduplicated facts passed")


temporary_department = uid()
temporary_event = event("employee.organization_changed.v1", temporary_department,
    {"department_id": temporary_department, "name": "temporarily unavailable", "revision": 1, "parent_id": None})
# nextval persists across rollbacks and measures the actual attempts.
sql("talent", f"""
CREATE SEQUENCE kafka_fixture_attempt;
GRANT USAGE ON SEQUENCE kafka_fixture_attempt TO talent;
CREATE FUNCTION kafka_fixture_retry() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.department_id='{temporary_department}' AND nextval('kafka_fixture_attempt')<=2 THEN
  RAISE EXCEPTION 'temporary fixture failure' USING ERRCODE='40001';
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER kafka_fixture_retry BEFORE INSERT ON department_projection FOR EACH ROW EXECUTE FUNCTION kafka_fixture_retry();
""")
try:
    produce("employee.events.v1", (temporary_department, temporary_event))
    until(lambda: sql("talent", f"SELECT count(*) FROM processed_events WHERE event_id='{temporary_event['event_id']}'") == "1",
          "temporary failure recovered")
    assert sql("talent", "SELECT last_value FROM kafka_fixture_attempt") == "3"
    assert pending("talent", "talent-v1") is None

    sql("talent", f"""
CREATE OR REPLACE FUNCTION kafka_fixture_retry() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.department_id='{temporary_department}' THEN
  PERFORM nextval('kafka_fixture_attempt');
  RAISE EXCEPTION 'persistent fixture failure' USING ERRCODE='40001';
 END IF;
 RETURN NEW;
END $$;
""")
    retained = event("employee.organization_changed.v1", temporary_department,
        {"department_id": temporary_department, "name": "retained", "revision": 2, "parent_id": None}, 2)
    produce("employee.events.v1", (temporary_department, retained))
    row = until(lambda: pending("talent", "talent-v1"), "temporary retries exhausted")
    assert row["code"] == "retry_exhausted" and row["attempts"] == 3
    assert sql("talent", "SELECT last_value FROM kafka_fixture_attempt") == "6"
    inspect_offset("talent-v1", row)
finally:
    sql("talent", "DROP TRIGGER kafka_fixture_retry ON department_projection; DROP FUNCTION kafka_fixture_retry(); DROP SEQUENCE kafka_fixture_attempt;")

run("exec", "-T", "talent", "/server", "kafka-quarantine", "retry", row["id"], "fixture-database-recovered")
until(lambda: sql("talent", f"SELECT revision FROM department_projection WHERE department_id='{temporary_department}'") == "2",
      "stored original applied after infrastructure recovery")
print("Talent personnel: transient retry and exhausted retry repaired using stored original")


assignment = uid()
assignment_data = {
    "assignment_id": assignment, "employee_id": uid(), "assigned_by": uid(), "test_version_id": uid(),
    "deadline": dt.datetime.now(dt.timezone.utc).isoformat(), "duration": 600,
    "task_revision": 1, "plan_id": uid(), "task_id": uid(),
}
corrected = event("development.test_assignment_cancelled.v1", assignment, assignment_data)
bad = dict(corrected, payload=dict(assignment_data, duration=-1))
produce("development.events.v1", (assignment, bad))
row = until(lambda: pending("talent", "talent-development-v1"), "Development command quarantine in Talent")
replace("talent", row, assignment, corrected)
until(lambda: sql("talent", f"SELECT cancelled FROM test_assignment_receipts WHERE id='{assignment}'") == "t",
      "replayed Development command")
produce("development.events.v1", (assignment, corrected))
until(lambda: status("talent") == 200, "Talent command consumer ready")
print("Talent Development reader: invalid command repaired with business deduplication")


version, template, owner = uid(), uid(), uid()
payload = {"test_version_id": version, "template_id": template, "owner_id": owner, "published": True}
corrected = event("talent.test_version_available.v1", version, payload)
bad = dict(corrected, payload=dict(payload, published="wrong"))
after = event("talent.test_version_access_changed.v1", version, dict(payload, published=False), 2)
produce("talent.events.v1", (version, bad), (version, after))
row = until(lambda: pending("development-plan", "development-talent-v1"), "Talent version quarantine in Development")
until(lambda: status("development-plan") == 503, "Development consumer readiness")
assert sql("development-plan", f"SELECT count(*) FROM test_version_projection WHERE id='{version}'") == "0"
replace("development-plan", row, version, corrected)
until(lambda: sql("development-plan", f"SELECT revision || '/' || published FROM test_version_projection WHERE id='{version}'") == "2/false",
      "restored and sequenced test projection")
until(lambda: status("development-plan") == 200, "Development ready after repair")
print("Development reader: invalid test version projection repaired in order")


point, employee, manager = uid(), uid(), uid()
payload = {"plan_id": uid(), "checkpoint_id": point, "employee_id": employee, "manager_id": manager,
           "reached_at": dt.datetime.now(dt.timezone.utc).isoformat()}
corrected = event("development.checkpoint_reached.v1", point, payload)
bad = dict(corrected, payload=dict(payload, manager_id="not-an-id"))
produce("development.events.v1", (point, bad))
row = until(lambda: pending("notification", "notification-checkpoints-v1"), "checkpoint quarantine")
until(lambda: status("notification") == 503, "Notification checkpoint readiness")
replace("notification", row, point, corrected)
until(lambda: sql("notification", f"SELECT count(*) FROM checkpoint_notices WHERE checkpoint_id='{point}'") == "2",
      "checkpoint notices after replay")
produce("development.events.v1", (point, corrected))
until(lambda: status("notification") == 200, "Notification ready after checkpoint repair")


secret = "private-fixture-token-" + uid()
recipient = "quarantine-fixture@example.test"
key = uid()
mail = event("employee.auth_mail_requested.v1", key, {
    "recipient": recipient, "subject": "Quarantine fixture", "body": secret,
    "expires_at": (dt.datetime.now(dt.timezone.utc) + dt.timedelta(minutes=5)).isoformat(),
})
bad = dict(mail, schema_version=2)
produce("employee.auth-mail", (key, bad))
row = until(lambda: pending("notification", "notification-auth-mail-v1"), "closed auth-mail quarantine")
assert row["purge_at"] and row["code"] == "invalid_message"
assert not any(secret in json.dumps(record) or recipient in json.dumps(record) for record in entries("notification"))
result = sql("notification", f"""SELECT original IS NOT NULL AND
 position(convert_to('{secret}','UTF8') in original)=0 AND position(convert_to('{recipient}','UTF8') in original)=0
 FROM kafka_quarantine WHERE id='{row['id']}'""")
assert result == "t", "auth-mail quarantine must be encrypted"
run("restart", "notification")
until(lambda: status("notification") == 503, "durable auth-mail gate after restart")
replace("notification", row, key, mail)
until(lambda: sql("notification", f"SELECT count(*) FROM delivery_jobs WHERE event_id='{mail['event_id']}'") == "1", "mail delivery job after repair")
produce("employee.auth-mail", (key, mail))
until(lambda: status("notification") == 200, "mail readiness after repair")
assert sql("notification", f"SELECT original IS NULL AND replacement IS NULL FROM kafka_quarantine WHERE id='{row['id']}'") == "t"
logs = run("logs", "notification").stdout
assert secret not in logs and recipient not in logs, "auth-mail payload leaked to logs"

expired = dict(bad, event_id=uid(), payload=dict(mail["payload"], expires_at=(dt.datetime.now(dt.timezone.utc)-dt.timedelta(minutes=2)).isoformat()))
produce("employee.auth-mail", (key, expired))
row = until(lambda: pending("notification", "notification-auth-mail-v1"), "expired auth-mail quarantine")
assert sql("notification", f"SELECT original IS NULL FROM kafka_quarantine WHERE id='{row['id']}'") == "t"
run("exec", "-T", "notification", "/server", "kafka-quarantine", "retire-expired", row["id"], "fixture-expired")
until(lambda: status("notification") == 200, "expired auth-mail explicitly retired")
assert sql("notification", f"SELECT disposition FROM kafka_quarantine WHERE id='{row['id']}'") == "retire_expired"
print("Notification readers: checkpoint repair, encrypted mail recovery, restart, no plaintext exposure and expiry passed")
