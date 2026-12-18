"""Real LOCAL auth integration. Requires private /tmp/idp-test-credentials.json."""
import concurrent.futures
import http.cookiejar
import json
import os
import re
import secrets
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

BASE = os.environ.get("EMPLOYEE_TEST_ORIGIN", "http://localhost:8081")
MAILPIT = os.environ.get("EMPLOYEE_TEST_MAILPIT", "http://localhost:8026")

class Client:
    def __init__(self):
        self.jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(self.jar))
        self.token = None

    def call(self, path, body=None, method=None, expected=200, headers=None, retries=65):
        values = {"Content-Type": "application/json", "Origin": BASE}
        if self.token:
            values["Authorization"] = "Bearer "+self.token
        values.update(headers or {})
        request = urllib.request.Request(BASE+"/api/v1"+path, data=None if body is None else json.dumps(body).encode(), headers=values, method=method)
        try:
            response = self.opener.open(request)
        except urllib.error.HTTPError as error:
            response = error
        if response.status == 429 and expected != 429 and retries:
            response.close()
            time.sleep(1)
            return self.call(path,body,method,expected,headers,retries-1)
        assert response.status == expected, (path, response.status, expected)
        raw = response.read()
        data = json.loads(raw) if raw else None
        if expected >= 400:
            assert data["correlation_id"] == response.headers["X-Request-ID"]
        return data, response.headers

    def login(self, email, password):
        data, _ = self.call("/auth/login", {"email": email, "password": password})
        self.token = data["access_token"]

def mail_token(email, purpose):
    for _ in range(60):
        with urllib.request.urlopen(MAILPIT+"/api/v1/messages") as response:
            messages = json.load(response).get("messages", [])
        for message in messages:
            if not any(target["Address"] == email for target in message.get("To", [])):
                continue
            with urllib.request.urlopen(MAILPIT+"/api/v1/message/"+message["ID"]) as response:
                body = json.load(response)["Text"]
            found = re.search("/"+purpose+r"#token=([A-Za-z0-9_-]+)", body)
            if found:
                return found.group(1)
        time.sleep(1)
    raise AssertionError("mail delivery timed out")

credentials = json.loads(Path(os.environ.get("EMPLOYEE_TEST_CREDENTIALS", "/tmp/idp-test-credentials.json")).read_text())
hr = Client()
hr.login(credentials["email"], credentials["password"])
me, headers = hr.call("/me", headers={"X-Request-ID": "client-controlled"})
assert headers["X-Request-ID"] != "client-controlled"
assert "hr_admin" in me["roles"]
suffix = secrets.token_hex(5)
department, _ = hr.call("/departments", {"name": "Тест "+suffix}, expected=201)
email = "employee-"+suffix+"@example.test"
password = secrets.token_urlsafe(24)
employee, create_headers = hr.call("/employees", {
    "full_name": "Тестовый сотрудник "+suffix, "email": email, "position": "Инженер",
    "department_id": department["id"], "manager_id": me["employee_id"],
    "roles": ["employee"], "active": True,
})
activation = mail_token(email, "activate")
anonymous = Client()
anonymous.call("/auth/activate", {"token": activation, "password": password}, expected=204)
anonymous.call("/auth/activate", {"token": activation, "password": password}, expected=400)
employee_client = Client()
employee_client.login(email, password)
profile, _ = employee_client.call("/me")
assert profile["email"] == email and profile["roles"] == ["employee"]
employee_client.call("/employees/"+me["employee_id"], expected=403, headers={"X-Actor-Assertion":"forged","X-Service-Token":"forged"})
employee_client.call("/employees", {"full_name":"Forbidden"}, expected=403)
listing, _ = employee_client.call("/employees")
assert [value["id"] for value in listing["items"]] == [employee["id"]]
# One-time challenge consumed concurrently. Exactly one transaction succeeds.
second_email="concurrent-"+suffix+"@example.test"
hr.call("/employees",{"full_name":"Конкурентный тест","email":second_email,"position":"","roles":["employee"],"active":True})
second_token=mail_token(second_email,"activate")
def consume(_):
    client=Client()
    request=urllib.request.Request(BASE+"/api/v1/auth/activate",data=json.dumps({"token":second_token,"password":secrets.token_urlsafe(24)}).encode(),headers={"Content-Type":"application/json","Origin":BASE})
    for attempt in range(2):
        try:
            with client.opener.open(request) as response:
                return response.status
        except urllib.error.HTTPError as error:
            code = error.code
            error.close()
            if code != 429 or attempt:
                return code
            time.sleep(61)
with concurrent.futures.ThreadPoolExecutor(max_workers=2) as executor:
    assert sorted(executor.map(consume,range(2))) == [204,400]

old_cookie = next(cookie.value for cookie in employee_client.jar if cookie.name == "idp_refresh")
employee_client.call("/auth/refresh", {})
replay = Client()
replay.call("/auth/refresh", {}, expected=401, headers={"Cookie": "idp_refresh="+old_cookie})
employee_client.call("/me", expected=401)
employee_client.login(email, password)
employee_client.call("/auth/logout", {}, expected=204)
employee_client.call("/me", expected=401)

