const assert=require('node:assert/strict');
const SwaggerParser=require('@apidevtools/swagger-parser');
const Ajv=require('ajv/dist/2020');
const addFormats=require('ajv-formats');
const fs=require('node:fs');
const {randomUUID}=require('node:crypto');

async function run() {
  const openapi=fs.readdirSync('contracts/openapi').filter(file=>/\.(json|ya?ml)$/.test(file));
  for(const file of openapi) await SwaggerParser.validate('contracts/openapi/'+file);
  const ajv=new Ajv({strict:false,allErrors:true});
  addFormats(ajv);
  const read=name=>JSON.parse(fs.readFileSync('contracts/events/'+name));
  const events=fs.readdirSync('contracts/events').filter(file=>file.endsWith('.schema.json'));
  for(const file of events) ajv.addSchema(read(file),file);
  for(const file of events) assert(ajv.getSchema(file),file);
  const dev=ajv.getSchema('development.events.v1.schema.json');
  const talent=ajv.getSchema('talent.events.v1.schema.json');
  const date=new Date().toISOString();
  const data={assignment_id:randomUUID(),employee_id:randomUUID(),assigned_by:randomUUID(),test_version_id:randomUUID(),
    deadline:date,duration:600,task_revision:1,plan_id:randomUUID(),task_id:randomUUID()};
  function envelope(event_type,aggregate_id,payload) {
    return {event_type,aggregate_id,payload,event_id:randomUUID(),aggregate_version:1,schema_version:1,
      occurred_at:date,correlation_id:randomUUID(),causation_id:null};
  }
  function test(validate,value,expected=true) {
    assert.equal(validate(value),expected,JSON.stringify(validate.errors));
  }
  for(const label of ['requested','updated','cancelled']) test(dev,envelope('development.test_assignment_'+label+'.v1',data.assignment_id,data));
  test(dev,envelope('development.test_assignment_requested.v1',data.assignment_id,{...data,duration:0}),false);
  test(talent,envelope('talent.test_assignment_created.v1',data.assignment_id,{...data,cancelled:false}));
  const result={assignment_id:data.assignment_id,employee_id:data.employee_id,plan_id:data.plan_id,task_id:data.task_id,
    test_version_id:data.test_version_id,task_revision:1,result_id:randomUUID(),completed:true,score:null,finalized_at:date};
  test(talent,envelope('talent.test_result_finalized.v1',data.assignment_id,result));
  test(talent,envelope('talent.test_result_finalized.v1',data.assignment_id,{...result,answers:['private']}),false);
  const hire={hire_id:randomUUID(),employee_id:data.employee_id};
  test(dev,envelope('development.adaptation_template_missing.v1',hire.hire_id,hire));
  test(dev,envelope('development.adaptation_template_missing.v1',hire.hire_id,{hire_id:hire.hire_id}),false);
  const checkpoint={plan_id:data.plan_id,checkpoint_id:randomUUID(),employee_id:data.employee_id,manager_id:null,reached_at:date};
  test(dev,envelope('development.checkpoint_reached.v1',checkpoint.checkpoint_id,checkpoint));
  const rule={rule_execution_id:randomUUID(),rule_id:randomUUID(),rule_revision:1,plan_id:checkpoint.plan_id,checkpoint_id:checkpoint.checkpoint_id,
    employee_id:checkpoint.employee_id,competency_id:randomUUID(),level:2,mode:'pending',configured_by:data.assigned_by,
    profile_id:randomUUID(),profile_version:1,evidence:{[data.task_id]:result.result_id},test_result_id:result.result_id};
  test(dev,envelope('development.competency_rule_triggered.v1',rule.rule_execution_id,rule));
  test(talent,envelope('talent.competency_level_pending.v2',data.employee_id,{
    employee_id:data.employee_id,author_id:data.assigned_by,competency_id:rule.competency_id,level:2,mode:'pending',record_id:'1',
    profile_id:rule.profile_id,profile_version:1,resolves_id:null,method:'plan_rule',assessed_at:date,rule_execution_id:rule.rule_execution_id,plan_id:data.plan_id,
  }));
  test(talent,envelope('talent.lms_result_updated.v1',data.employee_id,{
    source_id:'lms',course_id:'course',employee_id:data.employee_id,result_id:'result',completed:true,result_at:date,score:42,assignment_id:null,revision:1,
  }));
  console.log('Stage 6 OpenAPI and JSON Schema contracts passed');
}
run().catch(error=>{console.error(error);process.exitCode=1;});
