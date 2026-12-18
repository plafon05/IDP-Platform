const assert = require('node:assert/strict');
const { randomUUID } = require('node:crypto');
const { execFileSync } = require('node:child_process');
const { readFile, writeFile } = require('node:fs/promises');
const { setTimeout: sleep } = require('node:timers/promises');

async function setup() {
  const fixture = JSON.parse(await readFile(process.env.STAGE8_FIXTURE || '/tmp/idp-stage8-fixture.json'));
  const origin = fixture.origin;
  async function call(path, { token, body, method = body ? 'POST' : 'GET', status = 200, binary = false } = {}) {
    for (let i = 0; i < 50; i++) {
      const response = await fetch(origin + (path.startsWith('/health/') ? '' : '/api/v1') + path, {
        method, headers: { Origin: origin, 'Content-Type':'application/json', ...(token ? { Authorization:'Bearer '+token } : {}) },
        body: body ? JSON.stringify(body) : undefined,
      });
      if (response.status === 429) { await response.text(); await sleep(1300); continue; }
      const data = response.status === 204 ? null : binary && response.ok ? Buffer.from(await response.arrayBuffer()) : await response.json();
      assert.equal(response.status,status,path+' '+(data?.code || ''));
      return binary ? { data, headers: response.headers } : data;
    }
    assert.fail('Rate limit ' + path);
  }
  async function login({email,password}) {
    const { access_token: token }=await call('/auth/login',{body:{email,password}});
    return (path, options={}) => call(path,{token,...options});
  }
  return { fixture, call, login };
}

async function until(fn, condition, description) {
  for (let i = 0; i < 120; i++) {
    const result = await fn();
    if (condition(result)) return result;
    await sleep(400);
  }
  assert.fail(description);
}

function isolated(fixture, ...args) {
  const ci = process.env.GITHUB_ACTIONS === 'true' && process.env.COMPOSE_PROJECT_NAME === 'idp-kafka-recovery-ci';
  const project = ci ? 'idp-kafka-recovery-ci' : 'idp-stage7-verify';
  if (ci) assert.equal(fixture.origin,'http://localhost:8081');
  else assert.match(fixture.origin,/^http:\/\/(localhost|127\.0\.0\.1):18073$/);
  assert(process.env.STAGE8_COMPOSE_ENV && process.env.STAGE8_COMPOSE_OVERRIDE);
  return execFileSync('docker',['compose','--env-file',process.env.STAGE8_COMPOSE_ENV,'-f','docker-compose.yml',
    '-f',process.env.STAGE8_COMPOSE_OVERRIDE,'-p',project,...args],{encoding:'utf8'});
}

