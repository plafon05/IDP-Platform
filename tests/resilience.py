"""SMTP recovery, two outbox workers and Kafka redelivery on the local test stack."""
import json
import os
import secrets
import signal
import subprocess
import sys
import time
import urllib.request
from urllib.parse import urlsplit
from pathlib import Path

project = os.environ.get("COMPOSE_PROJECT_NAME", "")
if not project.startswith(("idp-stage", "idp-kafka-recovery")):
    raise SystemExit("Set COMPOSE_PROJECT_NAME to the disposable IDP test project")
compose = ["docker", "compose", "-p", project, "--env-file",
           os.environ.get("BOOTSTRAP_ENV_FILE", ".env.bootstrap"), "-f", "docker-compose.yml"]
if override := os.environ.get("EMPLOYEE_TEST_COMPOSE_OVERRIDE"):
    compose.extend(["-f", override])
def run(*args):
    return subprocess.run(compose+list(args),capture_output=True,check=True).stdout.decode()
def count(query,cid):
    result=subprocess.run(compose+["exec","-T","notification-db","psql","-U","postgres","-d","notification","-At","-v","ON_ERROR_STOP=1","-v","cid="+cid],input=query.encode(),capture_output=True,check=True)
    return int(result.stdout)
def wait_count(query,cid):
    for _ in range(60):
        if count(query,cid)>0:return
        time.sleep(1)
    raise AssertionError("delivery state not reached")
credentials=json.loads(Path(os.environ.get("EMPLOYEE_TEST_CREDENTIALS", "/tmp/idp-test-credentials.json")).read_text())
base=os.environ.get("EMPLOYEE_TEST_ORIGIN", "http://localhost:8081")
origin = urlsplit(base)
published = run("port", "api-gateway", "8080").splitlines()
if (origin.scheme != "http" or origin.hostname not in {"localhost", "127.0.0.1"}
        or origin.port is None or f"127.0.0.1:{origin.port}" not in published):
    raise SystemExit("EMPLOYEE_TEST_ORIGIN must match the test project's loopback gateway port")
signal.signal(signal.SIGTERM, lambda signum, _: sys.exit(128 + signum))
def post(path,body,token=None):
    headers={"Content-Type":"application/json","Origin":base}
    if token:headers["Authorization"]="Bearer "+token
    req=urllib.request.Request(base+"/api/v1"+path,data=json.dumps(body).encode(),headers=headers)
    with urllib.request.urlopen(req) as response:
        return json.load(response),response.headers
session,_=post("/auth/login",credentials)
token=session["access_token"]
relay = f"{project}-second-relay-{secrets.token_hex(6)}"
try:
    run("run", "--rm", "-d", "--no-deps", "--name", relay, "employee")
    try:
        run("stop","mailpit")
        _,headers=post("/employees",{"full_name":"Проверка восстановления SMTP","email":"smtp-"+secrets.token_hex(5)+"@example.test","roles":["employee"],"position":"","active":True},token)
        cid=headers["X-Request-ID"]
        wait_count("SELECT count(*) FROM delivery_jobs WHERE correlation_id=:'cid' AND error_code='SMTP_FAILURE';",cid)
    finally:
        run("start","mailpit")
    wait_count("SELECT count(*) FROM delivery_jobs WHERE correlation_id=:'cid' AND status='delivered';",cid)
    assert count("SELECT count(*) FROM delivery_jobs WHERE correlation_id=:'cid';",cid)==1
finally:
    removed = subprocess.run(["docker", "rm", "-f", relay], capture_output=True, text=True)
    if removed.returncode != 0 and "No such container" not in removed.stderr:
        print(removed.stderr.strip(), file=sys.stderr)
        if sys.exc_info()[0] is None:
            removed.check_returncode()
before=count("SELECT count(*) FROM delivery_jobs;","unused")
try:
    run("stop","notification")
    run("run","--rm","-T","--no-deps","kafka-init","consumer-groups","--group","notification-auth-mail-v1","--topic","employee.auth-mail","--reset-offsets","--to-earliest","--execute")
finally:
    run("start","notification")
for _ in range(30):
    output=run("run","--rm","-T","--no-deps","kafka-init","consumer-groups","--group","notification-auth-mail-v1","--describe")
    lags=[int(parts[5]) for line in output.splitlines() if (parts:=line.split()) and parts[0]=="notification-auth-mail-v1" and len(parts)>5 and parts[5].isdigit()]
    if len(lags)==3 and sum(lags)==0:break
    time.sleep(2)
else:raise AssertionError("consumer did not catch up")
assert count("SELECT count(*) FROM delivery_jobs;","unused")==before
print("SMTP recovery, two relay workers and Kafka redelivery without duplicate jobs passed")

# Kafka accepts the allowed segment and rejects TCP from the default application segment.
run("exec","-T","kafka","bash","-ec","exec 3<>/dev/tcp/kafka/9092; exec 3>&-")
kafka_id = run("ps", "-q", "kafka").strip()
address=subprocess.run(["docker","inspect","-f","{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}",kafka_id],capture_output=True,check=True).stdout.decode().strip()
denied=subprocess.run(compose+["exec","-T","talent-db","nc","-z","-w","2",address,"9092"],capture_output=True)
assert denied.returncode != 0
print("Kafka private network isolation passed")
