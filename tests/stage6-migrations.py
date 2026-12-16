"""Exercise stage 6 upgrades and reversals in disposable databases."""
import os
from pathlib import Path
import subprocess
import uuid

project = os.environ.get("COMPOSE_PROJECT_NAME", "")
if not project.startswith("idp-stage6-"):
    raise RuntimeError("Use an isolated idp-stage6-* Compose project")
settings = dict(line.split("=", 1) for line in Path(".env.bootstrap").read_text().splitlines()
                if "=" in line and not line.startswith("#"))
compose = ["docker", "compose", "--env-file", ".env.bootstrap", "-p", project, "-f", "docker-compose.yml"]
if override := os.environ.get("STAGE6_COMPOSE_OVERRIDE"):
    compose += ["-f", override]

def run(*args):
    result = subprocess.run(compose + list(args), capture_output=True, text=True)
    if result.returncode:
        raise RuntimeError("Compose test command failed (output suppressed to protect configuration)")
    return result.stdout.strip()

for service, previous, current in [("talent", 3, 7), ("development-plan", 3, 5), ("notification", 2, 3)]:
    db = service + "-db"
    name = "stage6_check_" + uuid.uuid4().hex
    run("exec", "-T", db, "createdb", "-U", "postgres", name)
    try:
        url = f"postgres://postgres:{settings['BOOTSTRAP_DB_PASSWORD']}@{db}:5432/{name}?sslmode=disable"
        args = ["run", "--rm", "-T", "--no-deps", service+"-migrate", "-path", "/migrations", "-database", url]
        def version():
            return run("exec", "-T", db, "psql", "-U", "postgres", "-d", name,
                       "-Atqc", "SELECT version,dirty FROM schema_migrations")
        run(*args, "up", str(previous))
        assert version() == f"{previous}|f"
        run(*args, "goto", str(current))
        assert version() == f"{current}|f"
        run(*args, "down", str(current-previous))
        assert version() == f"{previous}|f"
        run(*args, "goto", str(current))
        run(*args, "goto", str(current))
        assert version() == f"{current}|f"
        print(f"{service}: database migration {previous} → {current} → {previous} → {current}, repeated target passed")
    finally:
        run("exec", "-T", db, "dropdb", "-U", "postgres", name)