async function run() {
  const { fixture, call, login } = await setup();
  const hr = await login(fixture.hr), manager = await login(fixture.manager), staff = await login(fixture.participant), outsider = await login(fixture.outsider);
  const id = fixture.participant.id;
  const view = '/analytics/overview';
  const personal = view + '?employee_id=' + id;
  const first = await until(() => manager(personal), result => !result.partial &&
    result.adaptation.plans.cancelled >= 1 &&
    ['final', 'reserve'].every(kind => result.history.some(event => event.kind === kind)) &&
    result.history.some(event => event.kind === 'reserve' && !event.payload.included),
  'History bootstrap and fixture events reached Analytics');
  assert(first.updated_at && first.sources.every(source=>source.seeded_at));
  assert.equal(first.employees.length,1);
  assert(first.adaptation.plans.cancelled >= 1);
  assert(first.history.some(event=>event.kind==='final'));
  assert(first.history.some(event=>event.kind==='reserve' && event.payload.included));
  assert(first.history.some(event=>event.kind==='reserve' && !event.payload.included));
  assert.equal(first.employees[0].profile_id,fixture.reserve.id);
  await staff(view,{status:403});
  await outsider(personal,{status:403});
  const beforeKnown = await manager(personal + '&to=2000-01-01');
  assert.equal(beforeKnown.unknown_organization,1);
  assert.equal(beforeKnown.unknown_requirements,1);
  assert.equal(beforeKnown.development.progress,null);
  assert.equal((await hr(view+'?department_id='+fixture.department)).employees.some(row=>row.employee_id===id),true);
  await manager(view+'?from=invalid',{status:400});
  const existingFacts = first.plan_details.length;
  const date = delta => new Date(Date.now()+delta*86400000).toISOString().slice(0,10);
  const path = '/development/plans';
  const command = body => ({command_id:randomUUID(),...body});
  let plan;
  const outage=!!process.env.STAGE8_COMPOSE_ENV;
  try {
    if(outage) {
      isolated(fixture,'stop','analytics');
      await call('/health/ready');
      await manager(personal,{status:503});
    }
    plan=await manager(path,{status:201,body:command({employee_id:id,content:{
      title:'Проверка аналитики '+randomUUID().slice(0,8),start_date:date(-3),end_date:date(7),
      stages:[{title:'Этап',deadline:date(-1),tasks:[
        {title:'Результат с весом 1',criterion:'employee_mark',deadline:date(-1),weight:1,requires_review:false},
        {title:'Открытое задание с весом 3',criterion:'employee_mark',deadline:date(-1),weight:3,requires_review:false},
      ]}],
    }})});
    const planPath=path+'/'+plan.id+'/commands';
    plan=await manager(planPath,{body:command({action:'assign',expected_revision:plan.revision})});
    plan=await staff(planPath,{body:command({action:'submit',expected_revision:plan.revision,task_id:plan.content.stages[0].tasks[0].id,body:'Подтверждённый результат'})});
  } finally {
    if(outage) isolated(fixture,'start','analytics');
  }
  const change = await until(async()=>{
    try {return await manager(personal);} catch(error) {if(!error.message.includes('UNAVAILABLE'))throw error;return null;}
  }, result=>result?.plan_details.some(row=>row.plan_id===plan.id && row.stages[0].tasks[0].status==='completed'), 'Kafka catch-up');
  assert.equal(change.plan_details.length, existingFacts+1);
  const today = await manager(personal+'&from='+date(0));
  assert(today.development.completed_weight >= 1);
  assert(today.development.weight >= 4);
  assert.equal(today.development.progress,100*today.development.completed_weight/today.development.weight);
  assert(today.development.overdue_tasks>=1 && today.development.overdue_stages>=1);
  if (outage) {
    assert.match(plan.id,/^[a-f0-9-]{36}$/);
    const query = "UPDATE outbox SET published_at=NULL,next_attempt_at=clock_timestamp() WHERE aggregate_id='"+plan.id+"' AND event_type='development.plan_fact.v1' AND aggregate_version=1";
    isolated(fixture,'exec','-T','development-plan-db','sh','-c','psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v ON_ERROR_STOP=1 -Atc "$1"','psql',query);
    const expected = 'SELECT count(*) FROM analytics_facts WHERE kind=\'plan\' AND object_key=\'' + plan.id + '\'';
    await until(async () => isolated(fixture,'exec','-T','development-plan-db','sh','-c',
      'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atc "$1"','psql',
      "SELECT count(*) FROM outbox WHERE aggregate_id='"+plan.id+"' AND event_type='development.plan_fact.v1' AND published_at IS NULL").trim(), count => count==='0','Republished record');
    assert.equal(isolated(fixture,'exec','-T','analytics-db','sh','-c','psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atc "$1"','psql',expected).trim(),String(plan.revision));
    assert.equal((await manager(personal)).plan_details.find(row=>row.plan_id===plan.id).stages[0].tasks[0].status,'completed');
  }
  if (process.env.STAGE8_FIXTURE) await writeFile(process.env.STAGE8_FIXTURE,JSON.stringify({...fixture,analyticsPlan:plan.id}),{mode:0o600});
  console.log('Analytics: historical seed, weighted progress, overdue tasks and stages, period, scope, plans and adapted history'+
    (outage?', isolation during outage, Kafka catch-up, duplicate and late delivery':'')+' passed');
}
module.exports = { setup, until, isolated };
if (require.main === module) run().catch(error=>{console.error(error);process.exitCode=1;});
