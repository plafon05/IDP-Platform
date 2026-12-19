const assert = require('node:assert/strict');
const { randomUUID } = require('node:crypto');
const { readFile, writeFile } = require('node:fs/promises');
const { setTimeout: wait } = require('node:timers/promises');

const origin = process.env.STAGE6_ORIGIN;
const mailpit = process.env.STAGE6_MAILPIT;
const fixturePath = process.env.STAGE6_FIXTURE || '/tmp/idp-stage6-fixture.json';
const suffix = randomUUID().slice(0,8);
assert(origin && mailpit, 'Use an isolated LOCAL installation by setting STAGE6_ORIGIN and STAGE6_MAILPIT');

async function call(token, path, body, expected=200, method) {
  for (let attempt=0; attempt<65; attempt++) {
    const response = await fetch(origin+'/api/v1'+path, {
      method: method || (body ? 'POST' : 'GET'),
      headers: {Origin:origin, 'Content-Type':'application/json', ...(token ? {Authorization:'Bearer '+token} : {})},
      body: body ? JSON.stringify(body) : undefined,
    });
    const value = response.status===204 ? null : await response.json();
    if (response.status===429 && expected!==429) {
      await wait(1000);
      continue;
    }
    assert.equal(response.status,expected,path+' '+(value?.code || ''));
    return value;
  }
  assert.fail('Rate limit did not reset for '+path);
}

async function until(fn, check) {
  for (let i=0;i<80;i++) {
    const value=await fn();
    if (check(value)) return value;
    await wait(350);
  }
  assert.fail('Expected state did not arrive');
}

async function login(email,password) {
  const {access_token}=await call(null,'/auth/login',{email,password});
  return (path,body,expected,method)=>call(access_token,path,body,expected,method);
}

