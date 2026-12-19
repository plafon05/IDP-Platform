const assert=require('node:assert/strict');
const {randomUUID}=require('node:crypto');
const {setTimeout:wait}=require('node:timers/promises');
const {readFile,writeFile}=require('node:fs/promises');
const origin=process.env.STAGE7_ORIGIN;
const mailpit=process.env.STAGE7_MAILPIT;
const fixture=process.env.STAGE7_FIXTURE || '/tmp/idp-stage7-fixture.json';
assert(origin && mailpit,'Use an isolated LOCAL installation');
const label=randomUUID().slice(0,8);
const dev='/development', ad=dev+'/adaptation', plans=dev+'/plans';
async function http(token,path,body,expected=200,method,attempt=0){
  const response=await fetch(origin+'/api/v1'+path,{
    method:method||(body?'POST':'GET'),
    headers:{Origin:origin,'Content-Type':'application/json',...(token?{Authorization:'Bearer '+token}:{})},
    body:body?JSON.stringify(body):undefined,
  });
  if(response.status===429 && attempt<55){await response.text();await wait(1250);return http(token,path,body,expected,method,attempt+1);}
  const data=response.status===204?null:await response.json();
  assert.equal(response.status,expected,path+' '+(data?.code||''));
  return data;
}
async function until(fn,predicate){
  for(let i=0;i<140;i++){
    const data=await fn();
    if(predicate(data))return data;
    await wait(350);
  }
  assert.fail('Expected state did not arrive');
}
async function activate(email,password){
  const msg=await until(async()=>{
    const r=await fetch(mailpit+'/api/v1/messages');
    return (await r.json()).messages.find(m=>m.To.some(t=>t.Address===email));
  },Boolean);
  const item=await(await fetch(mailpit+'/api/v1/message/'+msg.ID)).json();
  await http(null,'/auth/activate',{token:item.Text.match(/activate#token=([A-Za-z0-9_-]+)/)[1],password},204);
}
async function login(email,password){
  const {access_token}=await http(null,'/auth/login',{email,password});
  return {email,password,token:access_token,call:(path,body,expected,method)=>http(access_token,path,body,expected,method)};
}
function command(body){return {command_id:randomUUID(),...body};}
async function adaptation(){
  const rootFile=process.env.STAGE7_HR_CREDENTIALS || '/tmp/idp-stage7-hr.json';
  if(process.env.STAGE7_BOOTSTRAP_EMAIL){
    const email=process.env.STAGE7_BOOTSTRAP_EMAIL,password=randomUUID();
    await activate(email,password);
    await writeFile(rootFile,JSON.stringify({email,password}),{mode:0o600});
  }
  const root=JSON.parse(await readFile(rootFile,'utf8'));
  const hr=await login(root.email,root.password);
  const {id:department}=await hr.call('/departments',{name:'Отдел '+label},201);
  const {id:position}=await hr.call('/positions',{name:'Должность '+label});
  const {id:missing}=await hr.call('/positions',{name:'Вторая должность '+label});
  async function hire(name,fields={}){
    const email=name+'-'+label+'@example.test',password=randomUUID();
    const {id}=await hr.call('/employees',{full_name:name+' '+label,email,roles:['employee'],active:true,...fields});
    await activate(email,password);
    return {id,...await login(email,password)};
  }
  const manager=await hire('manager7',{roles:['employee','manager']});
  const outsider=await hire('outsider7',{roles:['employee','manager']});
  const content=title=>({title,stages:[{title:'Вводный этап',due_days:14,tasks:[
    {title:'Первая задача',instructions:'Инструкции',responsible:'employee',requires_review:true,weight:1,due_days:2,links:[]},
  ]}]});
  const generic=await hr.call(ad+'/templates',{position_id:position,active:true,content:content('Общий шаблон '+label)});
  const exact=await hr.call(ad+'/templates',{position_id:position,department_id:department,active:true,content:content('Точный шаблон '+label)});
  await hr.call(ad+'/templates',{position_id:position,department_id:department,active:true,content:content('Дубль')},409);
  await manager.call(ad+'/templates',undefined,403);
  const participant=await hire('new7',{manager_id:manager.id,position_id:position,department_id:department});
  const fallback=await hire('fallback7',{manager_id:manager.id,position_id:position});
  const hrNotices=async()=> (await hr.call('/notifications')).items.filter(n=>n.kind==='adaptation_template_missing');
  const baseline=new Set((await hrNotices()).map(n=>n.id));
  const unmatched=await hire('unmatched7',{manager_id:manager.id,position_id:missing});
  const row=await until(async()=> (await hr.call(ad+'/hires')).find(h=>h.employee_id===participant.id),h=>h?.state==='assigned');
  const basic=await until(async()=> (await hr.call(ad+'/hires')).find(h=>h.employee_id===fallback.id),h=>h?.state==='assigned');
  const absent=await until(async()=> (await hr.call(ad+'/hires')).find(h=>h.employee_id===unmatched.id),h=>h?.state==='no_template');
  assert.equal((await manager.call(plans+'/'+basic.plan_id)).plan.adaptation_template_id,generic.id);
  assert.equal(absent.plan_id,null);
  const incident=await until(hrNotices,items=>items.some(n=>!baseline.has(n.id)));
  assert.equal(incident.filter(n=>!baseline.has(n.id)).length,1);
  const unresolved=await Promise.all([hr.call(ad+'/hires/'+absent.hire_id+'/retry',{}),hr.call(ad+'/hires/'+absent.hire_id+'/retry',{})]);
  assert(unresolved.every(r=>r.state==='no_template'));
  assert.equal((await manager.call('/notifications')).items.filter(n=>n.kind==='adaptation_template_missing').length,0);
  assert.equal((await hrNotices()).filter(n=>!baseline.has(n.id)).length,1);
  const recovered=await hr.call(ad+'/templates',{position_id:missing,active:true,content:content('Повтор подбора '+label)});
  await outsider.call(ad+'/hires/'+absent.hire_id+'/retry',{},403);
  const retries=await Promise.all([hr.call(ad+'/hires/'+absent.hire_id+'/retry',{}),hr.call(ad+'/hires/'+absent.hire_id+'/retry',{})]);
  assert(retries.every(r=>r.state==='assigned'));
  const rec=await unmatched.call(plans+'?kind=adaptation');
  assert.equal(rec.total,1);
  assert.equal(rec.items[0].adaptation_template_id,recovered.id);
  assert.equal((await participant.call(plans)).total,0);
  assert.equal((await participant.call(plans+'?kind=adaptation')).total,1);
  const path=plans+'/'+row.plan_id;
  await outsider.call(path,undefined,403);
  let plan=(await participant.call(path)).plan;
  assert.equal(plan.hire_id,row.hire_id);
  assert.equal(plan.adaptation_template_id,exact.id);
  assert.equal(plan.adaptation_template_version,1);
  assert.equal(plan.status,'active');
  assert.equal(plan.content.stages[0].tasks[0].deadline,new Date(Date.parse(plan.content.start_date)+2*86400000).toISOString().slice(0,10));
  await hr.call(ad+'/templates/'+exact.id,{position_id:position,department_id:department,active:true,expected_version:1,content:content('Обновлённый шаблон '+label)},200,'PUT');
  assert.equal((await hr.call(ad+'/templates/'+exact.id+'/versions')).length,2);
  assert.equal((await participant.call(path)).plan.content.title,'Точный шаблон '+label);
  const id=plan.content.stages[0].tasks[0].id;
  const commandPath=path+'/commands';
  const change=structuredClone(plan.content);
  change.stages[0].tasks[0].title='Уточнение в персональном плане';
  await participant.call(commandPath,command({action:'edit',expected_revision:plan.revision,content:change,reason:'Уточнение'}),403);
  plan=await manager.call(commandPath,command({action:'edit',expected_revision:plan.revision,content:change,reason:'Уточнение'}));
  plan=await participant.call(commandPath,command({action:'submit',expected_revision:plan.revision,task_id:id,body:'Результат'}));
  assert.equal(plan.progress,0);
  plan=await manager.call(commandPath,command({action:'review',expected_revision:plan.revision,task_id:id,result_id:plan.content.stages[0].tasks[0].result_id,approve:true}));
  assert.equal(plan.progress,100);
  const historyPath=path+'/tasks/'+id+'/history';
  const history=await participant.call(historyPath);
  assert.deepEqual(history.map(item=>item.action),['added','edited','submit','review']);
  assert.equal(history[2].actor_id,participant.id);
  assert.equal(history[3].actor_id,manager.id);
  assert(history.every(item=>Number.isFinite(Date.parse(item.occurred_at))));
  await outsider.call(historyPath,undefined,403);
  await manager.call(path+'/tasks/'+randomUUID()+'/history',undefined,404);
  const edited=structuredClone(plan.content);
  edited.stages[0].tasks=[];
  plan=await manager.call(commandPath,command({action:'edit',expected_revision:plan.revision,content:edited,reason:'Задание снято'}));
  assert.equal((await participant.call(historyPath)).at(-1).action,'removed');
  plan=await manager.call(commandPath,command({action:'cancel',expected_revision:plan.revision,reason:'Смена программы'}));
  assert.equal(plan.status,'cancelled');
  assert.equal((await hr.call(ad+'/templates/'+exact.id+'/versions')).find(item=>item.version===1).content.stages[0].tasks[0].title,'Первая задача');
  const stored={origin,hr:root,manager:{id:manager.id,email:manager.email,password:manager.password},participant:{id:participant.id,email:participant.email,password:participant.password},
    outsider:{id:outsider.id,email:outsider.email,password:outsider.password},plan:row.plan_id,position,department};
  await writeFile(fixture,JSON.stringify(stored),{mode:0o600});
  console.log('Stage 7 adaptation: template versions, exact and fallback scopes, missing-template retry, role boundaries, separate copy, review and cancellation passed');
}

async function run(){
 await adaptation();
}
run().catch(e=>{console.error(e);process.exitCode=1;});
