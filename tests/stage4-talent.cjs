/* Use a separate LOCAL Compose project with a bootstrapped test HR. */
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const { randomUUID } = require('node:crypto');
const { readFile, writeFile } = require('node:fs/promises');
const { setTimeout: wait } = require('node:timers/promises');

const origin = process.env.STAGE4_ORIGIN || 'http://localhost:8081';
const mailpit = process.env.STAGE4_MAILPIT || 'http://localhost:8026';
const credentialFile = process.env.STAGE4_CREDENTIALS || '/tmp/idp-test-credentials.json';
const suffix = randomUUID().slice(0, 8);

async function request(path, { token, method, body, expected = 200, headers } = {}) {
  for (let attempt = 0; attempt < 65; attempt++) {
    const response = await fetch(origin + '/api/v1' + path, {
      method: method || (body ? 'POST' : 'GET'),
      headers: { Origin: origin, 'Content-Type': 'application/json', ...(token ? { Authorization: 'Bearer ' + token } : {}), ...headers },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const data = response.status === 204 ? undefined : await response.json();
    if (response.status === 429 && ![expected].flat().includes(429)) {
      await wait(1000);
      continue;
    }
    assert.ok([expected].flat().includes(response.status), `${path}: status ${response.status}, code ${data?.code || 'none'}`);
    if (response.status >= 400) assert.equal(data.correlation_id, response.headers.get('x-request-id'));
    return { status: response.status, data, headers: response.headers };
  }
  assert.fail('Rate limit did not reset for '+path);
}

async function authenticate(email, password) {
  const { data, headers } = await request('/auth/login', { body: { email, password } });
  const call = (path, options) => request(path, { ...options, token: data.access_token }).then(result => result.data);
  call.refresh = headers.get('set-cookie')?.match(/idp_refresh=([^;]+)/)?.[1];
  return call;
}

async function activate(email, password) {
  for (let attempt = 0; attempt < 60; attempt++) {
    const messages = (await (await fetch(mailpit + '/api/v1/messages')).json()).messages;
    const message = messages.find(item => item.To.some(target => target.Address === email));
    if (message) {
      const body = await (await fetch(mailpit + '/api/v1/message/' + message.ID)).json();
      const token = body.Text.match(/\/activate#token=([A-Za-z0-9_-]+)/)?.[1];
      assert.ok(token);
      await request('/auth/activate', { body: { token, password }, expected: 204 });
      return;
    }
    await wait(1000);
  }
  assert.fail('Test activation mail did not arrive');
}

async function person(hr, label, extra) {
  const email = label + '-' + suffix + '@example.test';
  const input = { full_name: label + ' ' + suffix, email, position: 'Кадровая должность', active: true, roles: ['employee'], ...extra };
  const { id } = await hr('/employees', { body: input });
  const password = randomUUID();
  await activate(email, password);
  return { id, input, password, call: await authenticate(email, password) };
}

async function projection(call, employee) {
  for (let attempt = 0; attempt < 40; attempt++) {
    const result = await call('/talent/people/' + employee, { expected: [200, 409] });
    if (!result.code) return result;
    assert.equal(result.code, 'PROJECTION_PENDING');
    await wait(500);
  }
  assert.fail('Personnel projection did not catch up');
}

async function browserAssessment(manager, employee) {
  const browser = await chromium.launch({ headless: true });
  try {
    const context = await browser.newContext();
    assert.ok(manager.call.refresh);
    await context.addCookies([{ name: 'idp_refresh', value: manager.call.refresh, url: origin, httpOnly: true, sameSite: 'Lax' }]);
    const page = await context.newPage();
    await page.goto(origin);
    await page.getByRole('button', { name: 'Команда', exact: true }).click();
    await page.getByRole('row').filter({ hasText: employee.input.full_name }).getByRole('button', { name: 'Профиль развития' }).click();
    const row = page.getByRole('row').filter({ has: page.getByRole('button', { name: 'Оценить', exact: true }) });
    await row.getByText('Не оценена', { exact: true }).waitFor();
    await row.getByText('Недостаточно данных', { exact: true }).waitFor();
    await row.getByRole('button', { name: 'Оценить', exact: true }).click();
    const dialog = page.getByRole('dialog');
    await dialog.getByLabel('Уровень', { exact: true }).press('ArrowDown');
    await page.getByText('2 · Выполняет самостоятельно', { exact: true }).click();
    await dialog.getByLabel('Основание').fill('Прямая оценка по результатам работы');
    const saved = page.waitForResponse(response => response.request().method() === 'POST' &&
      response.url().endsWith('/assessments') && response.status() === 201);
    await dialog.getByRole('button', { name: 'Сохранить оценку' }).click();
    await saved;
    await row.getByText('Дефицит 1', { exact: true }).waitFor();
  } finally {
    await browser.close();
  }
}

(async () => {
  let credentials;
  if (process.env.STAGE4_BOOTSTRAP_EMAIL) {
    credentials = { email: process.env.STAGE4_BOOTSTRAP_EMAIL, password: randomUUID() };
    await activate(credentials.email, credentials.password);
    await writeFile(credentialFile, JSON.stringify(credentials), { mode: 0o600, flag: 'wx' });
  } else {
    credentials = JSON.parse(await readFile(credentialFile, 'utf8'));
  }
  const hr = await authenticate(credentials.email, credentials.password);
  assert.equal((await hr('/talent/catalog')).can_manage, true);

  const { id: group } = await hr('/talent/groups', { body: { name: 'Инженерия ' + suffix }, expected: 201 });
  const levels = ['Работает с помощью', 'Выполняет самостоятельно', 'Обучает коллег', 'Строит практику'];
  const { id: competency } = await hr('/talent/competencies', {
    body: { group_id: group, name: 'Диагностика ' + suffix, levels }, expected: 201,
  });
  const createProfile = (name, level) => hr('/talent/position-profiles', {
    body: { name: name + ' ' + suffix, requirements: [{ competency_id: competency, level }] }, expected: 201,
  });
  const current = await createProfile('Инженер', 3);
  const goal = await createProfile('Старший инженер', 4);
  const alternate = await createProfile('Архитектор', 4);
  const transition = (target) => hr('/talent/transitions/' + current.profile_id + '/' + target.profile_id, {
    method: 'PUT', body: { description: 'Экспертиза в диагностике' }, expected: 204,
  });
  await Promise.all([transition(goal), transition(alternate)]);
  const { id: department } = await hr('/departments', { body: { name: 'Разработка ' + suffix }, expected: 201 });
  const manager = await person(hr, 'manager', { roles: ['employee', 'manager'], department_id: department });
  const employee = await person(hr, 'employee', { manager_id: manager.id, department_id: department, position_profile_id: current.profile_id });
  const separateHR = await person(hr, 'scoped-hr', { roles: ['employee', 'hr_admin'], hr_department_id: department, department_id: department });
  const outsider = await person(hr, 'outsider', {});
  const personPath = '/talent/people/' + employee.id;
  const assessmentPath = personPath + '/assessments';

  await hr('/integrations/actions', { body: { action: 'map-position', position_code: 'test-' + suffix, qualification_code: 'senior', internal_id: randomUUID() }, expected: 400 });
  await hr('/integrations/actions', { body: { action: 'map-position', position_code: 'test-' + suffix, qualification_code: 'senior', internal_id: goal.profile_id } });
  await employee.call('/talent/groups', { body: { name: 'Forbidden ' + suffix }, expected: 403 });
  await separateHR.call('/talent/people/' + outsider.id, { expected: 403 });
  await outsider.call(personPath, { expected: 403, headers: { 'X-Actor-Assertion': 'forged', 'X-Service-Token': 'forged' } });
  const initial = await projection(employee.call, employee.id);
  assert.equal(initial.personnel.department, 'Разработка ' + suffix);
  assert.equal(initial.current.profile_id, current.profile_id);
  assert.equal(initial.current.gap[0].status, 'not_assessed');
  assert.equal(initial.current.gap[0].delta, null);
  assert.equal((await separateHR.call(personPath)).can_assess, false);

  const assessment = (mode, level, profile = current) => ({
    profile_id: profile.profile_id, version: profile.version, mode, level, competency_id: competency, request_id: randomUUID(), basis: 'Проверка сценария',
  });
  await hr(assessmentPath, { body: assessment('final', 2), expected: 403 });
  await employee.call(assessmentPath, { body: assessment('final', 2), expected: 403 });
  await manager.call(assessmentPath, { body: assessment('self', 2), expected: 403 });
  await employee.call(assessmentPath, { body: assessment('self', 5), expected: 400 });
  const self = assessment('self', 3);
  const { id: selfId } = await employee.call(assessmentPath, { body: self, expected: 201 });
  assert.equal((await employee.call(assessmentPath, { body: self })).id, selfId);
  const pending = await manager.call(assessmentPath, { body: assessment('pending', 4), expected: 201 });
  const before = (await employee.call(personPath)).current.gap[0];
  assert.deepEqual([before.self, before.pending, before.final, before.delta], [3, 4, null, null]);

  await browserAssessment(manager, employee);
  await manager.call(assessmentPath + '/' + pending.id + '/decision', {
    body: { request_id: randomUUID(), decision: 'confirm', basis: 'Позднее подтверждение' }, expected: 409,
  });
  const provisional = await manager.call(assessmentPath, { body: assessment('pending', 3), expected: 201 });
  const mid = (await employee.call(personPath)).current.gap[0];
  assert.deepEqual([mid.self, mid.pending, mid.final, mid.delta], [3, 3, 2, 1]);
  const decisions = await Promise.all(['reject', 'confirm'].map(decision => manager.call(assessmentPath + '/' + provisional.id + '/decision', {
    body: { request_id: randomUUID(), decision, basis: 'Проверка одновременных решений' }, expected: [201, 409],
  })));
  assert.equal(decisions.filter(value => value.code === 'VERSION_CONFLICT').length, 1);
  const history = await employee.call(personPath + '/history');
  assert.equal(history.filter(item => item.resolves_id === provisional.id).length, 1);
  assert.equal(history.find(item => item.id === selfId).author_id, employee.id);
  assert.equal(history.find(item => item.id === pending.id).author_id, manager.id);
  const finish = await manager.call(assessmentPath, { body: assessment('pending', 3), expected: 201 });
  await manager.call(assessmentPath + '/' + finish.id + '/decision', {
    body: { request_id: randomUUID(), decision: 'confirm', basis: 'Подтверждено руководителем' }, expected: 201,
  });
  assert.equal((await employee.call(personPath)).current.gap[0].status, 'met');

  const setGoal = (profile, revision, expected = 204) => employee.call(personPath + '/career-goal', {
    method: 'PUT', body: { ...profile, revision }, expected,
  });
  await setGoal(goal, 0);
  const nextVersion = (profile, level, expected = 201) => hr('/talent/position-profiles/' + profile.profile_id + '/versions', {
    body: { base_version: profile.version, requirements: [{ competency_id: competency, level }] }, expected,
  });
  await Promise.all([nextVersion(current, 4), nextVersion(goal, 2)]);
  await nextVersion(current, 1, 409);
  await manager.call(assessmentPath, { body: assessment('final', 2), expected: 409 });
  const updated = await employee.call(personPath);
  assert.deepEqual([updated.current.version, updated.current.gap[0].delta, updated.target.version, updated.target.gap[0].delta], [2, 1, 1, 1]);
  const versionOne = await hr('/talent/position-profiles/' + current.profile_id + '/versions/1');
  assert.equal(versionOne.requirements[0].level, 3);
  await setGoal(alternate, updated.goal_revision);
  await setGoal(goal, updated.goal_revision, 409);
  assert.equal((await employee.call(personPath)).target.profile_id, alternate.profile_id);
  assert.equal((await hr('/employees/' + employee.id)).profile.position, employee.input.position);

  const actual = (await hr('/employees/' + employee.id)).profile;
  await hr('/employees/' + employee.id, { method: 'PUT', body: { ...actual, department_id: null, manager_id: null } });
  await manager.call(personPath, { expected: 403 });
  await manager.call(assessmentPath, { body: assessment('final', 4, updated.current), expected: 403 });
  await separateHR.call(personPath + '/history', { expected: 403 });
  const transferred = await projection(hr, employee.id);
  assert.equal(transferred.personnel.department, null);

  const transferredPersonnel = (await hr('/employees/' + employee.id)).profile;
  await hr('/employees/' + employee.id, { method: 'PUT', body: { ...transferredPersonnel, position_profile_id: '', active: false } });
  const inactive = await projection(hr, employee.id);
  assert.equal(inactive.personnel.mapping, 'unassigned');
  assert.equal(inactive.current, null);
  await employee.call(personPath, { expected: 401 });
  console.log('Talent UI, versions, assessments, retries, concurrent decision, goals and current Employee scopes passed');
})().catch(error => { console.error(error); process.exitCode = 1; });
