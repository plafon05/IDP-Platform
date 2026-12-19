/* Run on a separate LOCAL Compose project, with a bootstrapped test HR. */
const assert = require('node:assert/strict');
const { randomUUID } = require('node:crypto');
const { setTimeout: wait } = require('node:timers/promises');

const origin = process.env.STAGE41_ORIGIN || 'http://localhost:18411';
const mailpit = process.env.STAGE41_MAILPIT || 'http://localhost:18412';
const email = process.env.STAGE41_HR_EMAIL || 'stage41-hr@example.test';
const suffix = randomUUID().slice(0, 8);
const password = 'Test password ' + randomUUID();

function client(token) {
  return async (path, body, method, expected = 200) => {
    const response = await fetch(origin + '/api/v1' + path, {
      method: method || (body ? 'POST' : 'GET'),
      headers: { Origin: origin, 'Content-Type': 'application/json', ...(token && { Authorization: 'Bearer ' + token }) },
      body: body && JSON.stringify(body),
    });
    const data = response.status === 204 ? null : await response.json();
    if (expected !== null) assert.equal(response.status, expected, path + ' ' + data?.code);
    return expected === null ? { status: response.status, data } : data;
  };
}
const anonymous = client();

async function activate(address, secret = password) {
  for (let i = 0; i < 45; i++) {
    const { messages } = await (await fetch(mailpit + '/api/v1/messages')).json();
    const message = messages?.find(item => item.To.some(recipient => recipient.Address === address));
    if (message) {
      const mail = await (await fetch(mailpit + '/api/v1/message/' + message.ID)).json();
      const token = mail.Text.match(/\/activate#token=([A-Za-z0-9_-]+)/)?.[1];
      assert.ok(token);
      await anonymous('/auth/activate', { token, password: secret }, 'POST', 204);
      return;
    }
    await wait(1000);
  }
  assert.fail('Activation mail did not arrive');
}

async function login(address, secret = password) {
  const result = await anonymous('/auth/login', { email: address, password: secret });
  return client(result.access_token);
}

async function person(hr, name, fields) {
  const address = name.toLowerCase() + '-' + suffix + '@example.test';
  const data = { full_name: name + '-' + suffix, email: address, roles: ['employee'], ...fields };
  const { id } = await hr('/employees', data);
  return { id, email: address };
}

async function profile(call, id, condition) {
  for (let i = 0; i < 40; i++) {
    const response = await call('/talent/people/' + id, undefined, undefined, null);
    if (response.status === 200 && condition(response.data)) return response.data;
    assert.ok([200, 409].includes(response.status), response.data?.code);
    await wait(400);
  }
  assert.fail('Talent projection did not catch up');
}

async function browserCheck(address, secret, departmentName, positionName, employee, targetName) {
  const { chromium } = require('playwright');
  const browser = await chromium.launch({ headless: true });
  try {
    const page = await browser.newPage();
    await page.goto(origin);
    await page.getByLabel('Электронная почта').fill(address);
    await page.getByLabel('Пароль', { exact: true }).fill(secret);
    await page.getByRole('button', { name: 'Войти', exact: true }).click();
    await page.getByRole('link', { name: 'Кадровые должности', exact: true }).click();
    await page.getByText(positionName, { exact: true }).waitFor();
    await page.getByRole('link', { name: 'Оргструктура', exact: true }).click();
    await page.getByRole('cell', { name: departmentName, exact: true }).waitFor();
    await page.getByRole('link', { name: 'Сотрудники', exact: true }).click();
    await page.getByRole('row').filter({ hasText: employee.email }).getByRole('link', { name: 'Профиль развития' }).click();
    await page.getByRole('tab', { name: 'Карьерные цели', exact: true }).click();
    await page.getByText('История карьерных целей', { exact: true }).waitFor();
    await page.getByRole('cell', { name: targetName, exact: true }).waitFor();
  } finally {
    await browser.close();
  }
}

async function main() {
  const readiness = await fetch(origin + '/health/ready');
  assert.equal(readiness.status, 200, 'Compose is not ready');
  const hrPassword = process.env.STAGE41_HR_PASSWORD || password;
  if (!process.env.STAGE41_HR_PASSWORD || process.env.STAGE41_ACTIVATE === '1') await activate(email, hrPassword);
  const hr = await login(email, hrPassword);
  const rootName = 'Корневое ' + suffix;
  const root = await hr('/departments', { name: rootName }, 'POST', 201);
  const child = await hr('/departments', { name: 'Дочернее ' + suffix, parent_id: root.id }, 'POST', 201);
  const departments = await hr('/departments');
  assert.equal(departments.find(row => row.id === child.id).parent_id, root.id);
  assert.equal((await hr('/departments/' + root.id,
    { name: rootName, parent_id: child.id, revision: root.revision }, 'PUT', 409)).code, 'DEPARTMENT_CYCLE');
  await hr('/departments/' + root.id, { name: rootName, parent_id: root.id, revision: root.revision }, 'PUT', 409);

  const a = await hr('/departments', { name: 'A ' + suffix }, 'POST', 201);
  const b = await hr('/departments', { name: 'B ' + suffix }, 'POST', 201);
  const move = (from, to) => hr('/departments/' + from.id, { name: 'Move ' + suffix, parent_id: to.id, revision: from.revision }, 'PUT', null);
  assert.deepEqual((await Promise.all([move(a, b), move(b, a)])).map(r => r.status).sort(), [200, 409]);

  const position = await hr('/positions', { name: 'Инженер ' + suffix, qualification: 'Senior' });
  await hr('/positions', { name: 'Инженер ' + suffix, qualification: 'Senior' }, 'POST', 409);
  const plain = await hr('/positions', { name: 'Инженер ' + suffix });
  assert.notEqual(plain.id, position.id);

  const talent = '/talent';
  const group = await hr(talent + '/groups', { name: 'Группа ' + suffix }, 'POST', 201);
  const competency = await hr(talent + '/competencies',
    { group_id: group.id, name: 'Компетенция ' + suffix, description: '', levels: ['Начальный', 'Уверенный'] }, 'POST', 201);
  await hr(talent + '/competencies/' + competency.id,
    { group_id: group.id, name: 'Компетенция ' + suffix, description: '', revision: 1, levels: ['Новый смысл', 'Уверенный'] }, 'PUT', 400);
  const requirements = [{ competency_id: competency.id, level: 1 }];
  async function positionProfile(name) {
    return hr(talent + '/position-profiles', { name: name + ' ' + suffix, requirements }, 'POST', 201);
  }
  const current = await positionProfile('Текущий');
  const targets = await Promise.all(['Цель A', 'Цель B', 'Цель C'].map(positionProfile));
  for (const target of targets) {
    await hr(talent + '/transitions/' + current.profile_id + '/' + target.profile_id, { description: 'Маршрут' }, 'PUT', 204);
  }

  const employee = await person(hr, 'Employee', { position_id: position.id, position_profile_id: current.profile_id, department_id: child.id });
  const scoped = await person(hr, 'Scoped-HR', { roles: ['hr_admin'], hr_department_id: root.id, department_id: root.id });
  await activate(employee.email);
  await activate(scoped.email);
  const self = await login(employee.email);
  const limited = await login(scoped.email);
  assert.deepEqual((await limited('/departments')).map(row => row.id), [root.id]);
  await limited('/employees/' + employee.id, undefined, undefined, 403);
  await limited('/talent/people/' + employee.id + '/career-goals', undefined, undefined, 403);
  await limited('/departments/' + child.id, { name: 'Forbidden', revision: child.revision }, 'PUT', 403);
  await self('/positions', undefined, undefined, 403);

  const renamed = 'Ведущий инженер ' + suffix;
  const updated = await hr('/positions/' + position.id, { name: renamed, qualification: 'Senior', revision: position.revision }, 'PUT');
  assert.equal(updated.id, position.id);
  await hr('/positions/' + position.id, { name: 'Устаревшее название', revision: position.revision }, 'PUT', 409);
  const { profile: personnel } = await hr('/employees/' + employee.id);
  assert.equal(personnel.position_id, position.id);
  assert.equal(personnel.position, renamed);
  assert.equal(personnel.position_profile_id, current.profile_id);
  await profile(self, employee.id, data => data.personnel.position_id === position.id && data.personnel.position === renamed);

  const goal = '/talent/people/' + employee.id + '/career-goal';
  const history = goal + 's';
  const select = (target, revision, expected) => self(goal, { profile_id: target.profile_id, version: 1, revision }, 'PUT', expected);
  await select(targets[0], 0, 204);
  await select(targets[0], 0, 204);
  const conflicts = await Promise.all([select(targets[1], 1, null), select(targets[2], 1, null)]);
  assert.deepEqual(conflicts.map(result => result.status).sort(), [204, 409]);
  const periods = await self(history);
  assert.equal(periods.length, 2);
  assert.equal(periods[0].ended_at, null);
  assert.equal(periods[1].ended_at, periods[0].started_at);
  assert.equal(periods[1].profile_id, targets[0].profile_id);
  assert.notEqual(periods[0].id, periods[1].id);
  assert.deepEqual((await self(history + '?before=2')).map(row => row.id), [periods[1].id]);
  await self(history + '?before=0', undefined, undefined, 400);
  const target = await profile(self, employee.id, data => data.target?.profile_id === periods[0].profile_id);
  assert.equal(target.target.version, periods[0].version);

  if (process.env.STAGE41_BROWSER === '1') await browserCheck(email, hrPassword, rootName, renamed, employee, periods[1].name);
  console.log('Stage 4.1 positions, department scope and cycles, immutable scales and career goal history passed');
}
main().catch(error => { console.error(error); process.exitCode = 1; });
