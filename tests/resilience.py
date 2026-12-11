"""SMTP recovery, two outbox workers and Kafka redelivery on the local test stack."""
import http.cookiejar
import json
import re
import secrets
import subprocess
import time
import urllib.request
from pathlib import Path

compose=["docker","compose","--env-file",".env.bootstrap","-f","compose.bootstrap.yml"]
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
credentials=json.loads(Path("/tmp/idp-test-credentials.json").read_text())
base="http://localhost:8081"
def post(path,body,token=None):
    headers={"Content-Type":"application/json","Origin":base}
    if token:headers["Authorization"]="Bearer "+token
    req=urllib.request.Request(base+"/api/v1"+path,data=json.dumps(body).encode(),headers=headers)
    with urllib.request.urlopen(req) as response:
        return json.load(response),response.headers
session,_=post("/auth/login",credentials)
token=session["access_token"]
run("run","--rm","-d","--no-deps","--name","idp-stage2-second-relay","employee")
try:
    run("stop","mailpit")
    try:
        _,headers=post("/employees",{"full_name":"Проверка восстановления SMTP","email":"smtp-"+secrets.token_hex(5)+"@example.test","roles":["employee"],"position":"","active":True},token)
        cid=headers["X-Request-ID"]
        wait_count("SELECT count(*) FROM delivery_jobs WHERE correlation_id=:'cid' AND error_code='SMTP_FAILURE';",cid)
    finally:
        run("start","mailpit")
    wait_count("SELECT count(*) FROM delivery_jobs WHERE correlation_id=:'cid' AND status='delivered';",cid)
    assert count("SELECT count(*) FROM delivery_jobs WHERE correlation_id=:'cid';",cid)==1
finally:
    subprocess.run(["docker","stop","idp-stage2-second-relay"],capture_output=True,check=True)
before=count("SELECT count(*) FROM delivery_jobs;","unused")
run("stop","notification")
try:
    run("exec","-T","kafka","/opt/kafka/bin/kafka-consumer-groups.sh","--bootstrap-server","kafka:9092","--group","notification-auth-mail-v1","--topic","employee.auth-mail","--reset-offsets","--to-earliest","--execute")
finally:
    run("start","notification")
for _ in range(30):
    output=run("exec","-T","kafka","/opt/kafka/bin/kafka-consumer-groups.sh","--bootstrap-server","kafka:9092","--group","notification-auth-mail-v1","--describe")
    lags=[int(parts[5]) for line in output.splitlines() if (parts:=line.split()) and parts[0]=="notification-auth-mail-v1" and len(parts)>5 and parts[5].isdigit()]
    if len(lags)==3 and sum(lags)==0:break
    time.sleep(2)
else:raise AssertionError("consumer did not catch up")
assert count("SELECT count(*) FROM delivery_jobs;","unused")==before
print("SMTP recovery, two relay workers and Kafka redelivery without duplicate jobs passed")

# Kafka accepts the allowed segment and rejects TCP from the default application segment.
run("exec","-T","kafka","bash","-ec","exec 3<>/dev/tcp/kafka/9092; exec 3>&-")
address=subprocess.run(["docker","inspect","-f","{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}","idp-bootstrap-kafka-1"],capture_output=True,check=True).stdout.decode().strip()
denied=subprocess.run(compose+["exec","-T","talent-db","nc","-z","-w","2",address,"9092"],capture_output=True)
assert denied.returncode != 0
print("Kafka private network isolation passed")
