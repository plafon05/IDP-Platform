"""Exercise foundation containers. Run after Compose startup."""
import json
import subprocess
import os
import urllib.request
import urllib.error

compose = ["docker", "compose", "--env-file", os.environ.get("BOOTSTRAP_ENV_FILE", ".env.bootstrap"), "-f", "docker-compose.yml"]
if override := os.environ.get("BOOTSTRAP_COMPOSE_OVERRIDE"):
    compose += ["-f", override]
origin = os.environ.get("EMPLOYEE_TEST_ORIGIN", "http://localhost:8081")
versions = {"employee": 7, "talent": 12, "development-plan": 10, "notification": 5, "analytics": 3}

def run(*args, input=None, check=True):
    return subprocess.run(compose + list(args), input=input, capture_output=True, check=check)

for service, version in versions.items():
    role = service.replace("-", "_")
    # An authenticated SQL query verifies the app role, migration and both tables.
    result = run("exec", "-T", service+"-db", "sh", "-ec",
                 'PGPASSWORD="$APP_PASSWORD" psql -h "$HOSTNAME" -U '+role+' -d '+role+' -Atc "SELECT version,dirty FROM schema_migrations; SELECT count(*) FROM outbox; SELECT count(*) FROM processed_events;"')
    expected_version = f"{version}|f"
    assert result.stdout.decode().splitlines()[0] == expected_version
    denied = run("exec", "-T", service+"-db", "sh", "-ec",
                 'PGPASSWORD="$APP_PASSWORD" psql -h "$HOSTNAME" -U '+role+' -d '+role+' -c "CREATE ROLE forbidden;"', check=False)
    assert denied.returncode != 0
    other = "talent" if service != "talent" else "employee"
    denied = run("exec", "-T", other+"-db", "sh", "-ec",
                 'PGPASSWORD="$APP_PASSWORD" psql -h "$HOSTNAME" -U '+role+' -d '+other+' -c "SELECT 1;"', check=False)
    assert denied.returncode != 0
    denied = run("exec", "-T", service+"-db", "sh", "-ec",
                 'PGPASSWORD="$APP_PASSWORD" psql -h "$HOSTNAME" -U '+role+' -d '+role+' -c "UPDATE schema_migrations SET dirty=true;"', check=False)
    assert denied.returncode != 0
    denied = run("exec", "-T", service+"-db", "sh", "-ec",
                 'PGPASSWORD="$APP_PASSWORD" psql -h "$HOSTNAME" -U postgres -d '+role+' -c "SELECT 1;"', check=False)
    assert denied.returncode != 0
    # Round-trip dump into a separate temporary database, without replacing source.
    dump = run("exec", "-T", service+"-db", "pg_dump", "-U", "postgres", "-d", role, "-Fc").stdout
    run("exec", "-T", service+"-db", "createdb", "-U", "postgres", "restore_check")
    try:
        run("exec", "-T", service+"-db", "pg_restore", "-U", "postgres", "-d", "restore_check", "--exit-on-error", input=dump)
        restored = run("exec", "-T", service+"-db", "psql", "-U", "postgres", "-d", "restore_check", "-Atc", "SELECT version,dirty FROM schema_migrations")
        assert restored.stdout.decode().strip() == expected_version
    finally:
        run("exec", "-T", service+"-db", "dropdb", "-U", "postgres", "restore_check")
    run("run", "--rm", service+"-migrate")
    print(service, "SQL, isolation, restore and repeated migration passed")
with urllib.request.urlopen(origin+"/health/live") as response:
    assert json.load(response)["service"] == "api-gateway"
print("Gateway liveness passed")

with urllib.request.urlopen(origin+"/health/ready") as response:
    assert response.status == 200
run("stop", "employee-db")
try:
    try:
        urllib.request.urlopen(origin+"/health/ready")
        raise AssertionError("readiness succeeded without database")
    except urllib.error.HTTPError as error:
        assert error.code == 503
    with urllib.request.urlopen(origin+"/health/live") as response:
        assert response.status == 200
finally:
    run("start", "employee-db")
print("Database outage readiness passed, database restarted")
