const assert = require('node:assert/strict');
const { randomUUID } = require('node:crypto');
const { writeFile } = require('node:fs/promises');
const { spawnSync } = require('node:child_process');
const { setup, until, isolated } = require('./stage8-analytics.cjs');

async function run() {
  const { fixture,login } = await setup();
  let manager=await login(fixture.manager);
  const hr=await login(fixture.hr),staff=await login(fixture.participant),outsider=await login(fixture.outsider);
  const root='/analytics/reports';
  const filters={employee_id:fixture.participant.id};
  const xlsx={ command_id:randomUUID(),format:'xlsx',filters },pdf={ command_id:randomUUID(),format:'pdf',filters };
  const create = body => manager(root,{body,status:202});
  assert.equal((await create(xlsx)).job_id,xlsx.command_id);
  assert.equal((await create(xlsx)).job_id,xlsx.command_id);
  await manager(root,{body:{...xlsx,format:'pdf'},status:409});
  assert.equal((await create(pdf)).job_id,pdf.command_id);
  await staff(root,{body:{...pdf,command_id:randomUUID()},status:403});
  await outsider(root,{body:{...pdf,command_id:randomUUID()},status:403});
  await hr(root+'/'+xlsx.command_id,{status:404});
  for (const job of [xlsx,pdf]) {
    const path=root+'/'+job.command_id;
    const state=await until(()=>manager(path), j=>j.state==='succeeded'||j.state==='failed','Report generation');
    assert.equal(state.state,'succeeded',state.error_code||'');
    assert(state.updated_at&&state.expires_at);
    const {data,headers}=await manager(path+'/file',{binary:true});
    assert.match(headers.get('content-disposition'),/attachment/);
    assert.match(headers.get('cache-control'),/no-store/);
    if (job.format==='xlsx') {
      assert.equal(headers.get('content-type'),'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet');
      const workbook = spawnSync('python3',['-c',`
import io, sys, zipfile, xml.etree.ElementTree as xml
workbook=zipfile.ZipFile(io.BytesIO(sys.stdin.buffer.read()))
names=[s.attrib['name'] for s in xml.fromstring(workbook.read('xl/workbook.xml')).findall('.//{*}sheet')]
assert names == ['Сводка','Сотрудники','История'], names
text=workbook.read('xl/sharedStrings.xml').decode()
assert 'Аналитика развития' in text and 'Актуализация проекции' in text
assert not any(b'<f>' in workbook.read(n) for n in workbook.namelist() if n.startswith('xl/worksheets/sheet'))
`],{input:data,encoding:'utf8'});
      assert.equal(workbook.status,0,workbook.stderr);
    } else {
      assert.equal(headers.get('content-type'),'application/pdf');
      assert(data.subarray(0,5).equals(Buffer.from('%PDF-')));
      assert(data.includes(Buffer.from('/FontFile2')) && data.includes(Buffer.from('/ToUnicode')));
      if(process.env.STAGE8_PDF_ARTIFACT) await writeFile(process.env.STAGE8_PDF_ARTIFACT,data,{mode:0o600});
    }
  }
  const person='/employees/'+fixture.participant.id;
  const original=(await hr(person)).profile;
  try {
    await hr(person,{method:'PUT',body:{...original,manager_id:fixture.outsider.id}});
    await manager(root+'/'+xlsx.command_id+'/file',{status:403});
    await manager(root+'/'+pdf.command_id+'/file',{status:403});
    await outsider(root+'/'+pdf.command_id+'/file',{status:404});
  } finally {
    const latest=(await hr(person)).profile;
    await hr(person,{method:'PUT',body:{...latest,manager_id:fixture.manager.id}});
  }
  const supervisor='/employees/'+fixture.manager.id;
  const managerProfile=(await hr(supervisor)).profile;
  try {
    await hr(supervisor,{method:'PUT',body:{...managerProfile,roles:['employee']}});
    const ordinary=await login(fixture.manager);
    await ordinary(root+'/'+xlsx.command_id+'/file',{status:403});
  } finally {
    const latest=(await hr(supervisor)).profile;
    await hr(supervisor,{method:'PUT',body:{...latest,roles:managerProfile.roles}});
    manager=await login(fixture.manager);
  }
  if(process.env.STAGE8_COMPOSE_ENV) {
    const sql = query => isolated(fixture,'exec','-T','analytics-db','sh','-c',
      'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v ON_ERROR_STOP=1 -Atc "$1"','psql',query).trim();
    const lease=await create({...xlsx,command_id:randomUUID()});
    assert.match(lease.job_id,/^[a-f0-9-]{36}$/);
    isolated(fixture,'stop','analytics');
    try {
      sql("UPDATE report_jobs SET state='running',object_key=NULL,finished_at=NULL,expires_at=NULL,attempts=1,lease_id=gen_random_uuid(),lease_until=clock_timestamp()-interval '1 second' WHERE id='"+lease.job_id+"'");
    } finally {isolated(fixture,'start','analytics');}
    await until(async()=>{
      try{return await manager(root+'/'+lease.job_id);}catch(error){if(!error.message.includes('UNAVAILABLE'))throw error;return null;}
    },job=>job?.state==='succeeded','Expired worker lease reclaimed');
    const attempts=Number(sql("SELECT attempts FROM report_jobs WHERE id='"+lease.job_id+"'"));
    assert(attempts>=2&&attempts<=4,'Recovered expired lease within retry budget');
    sql("UPDATE report_jobs SET expires_at=clock_timestamp()-interval '1 second' WHERE id='"+lease.job_id+"'");
    await manager(root+'/'+lease.job_id+'/file',{status:404});
    isolated(fixture,'restart','analytics');
    await until(async()=>{
      try{return await manager(root+'/'+lease.job_id);}catch(error){if(!error.message.includes('UNAVAILABLE'))throw error;return null;}
    },job=>job?.error_code==='EXPIRED','Removal of expired object at worker startup');
  }
  console.log('Reports: asynchronous jobs, XLSX and PDF, explicit MIME, idempotence and access revocation'+
    (process.env.STAGE8_COMPOSE_ENV?', restart recovery and retention cleanup':'')+' passed');
}
run().catch(error=>{console.error(error);process.exitCode=1;});
