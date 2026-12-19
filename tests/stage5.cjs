const assert = require('node:assert/strict');
const { randomUUID } = require('node:crypto');
const { readFile, writeFile } = require('node:fs/promises');
const { setTimeout: wait } = require('node:timers/promises');
const origin = process.env.STAGE5_ORIGIN || 'http://localhost:8081';
const mailpit = process.env.STAGE5_MAILPIT || 'http://localhost:8026';
const suffix=randomUUID().slice(0,8);
const day = offset => new Date(Date.now() + offset * 86400000).toISOString().slice(0,10);
const hrFile = process.env.STAGE5_HR_CREDENTIALS || '/tmp/idp-stage5-root.json';
const fixtureFile = process.env.STAGE5_FIXTURE || '/tmp/idp-stage5-fixture.json';
async function request(token,path,body,expected=200,method){
 for(let attempt=0;attempt<65;attempt++){
  const response=await fetch(origin+'/api/v1'+path,{method:method||(body===undefined?'GET':'POST'),headers:{Origin:origin,...(!(body instanceof FormData)&&{'Content-Type':'application/json'}),...(token&&{Authorization:'Bearer '+token})},body:body===undefined?undefined:body instanceof FormData?body:JSON.stringify(body)});
  if(response.status===429&&expected!==429){await response.text();await wait(1000);continue}
  const data=response.status===204?null:response.headers.get('content-type')?.includes('application/octet-stream')?await response.text():response.headers.get('content-type')?.startsWith('image/')?await response.arrayBuffer():await response.json();
  assert.equal(response.status,expected,path+' '+(data?.code||''));
  return data;
 }
 throw Error('Rate limit did not reset');
}
async function login(email,password){const {access_token}=await request(null,'/auth/login',{email,password});return {token:access_token,call:(path,body,expected,method)=>request(access_token,path,body,expected,method)}}
async function activate(email,password){
 for(let i=0;i<60;i++){
  const {messages}=await(await fetch(mailpit+'/api/v1/messages')).json();
  const msg=messages.find(m=>m.To.some(t=>t.Address===email));
  if(msg){const data=await(await fetch(mailpit+'/api/v1/message/'+msg.ID)).json();const token=data.Text.match(/activate#token=([A-Za-z0-9_-]+)/)[1];await request(null,'/auth/activate',{token,password},204);return}
  await wait(1000);
 }throw Error('Activation timed out');
}
function content(title){return {title,goals:'Развитие',career_goals:'Карьера',theme:'Практика',profile_ids:[],competency_ids:[],start_date:day(-3),end_date:day(30),stages:[{title:'Этап',deadline:day(30),tasks:[
 {title:'Задание A',instructions:'Прочитать',deadline:day(7),weight:1,criterion:'employee_mark',requires_review:false,links:[],attachments:[]},
 {title:'Задание B',instructions:'Практика',deadline:day(30),weight:3,criterion:'employee_mark',requires_review:true,links:[],attachments:[]},
 ]}]}}
async function run(){
 let root;
 if(process.env.STAGE5_BOOTSTRAP_EMAIL){
  const email=process.env.STAGE5_BOOTSTRAP_EMAIL,password=randomUUID();
  await activate(email,password);await writeFile(hrFile,JSON.stringify({email,password,origin}),{mode:0o600});root=await login(email,password);
 }
 const credentials = process.env.STAGE5_HR_CREDENTIALS ? [hrFile] : [hrFile,'/tmp/idp-stage4-credentials.json','/tmp/idp-test-credentials.json'];
 for(const file of credentials){
  if(root)break;
  try{const c=JSON.parse(await readFile(file,'utf8'));root=await login(c.email,c.password);await writeFile(hrFile,JSON.stringify({...c,origin}),{mode:0o600});break}catch{}
 }
 assert(root,'A bootstrapped test HR is required');
 const {id:position}=await root.call('/positions',{name:'Stage5 '+suffix});
 async function person(label,extra={}){
  const email=label+'-'+suffix+'@example.test',password=randomUUID();
  const {id}=await root.call('/employees',{full_name:label+' '+suffix,email,roles:['employee'],position_id:position,active:true,...extra});
  await activate(email,password);return {id,email,password,...await login(email,password)};
 }
 const manager=await person('manager5',{roles:['employee','manager']});
 const employee=await person('employee5',{manager_id:manager.id});
 const outsider=await person('outside5',{roles:['employee','manager']});
 const teamPage=await manager.call('/employees?scope=team&active_only=true&page=1&page_size=20&q='+encodeURIComponent(employee.email));
 assert.deepEqual(teamPage.items.map(p=>p.id),[employee.id]);
 assert.equal(teamPage.total,1);
 assert.equal(teamPage.page,1);
 assert.equal(teamPage.page_size,20);
 assert.deepEqual((await manager.call('/employees?scope=team&page=2&q='+suffix)).items,[]);
 await employee.call('/employees?scope=team&page=1',undefined,403);
 await manager.call('/employees?scope=team&page_size=21',undefined,400);
 for(let group=0;group<5;group++){
  await Promise.all(Array.from({length:4},(_,idx)=>{
   const number=group*4+idx;
   return root.call('/employees',{full_name:'A-Team '+number+' '+suffix,email:'team'+number+'-'+suffix+'@example.test',
    roles:['employee'],position_id:position,active:true,manager_id:manager.id});
  }));
 }
 const firstPage=await manager.call('/employees?scope=team&page=1&page_size=20');
 const secondPage=await manager.call('/employees?scope=team&page=2&page_size=20');
 assert.equal(firstPage.total,21);
 assert.equal(firstPage.items.length,20);
 assert.deepEqual(secondPage.items.map(person=>person.id),[employee.id]);
 assert.deepEqual((await manager.call('/employees?scope=team&q='+encodeURIComponent(employee.email))).items.map(person=>person.id),[employee.id]);
 {
  const avatar=new FormData();
  avatar.append('file',new Blob([Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNgSPoPAAHHAWKAn5TOAAAAAElFTkSuQmCC','base64')],{type:'image/png'}),'portrait.png');
  const badAvatar=new FormData();
  badAvatar.append('file',new Blob(['<svg/>'],{type:'image/png'}),'portrait.png');
  const avatarPath='/employees/'+employee.id+'/avatar';
  await employee.call(avatarPath,undefined,204);
  await employee.call('/me/avatar',badAvatar,400,'PUT');
  await Promise.all([employee.call('/me/avatar',avatar,204,'PUT'),employee.call('/me/avatar',avatar,204,'PUT')]);
  assert.equal(Buffer.from(await manager.call(avatarPath)).subarray(0,8).toString('hex'),'89504e470d0a1a0a');
  await outsider.call(avatarPath,undefined,403);
 }
 const dev='/development',programContent=content('Программа '+suffix);
 const cmd=body=>({command_id:randomUUID(),...body});
 const createProgram=cmd({content:programContent});
 let program=await manager.call(dev+'/programs',createProgram);
 assert.equal((await manager.call(dev+'/programs',createProgram)).id,program.id);
 assert((await manager.call('/talent/program-catalog?q='+encodeURIComponent(suffix))).some(p=>p.id===program.id));
 await employee.call(dev+'/programs',undefined,403);
 assert(!(await root.call(dev+'/programs')).some(p=>p.id===program.id),'HR read private archive');
 // Private upload and an immutable published version.
 const material=new FormData();material.append('file',new Blob(['Program material']),'manual.txt');
 const file=await manager.call(dev+'/programs/'+program.id+'/attachments',material,201);
 program.content.stages[0].tasks[0].attachments=[file.id];
 program=await manager.call(dev+'/programs/'+program.id+'/commands',cmd({action:'edit',expected_revision:program.version,content:program.content,reason:'Материал'}));
 const sourceVersion=program.version;
 const updated={...program.content,title:'Черновик '+suffix};
 program=await manager.call(dev+'/programs/'+program.id+'/commands',cmd({action:'edit',expected_revision:sourceVersion,content:updated}));
 program=await manager.call(dev+'/programs/'+program.id+'/commands',cmd({action:'publish',expected_revision:program.version,program_version:sourceVersion}));
 assert.equal(program.published_version,sourceVersion);
 assert.equal(program.content.title,updated.title);
 const make=cmd({employee_id:employee.id,program_id:program.id,program_version:sourceVersion,content:{start_date:day(-3),end_date:day(30)}});
 assert.equal((await outsider.call(dev+'/programs?q='+encodeURIComponent(suffix))).find(p=>p.id===program.id).content.title,programContent.title);
 assert.deepEqual((await outsider.call(dev+'/programs/'+program.id+'/versions')).map(v=>v.version),[sourceVersion]);
 assert.equal(await outsider.call(dev+'/programs/'+program.id+'/attachments/'+file.id),'Program material');
 await employee.call(dev+'/plans',make,403);
 let plan=await manager.call(dev+'/plans',make,201);
 const replay=await manager.call(dev+'/plans',make);assert.equal(replay.id,plan.id);
 assert.notEqual(plan.content.stages[0].id,program.content.stages[0].id);
 assert.notEqual(plan.content.stages[0].tasks[0].id,program.content.stages[0].tasks[0].id);
 assert.notEqual(plan.content.stages[0].tasks[0].attachments[0],file.id);
 await employee.call(dev+'/plans/'+plan.id,undefined,403);
 await outsider.call(dev+'/plans/'+plan.id,undefined,403);
 assert(!(await employee.call(dev+'/plans')).items.some(p=>p.id===plan.id));
 await root.call(dev+'/plans',cmd({employee_id:employee.id,content:content('HR prohibited')}),403);
 const path=dev+'/plans/'+plan.id;
 async function action(actor,action,extra={},expected=200){
  const response=await actor.call(path+'/commands',cmd({action,expected_revision:plan.revision,...extra}),expected);
  if(expected===200)plan=response;
  return response;
 }
 await action(manager,'share',{shared:true});
 await employee.call(path);
 await action(employee,'proposal',{body:'Предлагаю практику'});
 await action(employee,'assign',{},403);
 await action(manager,'assign');
 await action(employee,'proposal',{body:'Предложение после назначения'});
 assert((await manager.call(path)).comments.some(comment=>comment.kind==='proposal' && comment.body==='Предложение после назначения'));
 program.content.title='Новая версия '+suffix;
 program=await manager.call(dev+'/programs/'+program.id+'/commands',cmd({action:'edit',expected_revision:program.version,content:program.content}));
 program=await manager.call(dev+'/programs/'+program.id+'/commands',cmd({action:'unpublish',expected_revision:program.version}));
 assert.equal((await manager.call(path)).plan.content.title,programContent.title);
 const first=plan.content.stages[0].tasks[0].id,second=plan.content.stages[0].tasks[1].id;
 const evidence=new FormData();evidence.append('file',new Blob(['Result evidence']),'result.txt');
 const evidenceFile=await employee.call(path+'/attachments',evidence,201);
 await action(employee,'submit',{task_id:first,body:'Готово',attachments:[evidenceFile.id]});
 assert.equal(plan.progress,25);
 const firstResult=(await manager.call(path)).results.find(result=>result.task_id===first);
 assert.deepEqual(firstResult.attachments,[evidenceFile.id]);
 assert.equal(await manager.call(path+'/attachments/'+evidenceFile.id),'Result evidence');
 await outsider.call(path+'/attachments/'+evidenceFile.id,undefined,403);
 await action(employee,'submit',{task_id:second,body:'Практика'});
 assert.equal(plan.progress,25);assert((await manager.call(path)).results.every(result=>Array.isArray(result.attachments)));
 await action(employee,'review',{task_id:second,result_id:plan.content.stages[0].tasks[1].result_id,approve:true},403);
 const staleResult=plan.content.stages[0].tasks[1].result_id;
 await action(manager,'review',{task_id:second,result_id:staleResult,approve:false,body:'Дополнить'});
 await action(employee,'submit',{task_id:second,body:'Дополнено'});
 await action(manager,'review',{task_id:second,result_id:staleResult,approve:true},409);
 await action(manager,'review',{task_id:second,result_id:plan.content.stages[0].tasks[1].result_id,approve:true,body:'Подтверждено'});
 assert.equal(plan.progress,100);assert.equal(plan.status,'active');
 const changed=structuredClone(plan.content);changed.stages[0].tasks[0].requires_review=true;
 await action(manager,'edit',{content:changed,reason:'Недопустимая замена'},400);
 // Same expected revision, two competing edits, exactly one accepted.
 const edit=async text=>{
  const body=cmd({action:'edit',expected_revision:plan.revision,content:{...plan.content,goals:text},reason:'Уточнение'});
  const response=await fetch(origin+'/api/v1'+path+'/commands',{method:'POST',headers:{Origin:origin,'Content-Type':'application/json',Authorization:'Bearer '+manager.token},body:JSON.stringify(body)});
  return {status:response.status,data:await response.json()};
 };
 const race=await Promise.all([edit('Первый'),edit('Второй')]);
 assert.deepEqual(race.map(r=>r.status).sort(),[200,409]);plan=race.find(r=>r.status===200).data;
 assert.equal(plan.content.stages[0].tasks[0].status,'completed');
 const rescheduled=structuredClone(plan.content);
 const updatedDeadline=day(9);
 rescheduled.stages[0].tasks[0].deadline=updatedDeadline;
 await action(manager,'edit',{content:rescheduled},400);
 await action(manager,'edit',{content:rescheduled,reason:'Перенос срока'});
 assert.equal(plan.content.stages[0].tasks[0].deadline,updatedDeadline);
 assert.equal(plan.progress,100);
 const removed=structuredClone(plan.content);removed.stages[0].tasks=[];
 await action(manager,'edit',{content:removed,reason:'Убраны задания'});
 assert.equal(plan.progress,null);
 const history=await manager.call(path+'/history');
 assert(history.some(rev=>rev.snapshot.content.stages[0].tasks.some(t=>t.result_id===staleResult)));
 const attachment=plan.source_program_id && (await manager.call(path)).attachments[0];
 assert.equal(await employee.call(path+'/attachments/'+attachment.id),'Program material');
 await outsider.call(path+'/attachments/'+attachment.id,undefined,403);
 await action(manager,'complete');assert.equal(plan.status,'completed');
 await action(employee,'comment',{body:'Поздний комментарий'},409);
 // Scratch, invalid weight and explicit cancellation.
 const bad=content('Bad');bad.stages[0].tasks[0].weight=0;
 await manager.call(dev+'/plans',cmd({employee_id:employee.id,content:bad}),400);
 bad.stages[0].tasks[0].weight=1.5;
 await manager.call(dev+'/plans',cmd({employee_id:employee.id,content:bad}),400);
 const scratch=await manager.call(dev+'/plans',cmd({employee_id:employee.id,content:content('С нуля '+suffix)}),201);
 await manager.call(dev+'/plans/'+scratch.id+'/commands',cmd({action:'cancel',expected_revision:scratch.revision,reason:'Отмена'}));
 // Basis from model 4.1, including the goal period.
 const {id:group}=await root.call('/talent/groups',{name:'Stage5 '+suffix},201);
 const {id:competency}=await root.call('/talent/competencies',{group_id:group,name:'Компетенция '+suffix,levels:['Начальный','Самостоятельный','Эксперт']},201);
 const current=await root.call('/talent/position-profiles',{name:'Текущий '+suffix,requirements:[{competency_id:competency,level:2}]},201);
 const goal=await root.call('/talent/position-profiles',{name:'Цель '+suffix,requirements:[{competency_id:competency,level:3}]},201);
 await root.call('/talent/transitions/'+current.profile_id+'/'+goal.profile_id,{description:'Развитие'},204,'PUT');
 const personRecord=await root.call('/employees/'+employee.id);
 await root.call('/employees/'+employee.id,{...personRecord.profile,position_profile_id:current.profile_id},200,'PUT');
 const employeeAgain=await login(employee.email,employee.password);
 for(let i=0;i<50;i++){
  try{await employeeAgain.call('/talent/people/'+employee.id);break}catch{await wait(1000)}
 }
 await employeeAgain.call('/talent/people/'+employee.id+'/career-goal',{profile_id:goal.profile_id,version:goal.version,revision:0},204,'PUT');
 const based=await manager.call(dev+'/plans',cmd({employee_id:employee.id,content:content('Основание '+suffix),use_talent_basis:true}),201);
 assert.equal(based.basis.current.profile_id,current.profile_id);
 assert.equal(based.basis.career_goal.profile_id,goal.profile_id);assert(based.basis.career_goal.id);
 assert.equal(based.basis.current.gap[0].status,'not_assessed');
 await manager.call('/talent/people/'+employee.id+'/assessments',{
  profile_id:current.profile_id,version:current.version,mode:'final',level:1,competency_id:competency,
  request_id:randomUUID(),basis:'Оценка после формирования плана',
 },201);
 assert.equal((await manager.call(dev+'/plans/'+based.id)).plan.basis.current.gap[0].final,null);
 await root.call('/talent/position-profiles/'+current.profile_id+'/versions',{base_version:1,requirements:[{competency_id:competency,level:3}]},201);
 assert.equal((await manager.call(dev+'/plans/'+based.id)).plan.basis.current.version,1);
 const alternate=await root.call('/talent/position-profiles',{name:'Другая цель '+suffix,requirements:[{competency_id:competency,level:3}]},201);
 await root.call('/talent/transitions/'+current.profile_id+'/'+alternate.profile_id,{description:'Другая цель'},204,'PUT');
 await employeeAgain.call('/talent/people/'+employee.id+'/career-goal',{profile_id:alternate.profile_id,version:1,revision:1},204,'PUT');
 assert.equal((await manager.call(dev+'/plans/'+based.id)).plan.basis.career_goal.id,based.basis.career_goal.id);
 const programPath=dev+'/programs/'+program.id;
 const managerRecord=await root.call('/employees/'+manager.id);
 const changeManagerRoles=async (roles, hr_department_id=null)=>{
  const {profile}=await root.call('/employees/'+manager.id);
  await root.call('/employees/'+manager.id,{...profile,roles,hr_department_id},200,'PUT');
  await manager.call(programPath+'/commands',cmd({action:'archive',expected_revision:program.version}),401);
  Object.assign(manager,await login(manager.email,manager.password));
 };
 const department=await root.call('/departments',{name:'Scoped '+suffix},201);
 const privateProgram=await manager.call(dev+'/programs',cmd({content:programContent}));
 const publish=cmd({action:'publish',expected_revision:program.version});
 await changeManagerRoles(['employee']);
 for(const action of ['publish','unpublish','archive','edit']){
  await manager.call(programPath+'/commands',cmd({action,expected_revision:program.version,content:program.content}),403);
 }
 await manager.call(programPath+'/versions',undefined,403);
 await manager.call(programPath+'/attachments',undefined,403);
 await manager.call(programPath+'/attachments/'+file.id,undefined,403);
 await manager.call(programPath+'/attachments',material,403);
 await changeManagerRoles(['employee','hr_admin'],department.id);
 await manager.call(programPath+'/commands',publish,403);
 await changeManagerRoles(['employee','hr_admin']);
 assert(!(await manager.call(dev+'/programs')).some(p=>p.id===privateProgram.id));
 await manager.call(dev+'/programs/'+privateProgram.id+'/versions',undefined,404);
 await manager.call(programPath+'/commands',publish,403);
 await changeManagerRoles(['employee','manager','hr_admin']);
 program=await manager.call(programPath+'/commands',publish);
 const unpublish=cmd({action:'unpublish',expected_revision:program.version});
 const archive=cmd({action:'archive',expected_revision:program.version});
 const transitionResults=await Promise.allSettled([
  manager.call(programPath+'/commands',unpublish).catch(()=>manager.call(programPath+'/commands',unpublish,409)),
  manager.call(programPath+'/commands',archive).catch(()=>manager.call(programPath+'/commands',archive,409)),
 ]);
 assert(transitionResults.every(result=>result.status==='fulfilled'));
 assert.equal(transitionResults.filter(result=>result.value.code==='VERSION_CONFLICT').length,1);
 program=transitionResults.find(result=>result.value.id===program.id).value;
 await changeManagerRoles(['employee']);
 await manager.call(programPath+'/commands',publish,403);
 await changeManagerRoles(managerRecord.profile.roles,managerRecord.profile.hr_department_id);
 if(!program.archived) program=await manager.call(programPath+'/commands',cmd({action:'archive',expected_revision:program.version}));
 assert.equal(await employeeAgain.call(path+'/attachments/'+attachment.id),'Program material');

 // Saved credentials are test-only and never printed.
 await writeFile(fixtureFile,JSON.stringify({origin,mailpit,manager:{id:manager.id,email:manager.email,password:manager.password},employee:{id:employee.id,email:employee.email,password:employee.password},plan:based.id}),{mode:0o600});
 const reassigned=await root.call('/employees/'+employee.id);
 await root.call('/employees/'+employee.id,{...reassigned.profile,manager_id:outsider.id},200,'PUT');
 await manager.call(path,undefined,403);
 await manager.call(path+'/history',undefined,403);
 await manager.call(path+'/attachments/'+attachment.id,undefined,403);
 await manager.call('/employees/'+employee.id+'/avatar',undefined,403);
 console.log('Stage 5 API: versions, copies, review, history, concurrency, attachments, access and Talent basis passed');
}
run().catch(error=>{console.error(error.message);process.exit(1)});
