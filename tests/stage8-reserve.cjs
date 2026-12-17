const assert = require('node:assert/strict');
const { randomUUID } = require('node:crypto');
const { readFile, writeFile } = require('node:fs/promises');
const { setTimeout: sleep } = require('node:timers/promises');

async function run() {
  const fixture = JSON.parse(await readFile(process.env.STAGE7_FIXTURE || '/tmp/idp-stage7-fixture.json'));
  async function request(token, path, { body, method = body ? 'POST' : 'GET', status = 200 } = {}) {
    for (let attempt = 0; attempt < 54; attempt++) {
      const response = await fetch(fixture.origin + '/api/v1' + path, {
        method, headers: { Origin: fixture.origin, 'Content-Type': 'application/json', Authorization: 'Bearer ' + (token ?? '') },
        body: body ? JSON.stringify(body) : undefined,
      });
      if (response.status === 429) { await response.text(); await sleep(1300); continue; }
      const data = response.status === 204 ? null : await response.json();
      assert.equal(response.status, status, path + ' ' + (data?.code ?? ''));
      return data;
    }
    assert.fail('Rate limit: ' + path);
  }
  async function login({ email, password }) {
    const { access_token: token } = await request(null, '/auth/login', { body: { email, password } });
    return (path, options) => request(token, path, options);
  }
  const hr = await login(fixture.hr);
  const manager = await login(fixture.manager);
  const staff = await login(fixture.participant);
  const outsider = await login(fixture.outsider);
  const name = 'Резерв ' + randomUUID().slice(0, 8);
  const { id: group } = await hr('/talent/groups', { body: { name }, status: 201 });
  const { id: competency } = await hr('/talent/competencies', {
    body: { group_id: group, name, levels: ['Начальный', 'Рабочий', 'Эксперт'] }, status: 201,
  });
  const { profile_id: id, version } = await hr('/talent/position-profiles', {
    body: { name, requirements: [{ competency_id: competency, level: 2 }] }, status: 201,
  });
  const person = '/employees/' + fixture.participant.id;
  const { profile } = await hr(person);
  const reserve = '/talent/reserve';
  const candidate = reserve + '/candidates/' + id;
  const criterion = { profile_version: version, expected_revision: 0, max_gap: 0, min_results: 0, active: true };
  const talentPath = '/talent/people/' + fixture.participant.id;
  const history = talentPath + '/reserve/' + id;
  await staff(reserve + '/criteria', { status: 403 });
  await manager(reserve + '/criteria/' + id, { method: 'PUT', body: criterion, status: 403 });
  await hr(reserve + '/criteria/' + id, { method: 'PUT', body: criterion });
  await hr(reserve + '/criteria/' + id, { method: 'PUT', body: criterion, status: 409 });
  const mine = async () => (await manager(candidate)).items.find(row => row.id === fixture.participant.id);
  assert.equal((await mine()).screening, 'insufficient_data');
  assert.equal((await outsider(candidate)).items.length, 0);
  await hr(person, { method: 'PUT', body: { ...profile, position_profile_id: id } });
  let composite;
  for (let i = 0; i < 30; i++) {
    try { composite = await manager(talentPath); } catch (error) { if (!error.message.includes('PROJECTION_PENDING')) throw error; }
    if (composite?.current?.profile_id === id && composite.development.some(row => row.plan_id === fixture.plan && row.adaptation)) break;
    await sleep(600);
  }
  assert.equal(composite?.current?.profile_id, id);
  assert(composite.development.some(row => row.plan_id === fixture.plan && row.adaptation));
  const assessment = { request_id: randomUUID(), profile_id: id, version, competency_id: competency, level: 2, mode: 'pending', basis: 'Проверка резерва' };
  await manager(talentPath + '/assessments', { body: assessment, status: 201 });
  assert.equal((await mine()).screening, 'insufficient_data');
  await manager(talentPath + '/assessments', { body: { ...assessment, mode: 'final', request_id: randomUUID() }, status: 201 });
  const screened = await mine();
  assert.equal(screened.screening, 'recommended');
  assert.equal(screened.included, false);

  const action = { command_id: randomUUID(), profile_version: version, expected_revision: 0, reason: 'Основание рекомендации' };
  await manager(history + '/recommend', { body: action, status: 201 });
  await manager(history + '/recommend', { body: action });
  await outsider(history, { status: 403 });
  assert.equal((await mine()).manager_recommended, true);
  const include = { ...action, command_id: randomUUID(), included: true, reason: 'Основание включения' };
  await manager(history + '/decide', { body: include, status: 403 });
  await hr(history + '/decide', { body: include, status: 201 });
  await hr(history + '/decide', { body: include });
  assert.equal((await mine()).included, true);
  await hr(history + '/decide', { body: { ...include, command_id: randomUUID(), included: false }, status: 409 });
  await hr(history + '/decide', { body: { ...include, command_id: randomUUID(), included: false, expected_revision: 1, reason: 'Основание исключения' }, status: 201 });
  const log = await hr(history);
  assert.deepEqual(log.decisions.map(d => d.included), [false, true]);
  assert.equal(log.recommendations.length, 1);
  assert.equal((await mine()).included, false);
  if (process.env.STAGE8_CHECK_INACTIVE === '1') {
    const current = (await hr(person)).profile;
    await hr(history + '/decide', { body: { ...include, expected_revision: 2, command_id: randomUUID() }, status: 201 });
    await hr(person, { method: 'PUT', body: { ...current, active: false } });
    try {
      const inactive = (await hr(candidate)).items.find(row => row.id === fixture.participant.id);
      assert.equal(inactive.screening, 'inactive');
      assert.equal(inactive.included, true);
      await hr(history + '/decide', { body: { ...include, expected_revision: 3, command_id: randomUUID() }, status: 403 });
      await hr(history + '/decide', { body: { ...include, included: false, expected_revision: 3, command_id: randomUUID() }, status: 201 });
      assert.equal((await hr(history)).decisions[0].included, false);
    } finally {
      const latest = (await hr(person)).profile;
      await hr(person, { method: 'PUT', body: { ...latest, active: true } });
    }
  }
  if (process.env.STAGE8_FIXTURE) await writeFile(process.env.STAGE8_FIXTURE, JSON.stringify({ ...fixture, reserve: { id, name, competency } }), { mode: 0o600 });
  console.log('Reserve: scoped roster, composed profile from existing development, Pending/Final distinction, recommendation, explicit HR decision, replay and history passed');
}
run().catch(error => { console.error(error); process.exitCode = 1; });
