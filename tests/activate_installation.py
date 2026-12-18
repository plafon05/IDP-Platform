import json,re,time,secrets,os
import urllib.request
import urllib.error
from pathlib import Path
os.umask(0o077)
base=os.environ.get("EMPLOYEE_TEST_ORIGIN","http://localhost:8081")
mailpit=os.environ.get("EMPLOYEE_TEST_MAILPIT","http://localhost:8026")
for _ in range(60):
 try:
  with urllib.request.urlopen(mailpit+"/api/v1/messages") as r:data=json.load(r)
  found=[m for m in data.get("messages",[]) if any(t.get("Address")=="hr@example.test" for t in m.get("To",[]))]
  if found:break
 except Exception:pass
 time.sleep(1)
else:raise SystemExit("Activation mail not delivered")
with urllib.request.urlopen(mailpit+"/api/v1/message/"+found[0]["ID"]) as r:mail=json.load(r)
token=re.search(r"token=([A-Za-z0-9_-]+)",mail["Text"]).group(1)
password=secrets.token_urlsafe(24)
body=json.dumps({"token":token,"password":password}).encode()
req=urllib.request.Request(base+"/api/v1/auth/activate",data=body,headers={"Content-Type":"application/json","Origin":base})
for attempt in range(2):
 try:
  with urllib.request.urlopen(req) as r:assert r.status==204
  break
 except urllib.error.HTTPError as error:
  if error.code != 429 or attempt:raise
  error.close()
  time.sleep(61)
p=Path(os.environ.get("EMPLOYEE_TEST_CREDENTIALS","/tmp/idp-test-credentials.json"));p.write_text(json.dumps({"email":"hr@example.test","password":password}));p.chmod(0o600)
print("HR activation through delivered mail passed; credentials saved privately")
