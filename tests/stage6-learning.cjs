const assert=require('node:assert/strict');
const {readFile}=require('node:fs/promises');
const {randomUUID}=require('node:crypto');
const {setTimeout:wait}=require('node:timers/promises');

async function run() {
  const fixture=JSON.parse(await readFile(process.env.STAGE6_FIXTURE || '/tmp/idp-stage6-fixture.json','utf8'));
  assert(fixture.lms_plan && fixture.source);
  const login=async account=>{
    for(let attempt=0;attempt<2;attempt++){
      const response=await fetch(fixture.origin+'/api/v1/auth/login',{method:'POST',headers:{Origin:fixture.origin,'Content-Type':'application/json'},body:JSON.stringify(account)});
      if(response.status===429 && attempt===0){await response.text();await wait(61000);continue;}
      assert.equal(response.status,200);
      return (await response.json()).access_token;
    }
  };
  const token=await login({email:fixture.manager.email,password:fixture.manager.password});
  const call=async(path,body)=>{
    const res=await fetch(fixture.origin+'/api/v1'+path,{method:body?'POST':'GET',
      headers:{Authorization:'Bearer '+token, Origin:fixture.origin,'Content-Type':'application/json'},body:body&&JSON.stringify(body)});
    const data=await res.json();
    assert.equal(res.status,200,data.code);
    return data;
  };
  const path='/development/plans/'+fixture.lms_plan;
  let plan;
  for(let retry=0;retry<60;retry++){
    plan=(await call(path)).plan;
    if(plan.content.stages[0].tasks[0].status==='completed') break;
    await wait(500);
  }
  const [first,review,old]=plan.content.stages[0].tasks;
  assert.equal(first.status,'completed');
  assert.equal(review.status,'on_review');
  assert.equal(old.status,'not_started');
  assert.equal(plan.progress,33.33);
  const reviewed=await call(path+'/commands',{command_id:randomUUID(),action:'review',expected_revision:plan.revision,
    task_id:review.id,result_id:review.result_id,approve:true});
  assert.equal(reviewed.progress,66.66);
  const person='/talent/people/'+fixture.employee.id;
  const records=await call(person+'/learning-results');
  assert(records.some(row=>row.source_id===fixture.source&&row.score===88));
  const profile=await call(person);
  for(const competency of fixture.competencies) assert.equal(profile.current.gap.find(row=>row.competency_id===competency).final,2);
  console.log('Stage 6 LMS: HTTPS results reached Development, review and old-result protection passed, competencies unchanged');
}
run().catch(error=>{console.error(error);process.exitCode=1;});
