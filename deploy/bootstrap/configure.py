"""Create persistent local configuration and signing keys without replacing existing credentials."""
import os
import secrets
import subprocess
from pathlib import Path

os.umask(0o077)
config = Path(".env.bootstrap")
values = {}
if config.exists():
    for line in config.read_text().splitlines():
        if line and not line.startswith("#") and "=" in line:
            key, value = line.split("=", 1)
            values[key] = value
defaults = {
    "BOOTSTRAP_DB_PASSWORD": secrets.token_hex(24),
    "BOOTSTRAP_MINIO_USER": "idp-local",
    "BOOTSTRAP_MINIO_PASSWORD": secrets.token_hex(24),
    "KAFKA_MAIL_QUARANTINE_KEY": secrets.token_hex(32),
    "INTERNAL_SERVICE_TOKEN": secrets.token_hex(32),
    "LOCAL_UID": str(os.getuid()),
    "LOCAL_GID": str(os.getgid()),
    "PUBLIC_ORIGIN": "http://localhost:8081",
}
for service in ("EMPLOYEE","TALENT","DEVELOPMENT_PLAN","NOTIFICATION","ANALYTICS"):
    defaults[service+"_DB_PASSWORD"]=secrets.token_hex(24)
for link in ("TALENT_GATEWAY", "TALENT_EMPLOYEE", "EMPLOYEE_TALENT","DEVELOPMENT_GATEWAY","DEVELOPMENT_EMPLOYEE","DEVELOPMENT_TALENT","TALENT_DEVELOPMENT","NOTIFICATION_EMPLOYEE","NOTIFICATION_DEVELOPMENT","ANALYTICS_EMPLOYEE","ANALYTICS_TALENT","ANALYTICS_DEVELOPMENT"):
    defaults[link+"_TOKEN"] = secrets.token_hex(32)
for principal in ("ADMIN", "EMPLOYEE", "NOTIFICATION", "TALENT","DEVELOPMENT","ANALYTICS"):
    defaults["KAFKA_"+principal+"_PASSWORD"] = secrets.token_hex(24)
defaults["EMPLOYEE_MINIO_USER"]="idp-employee"
defaults["EMPLOYEE_MINIO_PASSWORD"]=secrets.token_hex(24)
defaults["REPORT_MINIO_USER"]="idp-analytics"
defaults["REPORT_MINIO_PASSWORD"]=secrets.token_hex(24)
defaults["DEVELOPMENT_MINIO_USER"]="idp-development"
defaults["DEVELOPMENT_MINIO_PASSWORD"]=secrets.token_hex(24)
for key, value in defaults.items():
    values.setdefault(key, value)
config.write_text("".join(key+"="+value+"\n" for key,value in values.items()))
config.chmod(0o600)
directory = Path(".secrets")
directory.mkdir(exist_ok=True)
directory.chmod(0o700)
for service in ("employee", "gateway"):
    private = directory / (service+".pem")
    public = directory / (service+".pub")
    if not private.exists():
        subprocess.run(["openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048", "-out", str(private)], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if not public.exists():
        subprocess.run(["openssl", "pkey", "-in", str(private), "-pubout", "-out", str(public)], check=True, stdout=subprocess.DEVNULL)
    private.chmod(0o600)
    public.chmod(0o644)
print("Local configuration and keys ready")

previous=directory / "employee-previous.pub"
if not previous.exists():
    previous.write_bytes((directory / "employee.pub").read_bytes())
previous.chmod(0o644)
