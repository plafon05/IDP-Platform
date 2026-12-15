import json, subprocess, uuid, collections, os
from pathlib import Path
base=['docker','compose','--env-file','.env.bootstrap','-f','docker-compose.yml','-p','idp-bootstrap']
def run(*args):
 r=subprocess.run(base+list(args),text=True,capture_output=True)
 if r.returncode: raise RuntimeError('Read-only audit command failed: '+r.stderr[-400:])
 return r.stdout
endpoint=subprocess.run(['docker','context','inspect','--format','{{.Endpoints.docker.Host}}'],capture_output=True,text=True,check=True).stdout.strip()
if not endpoint.startswith('unix://') or (os.environ.get('DOCKER_HOST') and not os.environ['DOCKER_HOST'].startswith('unix://')):
 raise RuntimeError('This diagnostic is restricted to the local Docker stack')
raw=run('run','--rm','-T','--no-deps','--entrypoint','/bin/bash','kafka-init','-ec', '''
umask 077
config=$(mktemp)
trap 'rm -f "$config"' EXIT
cat >"$config" <<EOF
security.protocol=SASL_PLAINTEXT
sasl.mechanism=PLAIN
sasl.jaas.config=org.apache.kafka.common.security.plain.PlainLoginModule required username="admin" password="$KAFKA_ADMIN_PASSWORD";
EOF
/opt/kafka/bin/kafka-console-consumer.sh --bootstrap-server kafka:9092 --consumer.config "$config" --topic employee.events.v1 --consumer-property enable.auto.commit=false --from-beginning --timeout-ms 10000 --property print.partition=true --property print.offset=true --property print.key=true
''')
reasons=collections.Counter(); valid=0; types=collections.Counter(); badmeta=[]; accepted=[]
def isuuid(x):
 try: return str(uuid.UUID(x))==x.lower()
 except: return False
for line in raw.splitlines():
 parts=line.split('\t',3)
 if len(parts)!=4: continue
 partition,offset,key,value=parts
 try: e=json.loads(value)
 except: reasons['invalid JSON']+=1;continue
 invalid=[]
 for field in ['event_id','aggregate_id','correlation_id']:
  if not isuuid(e.get(field)): invalid.append(field+' not UUID')
 if e.get('aggregate_id')!=key: invalid.append('key != aggregate_id')
 if e.get('schema_version')!=1: invalid.append('schema_version != 1')
 if not isinstance(e.get('aggregate_version'),int) or e.get('aggregate_version',0)<1: invalid.append('invalid aggregate_version')
 p=e.get('payload',{})
 typ=e.get('event_type','');types[typ]+=1
 if typ in ['employee.hired.v1','employee.updated.v1','employee.deactivated.v1']:
  for field in ['employee_id','hire_id']:
   if not isuuid(p.get(field)):invalid.append('payload.'+field+' not UUID')
  if p.get('employee_id')!=e.get('aggregate_id'):invalid.append('payload aggregate mismatch')
  if p.get('auth_revision')!=e.get('aggregate_version'):invalid.append('payload revision mismatch')
  if not isinstance(p.get('active'),bool):invalid.append('payload.active missing')
  if not isinstance(p.get('position'),str):invalid.append('payload.position missing')
 if invalid:
  reasons.update(invalid);badmeta.append({'partition':partition,'offset':offset,'type':typ,'violations':invalid})
 else:
  valid+=1;accepted.append((key,value,e["event_id"]))
print(json.dumps({'topic':'employee.events.v1','valid_envelopes':valid,'invalid_records':len(badmeta),'violations':dict(reasons),'types':dict(types),'invalid_metadata':badmeta[:15]},ensure_ascii=False))
def sql(service,db,q): return json.loads(run('exec','-T',service,'psql','-U','postgres','-d',db,'-Atqc',q))
e=sql('employee-db','employee',"SELECT COALESCE(jsonb_agg(jsonb_build_object('employee_id',id,'hire_id',hire_id,'department_id',department_id,'manager_id',manager_id,'position',position,'position_id',position_id,'profile_id',position_profile_id,'active',(active AND hris_employed),'revision',revision)),'[]') FROM employees")
t=sql('talent-db','talent',"SELECT COALESCE(jsonb_agg(jsonb_build_object('employee_id',employee_id,'hire_id',hire_id,'department_id',department_id,'manager_id',manager_id,'position',position,'position_id',position_id,'profile_id',profile_id,'active',active,'revision',revision)),'[]') FROM employee_projection")
ed=sql('employee-db','employee',"SELECT COALESCE(jsonb_agg(jsonb_build_object('department_id',id,'name',name,'revision',revision,'parent_id',parent_id)),'[]') FROM departments")
td=sql('talent-db','talent',"SELECT COALESCE(jsonb_agg(jsonb_build_object('department_id',department_id,'name',name,'revision',revision,'parent_id',parent_id)),'[]') FROM department_projection")
for label,source,projection,key in [('personnel',e,t,'employee_id'),('departments',ed,td,'department_id')]:
 index={x[key]:x for x in projection}; mismatches=sum(index.get(x[key])!=x for x in source)
 print(json.dumps({'projection':label,'source_rows':len(source),'projection_rows':len(projection),'missing_or_different':mismatches,'extra_rows':sum(x[key] not in {s[key] for s in source} for x in projection)}))
 assert not mismatches
accepted=list({event[2]:event for event in accepted}.values())
ids=",".join("'"+str(uuid.UUID(e[2]))+"'" for e in accepted)
processed=sql('talent-db','talent',"SELECT COALESCE(jsonb_agg(event_id),'[]') FROM processed_events WHERE event_id IN ("+ids+")") if ids else []
missing=[e for e in accepted if e[2] not in processed]
print(json.dumps({'valid_original_events':len(accepted),'acknowledged_in_talent':len(processed),'not_acknowledged':len(missing)}))
assert not missing, "Some valid Kafka events are absent from Talent processed_events"
print('READ-ONLY audit complete; no offset, topic or business data modified')
