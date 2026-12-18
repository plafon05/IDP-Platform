const assert = require('node:assert/strict');
const { randomUUID } = require('node:crypto');
const { readFile } = require('node:fs/promises');
const { setTimeout: sleep } = require('node:timers/promises');
const { execFileSync } = require('node:child_process');

const inbox = '/notifications';
const plans = '/development/plans';
const day = delta => new Date(Date.now() + delta * 86400000).toISOString().slice(0, 10);
const command = fields => ({ command_id: randomUUID(), ...fields });

async function until(action, matches, label) {
  for (let attempt = 0; attempt < 100; attempt++) {
    const result = await action();
    if (matches(result)) return result;
    await sleep(400);
  }
  assert.fail(label);
}

async function run() {
  const fixture = JSON.parse(await readFile(process.env.STAGE7_FIXTURE || '/tmp/idp-stage7-fixture.json', 'utf8'));
  const origin = fixture.origin;
  async function call(token, path, { body, status = 200, method = body ? 'POST' : 'GET' } = {}) {
    for (let attempt = 0; attempt < 55; attempt++) {
      const response = await fetch(origin + '/api/v1' + path, {
        method, headers: {
          Origin: origin, 'Content-Type': 'application/json',
          ...(token ? { Authorization: 'Bearer ' + token } : {}),
        }, body: body === undefined ? undefined : JSON.stringify(body),
      });
      const data = response.status !== 204 ? await response.json() : null;
      if (response.status === 429) { await sleep(1250); continue; }
      assert.equal(response.status, status, path + ' ' + (data?.code || ''));
      return data;
    }
    assert.fail('Rate limit did not recover for ' + path);
  }
  async function login({ email, password }) {
    const { access_token: token } = await call(null, '/auth/login', { body: { email, password } });
    return { token, call: (path, options) => call(token, path, options) };
  }
  const manager = await login(fixture.manager);
  const employee = await login(fixture.participant);
  const outsider = await login(fixture.outsider);
  const hr = await login(fixture.hr);
  const stream = (actor, after, signal) => fetch(origin + '/api/v1' + inbox + '/stream', {
    headers: { Authorization: 'Bearer ' + actor.token, 'Last-Event-ID': String(after) }, signal,
  });
  async function event(response, matches) {
    assert.equal(response.status, 200);
    assert.match(response.headers.get('content-type'), /text\/event-stream/);
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
    let buffer = '';
    try {
      for (;;) {
        const chunk = await reader.read();
        assert(!chunk.done, 'SSE ended before expected event');
        buffer += chunk.value;
        let boundary;
        while ((boundary = buffer.indexOf('\n\n')) >= 0) {
          const frame = buffer.slice(0, boundary);
          buffer = buffer.slice(boundary + 2);
          const lines = frame.split('\n');
          const data = lines.find(line => line.startsWith('data: '));
          const id = lines.find(line => line.startsWith('id: '));
          if (data && id && matches(JSON.parse(data.slice(6)))) return Number(id.slice(4));
        }
      }
    } finally {
      await reader.cancel();
    }
  }
  const ci = process.env.GITHUB_ACTIONS === 'true' && process.env.COMPOSE_PROJECT_NAME === 'idp-kafka-recovery-ci';
  const project = ci ? 'idp-kafka-recovery-ci' : 'idp-stage7-verify';
  const composeOptions = process.env.STAGE7_COMPOSE_ENV && process.env.STAGE7_COMPOSE_OVERRIDE
    ? ['compose', '--env-file', process.env.STAGE7_COMPOSE_ENV, '-f', 'docker-compose.yml',
      '-f', process.env.STAGE7_COMPOSE_OVERRIDE, '-p', project] : null;
  const isolated = ci ? origin === 'http://localhost:8081' : /^http:\/\/(localhost|127\.0\.0\.1):18073$/.test(origin);
  const compose = (...args) => {
    assert(isolated && composeOptions, 'SMTP and database fault checks require the isolated Stage 7 Compose project');
    return execFileSync('docker', [...composeOptions, ...args], { encoding: 'utf8' }).trim();
  };
  const sql = (service, statement) => compose('exec', '-T', service + '-db', 'sh', '-c',
    'exec psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -At -v ON_ERROR_STOP=1 -c "$1"', 'psql', statement);

  const prefs = await employee.call(inbox + '/settings');
  assert(prefs.find(row => row.category === 'plans')?.mandatory_in_app);
  await employee.call(inbox + '/settings', { method: 'PUT', status: 400, body: { category: 'plans', in_app: false, email: true } });
  const mailPreference = { category: 'plans', in_app: true, email: true };
  await employee.call(inbox + '/settings', { method: 'PUT', status: 204, body: mailPreference });

  async function createPlan(title, expired) {
    const task = randomUUID();
    return manager.call(plans, { status: 201, body: command({
      employee_id: fixture.participant.id, content: {
        title, start_date: day(-4), end_date: day(7),
        stages: [{ title: 'Этап', deadline: day(expired ? -1 : 4), reminders: { overdue: true }, tasks: [
          { id: task, title: 'Задание', weight: 1, criterion: 'employee_mark', requires_review: true,
            deadline: day(expired ? -1 : 3), reminders: { overdue: true } },
        ], checkpoints: [{ title: 'Контрольная точка', task_ids: [task] }] }],
      },
    }) });
  }
  let plan = await createPlan('Контроль этапа 7 ' + randomUUID().slice(0, 8), true);
  const path = plans + '/' + plan.id;
  const getNotices = async (actor, id = plan.id) => (await actor.call(inbox)).items.filter(row => row.plan_id === id);
  const cursor = (await employee.call(inbox)).cursor;
  const liveResponse = await stream(employee, cursor, AbortSignal.timeout(32000));
  plan = await manager.call(path + '/commands', { body: command({ action: 'assign', expected_revision: plan.revision }) });
  const assignedId = await event(liveResponse, row => row.kind === 'assigned' && row.plan_id === plan.id);
  await outsider.call(path, { status: 403 });
  await outsider.call(inbox + '/' + assignedId + '/read', { body: {}, status: 404 });
  await until(() => getNotices(employee), rows => rows.filter(row => row.kind === 'deadline_overdue').length === 2 &&
    rows.some(row => row.id === assignedId && row.mail_status === 'delivered'), 'assignment, overdue stage/task and mail');
  await employee.call(inbox + '/' + assignedId + '/read', { body: {}, status: 204 });
  await employee.call(inbox + '/' + assignedId + '/read', { body: {}, status: 204 });
  assert((await getNotices(employee)).find(row => row.id === assignedId)?.read_at);
  assert.equal((await outsider.call(inbox)).items.some(row => row.id === assignedId), false);

  async function reschedule(delta) {
    const content = structuredClone(plan.content);
    for (const item of [content.stages[0], content.stages[0].tasks[0]]) {
      item.deadline = day(delta);
      item.reminders.before_hours = [24];
    }
    plan = await manager.call(path + '/commands', { body: command({ action: 'edit', reason: 'Перенос срока', expected_revision: plan.revision, content }) });
  }
  await reschedule(4);
  await reschedule(5);
  if (composeOptions) {
    assert.match(plan.id, /^[a-f0-9-]{36}$/);
    const where = " WHERE plan_id='" + plan.id + "'";
    assert.equal(sql('development-plan', 'SELECT count(*) FROM plan_reminders' + where + ' AND cancelled_at IS NOT NULL'), '6');
    assert.equal(sql('development-plan', 'SELECT count(*) FROM plan_reminders' + where + ' AND cancelled_at IS NULL AND emitted_at IS NULL'), '4');
    sql('development-plan', "UPDATE plan_reminders SET fire_at=clock_timestamp()" + where + " AND cancelled_at IS NULL AND kind='due'");
    await until(() => getNotices(employee), rows => rows.filter(row => row.kind === 'deadline_due').length === 2, 'rescheduled stage and task reminders');
  }

  const resumeFrom = (await employee.call(inbox)).cursor;
  const task = () => plan.content.stages[0].tasks[0];
  plan = await employee.call(path + '/commands', { body: command({ action: 'submit', task_id: task().id, body: 'Результат', expected_revision: plan.revision }) });
  await until(() => getNotices(manager), rows => rows.some(row => row.kind === 'review_requested'), 'request for manager review');
  plan = await manager.call(path + '/commands', { body: command({ action: 'review', task_id: task().id, result_id: task().result_id, approve: true, expected_revision: plan.revision }) });
  await until(() => getNotices(employee), rows => rows.some(row => row.kind === 'review_accepted'), 'review result');
  assert(await event(await stream(employee, resumeFrom, AbortSignal.timeout(32000)), row => row.kind === 'review_accepted') > resumeFrom);
  for (const actor of [manager, employee]) {
    await until(() => getNotices(actor), rows => rows.some(row => row.kind === 'checkpoint'), 'checkpoint notice for each participant');
  }

  if (composeOptions) {
    let retryPlan;
    try {
      compose('stop', 'mailpit');
      retryPlan = await createPlan('Восстановление SMTP ' + randomUUID().slice(0, 8), false);
      await manager.call(plans + '/' + retryPlan.id + '/commands', { body: command({ action: 'assign', expected_revision: retryPlan.revision }) });
      const [notice] = await until(() => getNotices(employee, retryPlan.id), rows => rows.some(row => row.kind === 'assigned' && row.mail_status === 'pending'), 'queued mail');
      assert(Number.isSafeInteger(notice.id));
      await until(() => sql('notification', 'SELECT attempts FROM delivery_jobs WHERE notification_id=' + notice.id), attempts => Number(attempts) > 0, 'recorded SMTP failure');
    } finally {
      compose('start', 'mailpit');
    }
    await until(() => getNotices(employee, retryPlan.id), rows => rows.some(row => row.kind === 'assigned' && row.mail_status === 'delivered'), 'SMTP recovery');
  }

  if (process.env.STAGE7_REVOKE_ACCESS === '1') {
    assert(isolated);
    const response = await stream(outsider, (await outsider.call(inbox)).cursor, AbortSignal.timeout(14000));
    assert.equal(response.status, 200);
    const path = '/employees/' + fixture.outsider.id;
    const { profile } = await hr.call(path);
    await hr.call(path, { method: 'PUT', body: { ...profile, active: false } });
    try {
      const reader = response.body.getReader();
      while (!(await reader.read()).done) {}
      const rejected = await stream(outsider, 0, AbortSignal.timeout(8000));
      assert.equal(rejected.status, 401);
      await rejected.body?.cancel();
    } finally {
      const latest = (await hr.call(path)).profile;
      await hr.call(path, { method: 'PUT', body: { ...latest, active: true } });
    }
  }
  console.log('Stage 7: reminders, preferences, inbox isolation and read state, live and resumed SSE, review' +
    (composeOptions ? ', reminder recalculation and SMTP recovery' : '') +
    (process.env.STAGE7_REVOKE_ACCESS === '1' ? ', SSE access revocation' : '') + ' passed');
}

run().catch(error => { console.error(error); process.exitCode = 1; });