async function activate(email,password) {
  const message=await until(async()=>{
    const response=await fetch(mailpit+'/api/v1/messages');
    return (await response.json()).messages.find(m=>m.To.some(t=>t.Address===email));
  },Boolean);
  const body=await(await fetch(mailpit+'/api/v1/message/'+message.ID)).json();
  const token=body.Text.match(/activate#token=([A-Za-z0-9_-]+)/)[1];
  await call(null,'/auth/activate',{token,password},204);
}

async function run() {
  const hrFile=process.env.STAGE6_HR_CREDENTIALS || '/tmp/idp-stage6-hr.json';
  if (process.env.STAGE6_BOOTSTRAP_EMAIL) {
    const email=process.env.STAGE6_BOOTSTRAP_EMAIL,password=randomUUID();
    await activate(email,password);
    await writeFile(hrFile,JSON.stringify({email,password}),{mode:0o600});
  }
  const hrCredentials=JSON.parse(await readFile(hrFile,'utf8'));
  const hr=await login(hrCredentials.email,hrCredentials.password);
  const {id:group}=await hr('/talent/groups',{name:'Stage6 '+suffix},201);
  const competencies=[];
  for (const label of ['Проверка','Практика']) {
    const {id}=await hr('/talent/competencies',{group_id:group,name:label+' '+suffix,levels:['Начальный','Уверенный','Эксперт']},201);
    competencies.push(id);
  }
  const labels=['Основы','Самостоятельно','Экспертно'];
  const catalogPath='/talent/catalog';
  const legacy=(await hr(catalogPath)).competencies.find(c=>c.id===competencies[0]);
  assert(legacy.levels.every(level=>level.name===null));
  await hr('/talent/competencies/'+legacy.id,{group_id:legacy.group_id,name:legacy.name,description:legacy.description,revision:legacy.revision,level_names:labels},200,'PUT');
  const named=(await hr(catalogPath)).competencies.find(c=>c.id===legacy.id);
  assert.deepEqual(named.levels.map(level=>level.name),labels);
  assert.deepEqual(named.levels.map(level=>level.description),legacy.levels.map(level=>level.description));
  await hr('/talent/competencies/'+legacy.id,{group_id:legacy.group_id,name:legacy.name,description:legacy.description,revision:named.revision,level_names:['Изменение',...labels.slice(1)]},400,'PUT');
  const profile=await hr('/talent/position-profiles',{name:'Stage6 '+suffix,requirements:competencies.map(competency_id=>({competency_id,level:3}))},201);
  const {id:position}=await hr('/positions',{name:'Stage6 '+suffix});
  async function person(name, extra={}) {
    const email=name+'-'+suffix+'@example.test',password=randomUUID();
    const {id}=await hr('/employees',{full_name:name+' '+suffix,email,roles:['employee'],position_id:position,active:true,...extra});
    await activate(email,password);
    return {id,email,password,call:await login(email,password)};
  }
  const manager=await person('manager6',{roles:['employee','manager']});
  const employee=await person('employee6',{manager_id:manager.id,position_profile_id:profile.profile_id});
  const outsider=await person('outsider6',{roles:['employee','manager']});
  const personPath='/talent/people/'+employee.id, testsPath=personPath+'/test-assignments';
  await until(async()=>{
    try {return await employee.call(personPath);} catch(error) {if (!error.message.includes('PROJECTION_PENDING')) throw error;}
  }, data=>data?.current?.profile_id===profile.profile_id);
  for(const competency_id of competencies) {
    await manager.call(personPath+'/assessments',{mode:'final',request_id:randomUUID(),profile_id:profile.profile_id,version:1,competency_id,level:1,basis:'Начальная оценка этапа 6'},201);
  }
  const testLibrary='/talent/tests';
  const question={prompt:'Выберите точный ответ',kind:'single',required:true,options:['А','Б'],correct:[1],points:5,competency_ids:[competencies[0]]};
  const open={prompt:'Приведите пример',kind:'open',required:true,points:5};
  const template=await manager.call(testLibrary,{title:'Тест '+suffix,form:[question,open],published:false,instructions:'Ответьте по порядку',topics:['Практика '+suffix],difficulty:'medium',competency_ids:[competencies[0]],profile_ids:[profile.profile_id]});
  const v1=(await manager.call(testLibrary+'?scope=archive&q='+suffix)).items[0];
  assert.equal(v1.version,1);
  assert.equal((await outsider.call(testLibrary+'?q='+suffix)).total,0);
  await employee.call(testLibrary,undefined,403);
  await outsider.call(testsPath,undefined,403);
  await manager.call(testLibrary+'/'+template.id,{published:true,expected_revision:template.revision},200,'PUT');
  assert.equal((await outsider.call(testLibrary+'?scope=library&q='+suffix)).items[0].test_version_id,v1.test_version_id);
  const hrVersion=(await hr(testLibrary+'?scope=library&q='+suffix)).items[0];
  assert.equal(hrVersion.form[0].correct,undefined);
  assert.equal(hrVersion.form[0].points,0);
  const filters=new URLSearchParams({q:suffix,scope:'library',topic:'Практика',author:manager.id,difficulty:'medium',competency_id:competencies[0],profile_id:profile.profile_id});
  const page=await outsider.call(testLibrary+'?'+filters);
  assert.equal(page.total,1);
  assert.equal(page.page_size,20);
  assert.equal(page.items[0].test_version_id,v1.test_version_id);
  assert.deepEqual((await outsider.call(testLibrary+'?'+filters+'&page=2')).items,[]);
  await outsider.call(testLibrary+'?page_size=21',undefined,400);
  const paginationTag=randomUUID();
  for(let group=0;group<7;group++){
    await Promise.all(Array.from({length:3},(_,idx)=>manager.call(testLibrary,{
      title:paginationTag+' '+String(group*3+idx).padStart(2,'0'),form:[open],published:false,
    })));
  }
  const firstPage=await manager.call(testLibrary+'?scope=archive&q='+paginationTag);
  const nextPage=await manager.call(testLibrary+'?scope=archive&q='+paginationTag+'&page=2');
  assert.equal(firstPage.total,21);
  assert.equal(firstPage.items.length,20);
  assert.equal(nextPage.items.length,1);
  assert(!firstPage.items.some(item=>item.id===nextPage.items[0].id));
  const preview=testLibrary+'/'+template.id+'/versions/'+v1.test_version_id+'/preview';
  assert.equal((await outsider.call(preview)).instructions,'Ответьте по порядку');
  assert.equal((await manager.call(preview)).form[0].correct,undefined);
  await employee.call(preview,undefined,403);
  assert.equal((await manager.call(testsPath)).total,0);
  const makeTest={request_id:randomUUID(),test_version_id:v1.test_version_id,deadline:new Date(Date.now()+3600000).toISOString(),duration:120};
  const [standalone,repeat]=await Promise.all([manager.call(testsPath,makeTest),manager.call(testsPath,makeTest)]);
  assert.deepEqual(repeat,standalone);
  await manager.call(testsPath,{...makeTest,request_id:randomUUID(),deadline:new Date(Date.now()-1000).toISOString()},404);
  const short=await manager.call(testsPath,{...makeTest,request_id:randomUUID(),duration:1});
  await employee.call(testsPath+'/'+short.assignment_id+'/start',{});
  await wait(1100);
  await employee.call(testsPath+'/'+short.assignment_id+'/submit',{answers:[{choices:[1]},{text:'Просроченный ответ'}]},409);
  const versions=await manager.call(testLibrary+'/'+template.id+'/versions');
  const v2Update=await manager.call(testLibrary+'/'+template.id,{
    title:'Новая версия '+suffix,form:[{...question,prompt:'Новая формулировка'}],published:true,expected_revision:versions.items[0].revision,
  },200,'PUT');
  assert.equal(v2Update.version,2);
  const standalonePath=testsPath+'/'+standalone.assignment_id;
  const starts=await Promise.all([employee.call(standalonePath+'/start',{}),employee.call(standalonePath+'/start',{})]);
  assert.equal(starts[0].id,starts[1].id);
  const form=await employee.call(standalonePath);
  assert.equal(form.form[0].prompt,question.prompt);
  assert.equal(form.assignment.instructions,'Ответьте по порядку');
  assert.equal((await manager.call(testsPath+'?page=2')).page_size,20);
  assert.equal(form.form[0].correct,undefined);
  const answers={answers:[{choices:[1]},{text:'Пример'}]};
  const submitted=await employee.call(standalonePath+'/submit',answers);
  assert.deepEqual(await employee.call(standalonePath+'/submit',answers),submitted);
  await employee.call(standalonePath+'/submit',{answers:[{choices:[1]},{text:'Другой ответ'}]},409);
  assert.equal((await manager.call(standalonePath)).attempt.finalized_at,null);
  await employee.call(standalonePath+'/grade',{points:{1:5}},403);
  await manager.call(standalonePath+'/grade',{points:{1:6}},400);
  const graded=await manager.call(standalonePath+'/grade',{points:{1:4}});
  assert.equal(graded.score,9);
  assert.deepEqual(await manager.call(standalonePath+'/grade',{points:{1:4}}),graded);
  assert.equal((await manager.call(personPath)).current.gap.find(row=>row.competency_id===competencies[0]).final,1);
  const v2=(await manager.call(testLibrary+'?scope=archive&q='+suffix)).items[0];

  const isoDay=delta=>new Date(Date.now()+delta*86400000).toISOString().slice(0,10);
  const task={id:randomUUID(),title:'Тест в ИПР',criterion:'test_result',test_version_id:v2.test_version_id,duration:600,minimum_score:5,
    deadline:isoDay(7),weight:3,requires_review:true,competency_ids:competencies};
  const stage={title:'Этап',tasks:[task],checkpoints:[{title:'Контрольная точка',task_ids:[task.id]}]};
  const content={title:'Программа '+suffix,start_date:isoDay(0),end_date:isoDay(14),stages:[stage],competency_ids:competencies};
  const command=body=>({command_id:randomUUID(),...body});
  const program=await until(async()=>{
    try {return await manager.call('/development/programs',command({content}));}
    catch(error) {if(!error.message.includes('INVALID_INPUT')) throw error;}
  },Boolean);
  const recommendations=await manager.call(personPath+'/recommendations');
  assert(recommendations.recommendations.items.some(row=>row.id===program.id && row.kind==='plan'));
  assert(recommendations.recommendations.items.some(row=>row.kind==='task'));
  let plan=await manager.call('/development/plans',command({employee_id:employee.id,program_id:program.id,program_version:program.version,
    content:{start_date:isoDay(0),end_date:isoDay(14)}}),201);
  assert.equal(plan.basis.current.profile_id,profile.profile_id);
  const planPath='/development/plans/'+plan.id;
  const planState=async()=> (await manager.call(planPath)).plan;
  const taskOf=p=>p.content.stages[0].tasks[0];
  const pointOf=p=>p.content.stages[0].checkpoints[0];
  assert.notEqual(taskOf(plan).id,program.content.stages[0].tasks[0].id);
  assert.deepEqual(pointOf(plan).task_ids,[taskOf(plan).id]);
  async function mutate(action,fields={}) {
    plan=await manager.call(planPath+'/commands',command({action,expected_revision:plan.revision,...fields}));
    return plan;
  }
  await mutate('assign');
  plan=await until(planState,p=>taskOf(p).assignment_state==='ready');
  const oldTask=taskOf(plan);
  const oldPath=testsPath+'/'+oldTask.assignment_id;
  await employee.call(oldPath+'/start',{});
  const replacement=structuredClone(plan.content);
  replacement.stages[0].tasks[0]={...oldTask,test_version_id:v1.test_version_id,requires_review:true,minimum_score:5};
  // The draft program already proved version pinning. Replacing the active task creates a new assignment.
  await mutate('edit',{content:replacement,reason:'Другая версия теста'});
  plan=await until(planState,p=>taskOf(p).assignment_state==='ready' && taskOf(p).assignment_id!==oldTask.assignment_id);
  assert.equal(plan.progress,0);
  const cancelled=await until(()=>employee.call(oldPath),data=>data.assignment.cancelled);
  assert(cancelled.assignment.cancelled);
  await employee.call(oldPath+'/submit',{answers:[{choices:[1]}]},409);
  const activePath=testsPath+'/'+taskOf(plan).assignment_id;
  const edited=structuredClone(plan.content);
  edited.stages[0].tasks[0].deadline=isoDay(8);
  edited.stages[0].checkpoints[0].rules=competencies.map((competency_id,index)=>({competency_id,target_level:2,
    mode:index?'pending':'final',test_task_id:taskOf(plan).id,minimum_score:8}));
  await mutate('edit',{content:edited,reason:'Перенос срока и согласование правил'});
  const editedID=taskOf(plan).assignment_id;
  plan=await until(planState,p=>taskOf(p).assignment_state==='ready');
  assert.equal(taskOf(plan).assignment_id,editedID);
  const started=await employee.call(activePath+'/start',{});
  await employee.call(activePath+'/submit',{answers:[{choices:[1]},{text:'Пример для ИПР'}]});
  assert.equal((await planState()).progress,0);
  assert.equal((await manager.call(activePath+'/grade',{points:{1:4}})).id,started.id);
  plan=await until(planState,p=>taskOf(p).status==='on_review');
  assert.equal(plan.progress,0);
  assert.equal((await manager.call(personPath)).current.gap.find(row=>row.competency_id===competencies[0]).final,1);
  await mutate('review',{task_id:taskOf(plan).id,result_id:taskOf(plan).result_id,approve:true});
  plan=await until(planState,p=>pointOf(p).rules.every(rule=>rule.outcome==='final'||rule.outcome==='pending'));
  assert.equal(plan.progress,100);
  assert.equal(plan.status,'active');
  assert(pointOf(plan).reached);
  const evaluated=await manager.call(personPath);
  assert.equal(evaluated.current.gap.find(row=>row.competency_id===competencies[0]).final,2);
  const pending=evaluated.current.gap.find(row=>row.competency_id===competencies[1]);
  assert.equal(pending.final,1);
  assert.equal(pending.pending,2);
  assert.equal(plan.basis.current.gap.find(row=>row.competency_id===competencies[0]).final,1);
  await manager.call(personPath+'/assessments/'+pending.pending_id+'/decision',{decision:'confirm',basis:'Подтверждение оценки',request_id:randomUUID()},201);

  for (const actor of [manager,employee]) {
    await until(()=>actor.call('/notifications/checkpoints'),items=>items.some(item=>item.checkpoint_id===pointOf(plan).id));
  }
  assert(!(await outsider.call('/notifications/checkpoints')).some(item=>item.checkpoint_id===pointOf(plan).id));

  if (process.env.STAGE6_BROWSER_DATA || process.env.STAGE6_LMS_DATA) {
    const fixture={origin,manager:{id:manager.id,email:manager.email,password:manager.password},employee:{id:employee.id,email:employee.email,password:employee.password},plan:plan.id,competencies};
    if(process.env.STAGE6_LMS_DATA) {
      fixture.source='stage6-'+suffix;
      const makeTask=(title,course,requires_review=false)=>({title,criterion:'lms_result',course:{source_id:fixture.source,course_id:course},requires_review,deadline:isoDay(7),weight:1});
      const lmsContent={...content,title:'Обучение LMS '+suffix,stages:[{title:'Внешнее обучение',tasks:[makeTask('Сохранённый курс','one'),makeTask('Курс на проверку','one',true),makeTask('Старый результат','old')]}]};
      const lmsPlan=await manager.call('/development/plans',command({employee_id:employee.id,content:lmsContent}),201);
      const assigned=await manager.call('/development/plans/'+lmsPlan.id+'/commands',command({action:'assign',expected_revision:lmsPlan.revision}));
      fixture.lms_plan=assigned.id;
    }
    await writeFile(fixturePath,JSON.stringify(fixture),{mode:0o600});
  }
  console.log('Stage 6 API: scope, version pinning, separate attempts, timeout, review, replacement, deadline update, Skill Gap recommendations, F38 basis, Final and Pending passed');
}
run().catch(error=>{console.error(error);process.exitCode=1;});