# Current reporting relations determine manager access even with an unchanged JWT.
manager_email="manager-"+suffix+"@example.test"
manager_record,_=hr.call("/employees",{"full_name":"Руководитель теста","email":manager_email,"position":"","roles":["employee","manager"],"active":True})
manager_password=secrets.token_urlsafe(24)
anonymous.call("/auth/activate",{"token":mail_token(manager_email,"activate"),"password":manager_password},expected=204)
manager=Client()
manager.login(manager_email,manager_password)
record,_=hr.call("/employees/"+employee["id"])
record["profile"]["manager_id"]=manager_record["id"]
hr.call("/employees/"+employee["id"],record["profile"],method="PUT")
manager.call("/employees/"+employee["id"])
manager.call("/employees/"+me["employee_id"],expected=403)
manager.call("/employees",{"full_name":"Запрещено"},expected=403)
record,_=hr.call("/employees/"+employee["id"])
record["profile"]["manager_id"]=me["employee_id"]
hr.call("/employees/"+employee["id"],record["profile"],method="PUT")
manager.call("/employees/"+employee["id"],expected=403)
# Updating the employee revokes their own previous session.
employee_client.login(email,password)

# Confirm a new contact, preserving old login until confirmation.
employee_client.login(email,password)
new_email = "changed-"+suffix+"@example.test"
superseded_email = "superseded-"+suffix+"@example.test"
employee_client.call("/me/email", {"email":superseded_email,"password":password}, expected=202)
superseded = mail_token(superseded_email,"confirm-email")
employee_client.call("/me/email", {"email":new_email,"password":password}, expected=202)
anonymous.call("/auth/confirm-email",{"token":superseded,"password":""},expected=400)
profile, _ = employee_client.call("/me")
assert profile["email"] == email
new_client=Client()
new_client.call("/auth/login", {"email":new_email,"password":password}, expected=401)
confirmation=mail_token(new_email,"confirm-email")
anonymous.call("/auth/confirm-email",{"token":confirmation,"password":""},expected=204)
employee_client.call("/me",expected=401)
employee_client.login(new_email,password)

# Password change revokes every existing session.
other = Client()
other.login(new_email,password)
new_password=secrets.token_urlsafe(24)
employee_client.call("/me/password",{"current_password":password,"password":new_password},expected=204)
other.call("/me",expected=401)
employee_client.login(new_email,new_password)
anonymous.call("/auth/forgot-password",{"email":new_email},expected=202)
reset=mail_token(new_email,"reset")
final_password=secrets.token_urlsafe(24)
anonymous.call("/auth/reset",{"token":reset,"password":final_password},expected=204)
anonymous.call("/auth/reset",{"token":reset,"password":final_password},expected=400)
employee_client.call("/me",expected=401)
employee_client.login(new_email,final_password)

# Versioned HR changes and immediate blocking.
record,_=hr.call("/employees/"+employee["id"])
update=record["profile"]
update.update({"active":False,"roles":["employee"]})
hr.call("/employees/"+employee["id"],update,method="PUT")
hr.call("/employees/"+employee["id"],update,method="PUT",expected=409)
employee_client.call("/me",expected=401)

(Path(tempfile.gettempdir()) / "idp-last-correlation").write_text(create_headers["X-Request-ID"])
print("LOCAL auth, mail, replay, concurrency, scopes, contact confirmation, password changes and blocking passed")

# A scoped HR sees only their department and cannot grant an organisation-wide role.
scoped_email="scoped-"+suffix+"@example.test"
scoped_record,_=hr.call("/employees",{
    "full_name":"HR подразделения","email":scoped_email,"position":"",
    "department_id":department["id"],"roles":["employee","hr_admin"],
    "hr_department_id":department["id"],"active":True,
})
scoped_password=secrets.token_urlsafe(24)
anonymous.call("/auth/activate",{"token":mail_token(scoped_email,"activate"),"password":scoped_password},expected=204)
scoped=Client()
scoped.login(scoped_email,scoped_password)
scoped.call("/employees/"+me["employee_id"],expected=403)
scoped.call("/employees",{"full_name":"Недопустимая область","email":"forbidden-"+suffix+"@example.test","position":"","roles":["employee","hr_admin"],"department_id":department["id"],"active":True},expected=403)
scoped_list,_=scoped.call("/employees")
assert me["employee_id"] not in [row["id"] for row in scoped_list["items"]]
record,_=hr.call("/employees/"+scoped_record["id"])
record["profile"]["roles"]=["employee"]
record["profile"]["hr_department_id"]=None
hr.call("/employees/"+scoped_record["id"],record["profile"],method="PUT")
scoped.call("/me",expected=401)
scoped.login(scoped_email,scoped_password)
scoped.call("/departments",{"name":"Запрещено"},expected=403)

# Check expiration and propagation through Gateway -> Employee -> Kafka -> Notification.
import subprocess
compose=["docker","compose","--env-file",".env.bootstrap","-f","docker-compose.yml"]
if override := os.environ.get("EMPLOYEE_TEST_COMPOSE_OVERRIDE"):
    compose.extend(["-f",override])
def sql(service,query,variables=()):
    command=compose+["exec","-T",service+"-db","psql","-U","postgres","-d",service.replace("-","_"),"-At","-v","ON_ERROR_STOP=1"]
    for name,value in variables:
        command.extend(["-v",name+"="+value])
    return subprocess.run(command,input=query.encode(),capture_output=True,check=True).stdout.decode().strip()
expired_email="expired-"+suffix+"@example.test"
hr.call("/employees",{"full_name":"Истёкшая ссылка","email":expired_email,"position":"","roles":["employee"],"active":True})
expired_token=mail_token(expired_email,"activate")
sql("employee","UPDATE challenges SET expires_at=now()-interval '1 second' WHERE target_email=:'email';",(("email",expired_email),))
anonymous.call("/auth/activate",{"token":expired_token,"password":secrets.token_urlsafe(24)},expected=400)
correlation=create_headers["X-Request-ID"]
count=sql("notification","SELECT count(*) FROM delivery_jobs WHERE correlation_id=:'cid' AND status='delivered';",(("cid",correlation),))
assert int(count)>=1
hr.call("/me",expected=200)
print("Department scope, role removal, challenge expiry and end-to-end correlation passed")
