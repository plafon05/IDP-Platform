"""Apply up/down/up to a new disposable database in the isolated local stack."""
import os
from pathlib import Path
import subprocess
import uuid

if os.environ.get('COMPOSE_PROJECT_NAME') not in {'idp-stage5-verify', 'idp-stage5-final'}:
    raise RuntimeError('Migration rollback checks require an isolated stage 5 project')
settings = dict(line.split('=', 1) for line in Path('.env.bootstrap').read_text().splitlines() if '=' in line and not line.startswith('#'))
compose = ['docker', 'compose', '--env-file', '.env.bootstrap', '-p', os.environ['COMPOSE_PROJECT_NAME'], '-f', 'docker-compose.yml']
if override := os.environ.get('STAGE5_COMPOSE_OVERRIDE'):
    compose += ['-f', override]

def run(*args):
    result = subprocess.run(compose + list(args), capture_output=True, text=True)
    if result.returncode:
        raise RuntimeError('Migration check command failed (output suppressed to protect configuration)')
    return result.stdout.strip()

name = 'stage5_check_' + uuid.uuid4().hex
run('exec', '-T', 'development-plan-db', 'createdb', '-U', 'postgres', name)
try:
    url = 'postgres://postgres:' + settings['BOOTSTRAP_DB_PASSWORD'] + '@development-plan-db:5432/' + name + '?sslmode=disable'
    # Pin the historical stage 5 target once newer migrations exist in the tree.
    args = ['run', '--rm', '-T', '--no-deps', 'development-plan-migrate', '-path', '/migrations', '-database', url]
    for command in [('goto', '3'), ('down', '3'), ('goto', '3'), ('goto', '3')]:
        run(*args, *command)
    assert run('exec', '-T', 'development-plan-db', 'psql', '-U', 'postgres', '-d', name, '-Atqc', 'SELECT version,dirty FROM schema_migrations') == '3|f'
    valid, fractional = run('exec', '-T', 'development-plan-db', 'psql', '-U', 'postgres', '-d', name, '-Atqc', '''
        SELECT development_task_weights_valid('{"stages":[{"tasks":[{"weight":1}]}]}'),
               development_task_weights_valid('{"stages":[{"tasks":[{"weight":1.5}]}]}')
    ''').split('|')
    assert (valid, fractional) == ('t', 'f')
    print('Stage 5 migrations: clean up/down/up, repeated up and task weight check passed in disposable database')
finally:
    run('exec', '-T', 'development-plan-db', 'dropdb', '-U', 'postgres', name)
