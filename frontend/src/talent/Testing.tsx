import { CalendarDateInput } from '../shared/ui/CalendarDateInput';
import { toOrganizationInstant, useDateTime, useOrganizationTimeZone } from '../shared/ui/dateTime';
import { useEffect, useState } from 'react';
import { Alert, Button, Card, Checkbox, Form, Input, InputNumber, Modal, Pagination, Radio, Select, Space, Table, Typography } from 'antd';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { catalogKey, catalogPath, required, type Catalog, type Request } from './api';
import { TalentError } from './Catalog';
import { testPath, useTestPicker, type Question, type TestVersion, type Page } from './testPicker';

type Assignment = {
  assignment_id: string; plan_id?: string; task_id?: string; title: string; instructions: string; deadline: string; duration: number;
  cancelled: boolean; started_at?: string; submitted_at?: string; finalized_at?: string; score?: number;
};
type Answer = { text?: string; choices?: number[] };
type Attempt = { id: string; started_at: string; submitted_at?: string; finalized_at?: string; score?: number };
type TestDetail = {
  assignment: Assignment; attempt: Attempt; form?: Question[];
  answers?: { question: number; answer: Answer; points: number | null }[];
};
type TestForm = Pick<TestVersion,'title'|'instructions'|'form'|'topics'|'profile_ids'|'competency_ids'|'difficulty'|'published'>;
type TestPreview = Pick<TestVersion,'title'|'instructions'|'form'>;
const difficulties = [{value:'easy',label:'Начальный'},{value:'medium',label:'Средний'},{value:'hard',label:'Продвинутый'}];

export function TestLibrary({ request, actor, manager, admin }: { request: Request; actor: string; manager: boolean; admin: boolean }) {
  const cache = useQueryClient();
  const [scope, setScope] = useState('library');
  const [search, setSearch] = useState('');
  const [edit, setEdit] = useState<TestVersion | 'new'>();
  const [versions, setVersions] = useState<string>();
  const [versionPage,setVersionPage] = useState(1);
  const [page,setPage] = useState(1);
  const [size,setSize] = useState(20);
  const [filters,setFilters] = useState<Record<string,string>>({});
  const [preview,setPreview] = useState<{id:string;version:string}|TestPreview>();
  const [form] = Form.useForm<TestForm>();
  const query = new URLSearchParams({scope,q:search,page:String(page),page_size:String(size),...filters});
  const library = useQuery({queryKey:['tests',scope,query.toString()],queryFn:()=>request<Page<TestVersion>>(testPath+'?'+query)});
  const history = useQuery({queryKey:['tests','versions',versions,versionPage],enabled:!!versions,
    queryFn:()=>request<Page<TestVersion>>(testPath+'/'+versions+'/versions?page='+versionPage)});
  const previewData = useQuery({queryKey:['tests','preview',preview],enabled:!!preview && 'id' in preview,
    queryFn:()=>{const selected=preview as {id:string;version:string};return request<TestPreview>(testPath+'/'+selected.id+'/versions/'+selected.version+'/preview');}});
  const previewForm = preview && ('id' in preview ? previewData.data : preview);
  const catalog = useQuery({queryKey:catalogKey,queryFn:()=>request<Catalog>(catalogPath)});
  const save = useMutation({
    mutationFn: ({ id, values }: { id?:string;values:Partial<TestForm> & {published:boolean;expected_revision:number} }) =>
      request<Pick<TestVersion,'id'|'published'|'revision'>>(testPath+(id?'/'+id:''),values,id?'PUT':'POST'),
    onSuccess: async (result,{values})=>{
      setEdit(undefined);
      if(!values.form) {
        await cache.cancelQueries({queryKey:['tests']});
        cache.setQueriesData<Page<TestVersion>>({queryKey:['tests','archive']},data=>data && ({...data,items:data.items.map(row=>row.id===result.id && row.revision<result.revision?{...row,...result}:row)}));
        if(!result.published) {
          cache.setQueriesData<Page<TestVersion>>({queryKey:['tests','library']},data=>data && ({...data,items:data.items.filter(row=>row.id!==result.id || row.revision>=result.revision)}));
        }
      }
      await cache.invalidateQueries({queryKey:['tests']});
    },
  });
  const filter=(key:string,value?:string)=>{setFilters(previous=>({...previous,[key]:value || ''}));setPage(1);};
  const open = (value: TestVersion | 'new') => {
    save.reset();
    setEdit(value);
    form.resetFields();
    form.setFieldsValue(value === 'new' ? { title: '', form: [], published: false } : {...value,difficulty:value.difficulty || undefined});
  };
  return <Card title="Проверочные тесты" extra={manager && <Button type="primary" onClick={() => open('new')}>Создать тест</Button>}>
    <Space wrap><Select aria-label="Раздел" value={scope} onChange={value=>{setScope(value);setPage(1);}}
      options={[{value:'library',label:'Общая библиотека'},...(manager?[{value:'archive',label:'Личный архив'}]:[])]} />
      <Input.Search aria-label="Найти тест" placeholder="Название теста" onSearch={value=>{setSearch(value);setPage(1);}} allowClear />
      <Input.Search aria-label="Тема" placeholder="Тема" onSearch={value=>filter('topic',value)} allowClear />
      <Input.Search aria-label="Автор" placeholder="Имя автора или ID" onSearch={value=>filter('author',value)} allowClear />
      <Select aria-label="Компетенция" placeholder="Компетенция" allowClear showSearch optionFilterProp="label" onChange={value=>filter('competency_id',value)}
        options={catalog.data?.competencies.map(c=>({value:c.id,label:c.name}))} style={{minWidth:150}}/>
      <Select aria-label="Профиль должности" placeholder="Профиль должности" allowClear showSearch optionFilterProp="label" onChange={value=>filter('profile_id',value)}
        options={catalog.data?.profiles.map(p=>({value:p.id,label:p.name}))} style={{minWidth:170}} />
      <Select aria-label="Сложность" placeholder="Сложность" allowClear onChange={value=>filter('difficulty',value)} options={difficulties} style={{minWidth:130}} />
    </Space>
    <TalentError error={library.error || catalog.error || save.error} />
    <Table<TestVersion> rowKey="test_version_id" loading={library.isFetching} dataSource={library.data?.items} locale={{emptyText:'Тестов нет'}}
      pagination={{current:page,pageSize:size,total:library.data?.total,pageSizeOptions:[20,50,100],showSizeChanger:true,
        onChange:(next,newSize)=>{setPage(newSize===size?next:1);setSize(newSize);}}} columns={[
      { title:'Название',dataIndex:'title' }, { title:'Версия',dataIndex:'version' },
      { title:'Автор',render:(_,row)=>row.author_name || row.owner_id },
      { title:'Темы',render:(_,row)=>row.topics.join(', ') },
      { title:'Действия',render:(_,row) => {
        const publicationLabel = row.published ? 'Снять с публикации' : 'Опубликовать';
        return <Space wrap>
          <Button onClick={() => {setVersions(row.id);setVersionPage(1);}}>Версии и вопросы</Button>
          <Button onClick={()=>setPreview({id:row.id,version:row.test_version_id})}>Предпросмотр</Button>
          {manager && row.owner_id === actor && <Button onClick={() => open(row)}>Создать новую версию</Button>}
          {(manager && row.owner_id === actor || admin && row.published) && <Button
            aria-label={publicationLabel} aria-busy={save.isPending} loading={save.isPending}
            onClick={() => save.mutate({id:row.id,values:{expected_revision:row.revision,published:!row.published}})}>
            {publicationLabel}
          </Button>}
        </Space>;
      } },
    ]} />
    <Modal open={!!versions} title="Версии теста" footer={null} onCancel={() => setVersions(undefined)}>
      <TalentError error={history.error} />
      {history.isFetching ? <Typography.Text>Загрузка версий…</Typography.Text> : history.data?.items.map(v => <Card key={v.test_version_id} size="small" title={v.title + ' · версия ' + v.version}>
        <Button onClick={()=>setPreview({id:v.id,version:v.test_version_id})}>Предпросмотр</Button>
        {v.form.map((q,i) => <p key={i}>{q.section && q.section + ' · '}{q.prompt}{q.correct?.length ? ' · ' + q.correct.map(index => q.options?.[index]).join(', ') : ''}</p>)}
      </Card>)}
      <Pagination current={versionPage} pageSize={20} total={history.data?.total || 0} showSizeChanger={false} hideOnSinglePage onChange={setVersionPage} />
    </Modal>
    <Modal open={!!edit} title={edit === 'new' ? 'Новый тест' : 'Новая версия теста'} footer={null} width={850} onCancel={() => setEdit(undefined)}>
      <TalentError error={save.error || catalog.error} />
      <Form form={form} layout="vertical" onFinish={(values: TestForm) => {
        const questions = (values.form || []).map(q => ({ ...q, options: q.kind === 'open' ? undefined : q.options, correct: q.kind === 'open' || !q.points ? undefined : q.correct }));
        save.mutate({ id:edit && edit !== 'new' ? edit.id : undefined, values:{ ...values, form:questions, expected_revision:edit && edit !== 'new' ? edit.revision : 0 } });
      }}>
        <Form.Item name="title" label="Название — Обязательное поле" rules={required}><Input maxLength={200} /></Form.Item>
        <Form.Item name="instructions" label="Инструкции сотруднику"><Input.TextArea maxLength={10000} rows={3}/></Form.Item>
        <Form.Item name="topics" label="Темы"><Select mode="tags" maxCount={20} placeholder="Введите тему и нажмите Enter"/></Form.Item>
        <div className="form-grid">
          <Form.Item name="competency_ids" label="Компетенции теста"><Select mode="multiple" optionFilterProp="label" options={catalog.data?.competencies.map(c=>({value:c.id,label:c.name}))}/></Form.Item>
          <Form.Item name="profile_ids" label="Профили должностей"><Select mode="multiple" optionFilterProp="label" options={catalog.data?.profiles.map(p=>({value:p.id,label:p.name}))}/></Form.Item>
          <Form.Item name="difficulty" label="Сложность"><Select allowClear options={difficulties}/></Form.Item>
        </div>
        <Form.List name="form" rules={[{validator:(_,questions: Question[] | undefined)=>questions?.length?Promise.resolve():Promise.reject(new Error('Добавьте хотя бы один вопрос'))}]}>{(fields, actions, meta) => <>
          {fields.map(field => <Card key={field.key} size="small" title="Вопрос" extra={<Space>
            <Button disabled={field.name===0} onClick={()=>actions.move(field.name,field.name-1)}>Выше</Button>
            <Button disabled={field.name===fields.length-1} onClick={()=>actions.move(field.name,field.name+1)}>Ниже</Button>
            <Button onClick={() => actions.remove(field.name)}>Удалить</Button>
          </Space>}>
            <Form.Item name={[field.name,'section']} label="Раздел"><Input maxLength={200}/></Form.Item>
            <Form.Item name={[field.name,'prompt']} label="Вопрос — Обязательное поле" rules={required}><Input.TextArea maxLength={2000}/></Form.Item>
            <Form.Item name={[field.name,'kind']} label="Тип — Обязательное поле" rules={required}><Select options={[{value:'single',label:'Один вариант'},{value:'multiple',label:'Несколько вариантов'},{value:'scale',label:'Шкала'},{value:'open',label:'Свободный ответ'}]}/></Form.Item>
            <Form.Item name={[field.name,'points']} label="Баллы за полный ответ" rules={required}><InputNumber min={0} max={1000} precision={0}/></Form.Item>
            <Form.Item name={[field.name,'required']} valuePropName="checked"><Checkbox>Обязательный вопрос</Checkbox></Form.Item>
            <Form.Item name={[field.name,'competency_ids']} label="Связанные компетенции"><Select mode="multiple" options={catalog.data?.competencies.map(c=>({value:c.id,label:c.name}))}/></Form.Item>
            <Form.Item noStyle shouldUpdate>{({getFieldValue}) => getFieldValue(['form',field.name,'kind']) !== 'open' && <>
              <Form.List name={[field.name,'options']}>{(options, optionActions) => <>
                {options.map((option,i) => <Space key={option.key} align="baseline"><Form.Item name={option.name} label={'Вариант ' + (i+1)} rules={required}><Input/></Form.Item>
                  <Button onClick={() => { optionActions.remove(option.name); form.setFieldValue(['form',field.name,'correct'],[]); }}>Убрать</Button></Space>)}
                <Button onClick={() => optionActions.add('')}>Добавить вариант</Button>
              </>}</Form.List>
              {getFieldValue(['form',field.name,'points']) > 0 && <Form.Item name={[field.name,'correct']} label="Правильные варианты — Обязательное поле" rules={required}>
                <Select mode="multiple" maxCount={getFieldValue(['form',field.name,'kind']) === 'multiple' ? undefined : 1}
                  options={((getFieldValue(['form',field.name,'options']) || []) as string[]).map((option,i)=>({value:i,label:option || 'Вариант '+(i+1)}))}/>
              </Form.Item>}
            </>}</Form.Item>
          </Card>)}
          <Form.ErrorList errors={meta.errors}/>
          <Button onClick={() => actions.add({kind:'single',required:true,points:1,options:['','']})}>Добавить вопрос</Button>
        </>}</Form.List>
        <Form.Item name="published" valuePropName="checked"><Checkbox>Опубликовать в общей библиотеке</Checkbox></Form.Item>
        <Space wrap><Button type="primary" htmlType="submit" loading={save.isPending}>Сохранить</Button>
          <Button onClick={()=>void form.validateFields().then(values=>setPreview({title:values.title,instructions:values.instructions,form:values.form.map(q=>({...q,correct:undefined,points:0,competency_ids:undefined}))}),()=>undefined)}>Предпросмотр</Button>
        </Space>
      </Form>
    </Modal>
    {preview && <Modal open title="Предпросмотр от лица сотрудника" width={720} footer={null} onCancel={()=>setPreview(undefined)}>
      <TalentError error={previewData.error}/>
      {previewForm ? <TestPreviewForm form={previewForm}/> : previewData.isFetching && <p>Загрузка формы…</p>}
    </Modal>}
  </Card>;
}

function TestPreviewForm({form}:{form:TestPreview}) {
  const [started,setStarted]=useState(false);
  const [submitted,setSubmitted]=useState(false);
  return <>
    <Typography.Title level={4}>{form.title}</Typography.Title>
    {form.instructions && <Typography.Paragraph style={{whiteSpace:'pre-wrap'}}>{form.instructions}</Typography.Paragraph>}
    {!started ? <Button type="primary" onClick={()=>{setStarted(true);setSubmitted(false);}}>Начать тест</Button>
      : submitted ? <Space direction="vertical"><Alert type="success" message="Предпросмотр завершён. Ответы не сохранены."/><Button onClick={()=>setStarted(false)}>Пройти заново</Button></Space>
      : <ParticipantForm form={form.form} submit={()=>setSubmitted(true)}/>}
  </>;
}

function ParticipantForm({form, submit, pending, deadline, disabled}:{
  form:Question[];submit:(answers:Answer[])=>void;pending?:boolean;deadline?:string;disabled?:boolean;
}) {
  return <Form layout="vertical" onFinish={(values:{answers?:(Answer & {choice?:number})[]})=>submit(form.map((_,i)=>{
    const input=values.answers?.[i];
    return input?.choice!==undefined?{choices:[input.choice]}:{text:input?.text,choices:input?.choices};
  }))}>
    {deadline && <p>Отправьте ответы до {deadline}</p>}
    {form.map((q,i)=><div key={i}>
      {q.section && q.section!==form[i-1]?.section && <Typography.Title level={5}>{q.section}</Typography.Title>}
      <Form.Item name={['answers',i,q.kind==='open'?'text':q.kind==='multiple'?'choices':'choice']}
        label={[q.prompt,q.required?'Обязательное поле':''].filter(Boolean).join(' · ')} rules={q.required?required:[]}>
        {q.kind==='open'?<Input.TextArea maxLength={10000}/>:q.kind==='multiple'?<Checkbox.Group options={q.options?.map((label,value)=>({label,value}))}/>:<Radio.Group options={q.options?.map((label,value)=>({label,value}))}/>}
      </Form.Item>
    </div>)}
    <Button type="primary" htmlType="submit" disabled={disabled} loading={pending}>Отправить ответы</Button>
  </Form>;
}

export function TestAttemptDialog({ request, employee, assignment, self, close }: { request: Request; employee: string; assignment: string; self: boolean; close: () => void }) {
  const time = useDateTime();
  const cache = useQueryClient();
  const [clock,setClock]=useState(()=>Date.now());
  useEffect(()=>{const timer=window.setInterval(()=>setClock(Date.now()),1000);return ()=>window.clearInterval(timer);},[]);
  const path = '/talent/people/' + employee + '/test-assignments/' + assignment;
  const detail = useQuery({ queryKey: ['tests',path], queryFn: () => request<TestDetail>(path) });
  const action = useMutation({
    mutationFn: ({ command, body }: { command: string; body: unknown }) => request(path + '/' + command,body),
    onSuccess: async () => { await cache.invalidateQueries({queryKey:['tests']}); },
  });
  const data = detail.data;
  const attempt = data?.attempt;
  const limit = data && attempt?.id ? Math.min(new Date(data.assignment.deadline).getTime(),new Date(attempt.started_at).getTime()+data.assignment.duration*1000) : undefined;
  const ungraded = data?.answers?.filter(answer=>answer.points===null) || [];
  return <Modal open title={self?'Прохождение теста':'Ответы и проверка теста'} footer={null} onCancel={close}>
    <TalentError error={detail.error || action.error}/>
    {detail.isPending && <p>Загрузка назначения…</p>}
    {data && <>
      <Typography.Title level={4}>{data.assignment.title}</Typography.Title>
      {data.assignment.instructions && <Typography.Paragraph style={{whiteSpace:'pre-wrap'}}>{data.assignment.instructions}</Typography.Paragraph>}
      <p>Срок {time(data.assignment.deadline)} · длительность {Math.ceil(data.assignment.duration/60)} мин.</p>
      {data.assignment.cancelled && <Alert message="Назначение отменено" type="warning"/>}
      {attempt?.finalized_at && <Alert type="success" message={attempt.score == null ? 'Тест проверен' : 'Тест проверен. Баллы: ' + attempt.score}/>}
      {attempt?.submitted_at && !attempt.finalized_at && <Alert type="info" message="Ответы отправлены и ожидают проверки"/>}
      {self && !data.assignment.cancelled && !attempt?.id && <Button type="primary" disabled={new Date(data.assignment.deadline).getTime()<=clock} loading={action.isPending} onClick={() => action.mutate({command:'start',body:{}})}>Начать тест</Button>}
      {self && !data.assignment.cancelled && attempt?.id && !attempt.submitted_at && data.form && <ParticipantForm form={data.form}
        submit={answers=>action.mutate({command:'submit',body:{answers}})}
        deadline={limit ? time(new Date(limit).toISOString()) : undefined} disabled={limit!==undefined && limit<=clock} pending={action.isPending}/>}
      {!self && <Form layout="vertical" onFinish={(values: {points: Record<string,number>})=>{
        const points=Object.fromEntries(ungraded.map(answer=>[String(answer.question),values.points[answer.question]]));
        action.mutate({command:'grade',body:{points}});
      }}>
        {data.answers?.map(({question,answer,points})=>{
          const q=data.form?.[question];
          return <Card size="small" key={question} title={q?.prompt}>
            <p>{answer.text || answer.choices?.map(index=>q?.options?.[index]).join(', ') || 'Ответ отсутствует'}</p>
            {points!==null?<p>Баллы {points}</p>:!data.assignment.cancelled && <Form.Item name={['points',String(question)]} label={'Баллы от 0 до '+q?.points+' · Обязательное поле'} rules={required}><InputNumber min={0} max={q?.points} precision={0}/></Form.Item>}
          </Card>;
        })}
        {!data.assignment.cancelled && ungraded.length>0 && <Button type="primary" htmlType="submit" loading={action.isPending}>Сохранить проверку</Button>}
      </Form>}
    </>}
  </Modal>;
}

export function PersonTests({ request, employee, canSelf, canAssess }: { request: Request; employee: string; canSelf: boolean; canAssess: boolean }) {
  const time = useDateTime();
  const zone = useOrganizationTimeZone();
  const path = '/talent/people/' + employee + '/test-assignments';
  const cache = useQueryClient();
  const [opened,setOpened] = useState<string>();
  const [assign,setAssign] = useState(false);
  const [requestId,setRequestId] = useState('');
  const [page,setPage]=useState(1);
  const [size,setSize]=useState(20);
  const assignments = useQuery({queryKey:['tests',path,page,size],queryFn:()=>request<Page<Assignment>>(path+'?page='+page+'&page_size='+size),refetchInterval:5000});
  const forms = useTestPicker(request,assign);
  const mutation = useMutation({
    mutationFn: ({ id, value }: {id?:string;value:unknown})=>request(path+(id?'/'+id+'/cancel':''),value),
    onSuccess: async()=>{setAssign(false);await cache.invalidateQueries({queryKey:['tests']});},
  });
  return <Card title="Назначенные тесты" extra={canAssess && <Button type="primary" onClick={()=>{setRequestId(crypto.randomUUID());setAssign(true);}}>Назначить тест</Button>}>
    <TalentError error={assignments.error || mutation.error}/>
    <Table<Assignment> rowKey="assignment_id" loading={assignments.isPending} dataSource={assignments.data?.items} pagination={{current:page,pageSize:size,total:assignments.data?.total,pageSizeOptions:[20,50,100],showSizeChanger:true,onChange:(next,newSize)=>{setPage(newSize===size?next:1);setSize(newSize);}}} locale={{emptyText:'Назначений нет'}} columns={[
      {title:'Тест',dataIndex:'title'},
      {title:'Срок',render:(_,row)=>time(row.deadline)},
      {title:'Состояние',render:(_,row)=>row.cancelled?'Отменён':row.finalized_at?(row.score == null ? 'Проверен' : 'Баллы '+row.score):row.submitted_at?'Ожидает проверки':row.started_at?'Начат':'Назначен'},
      {title:'Действия',render:(_,row)=><Space wrap><Button onClick={()=>setOpened(row.assignment_id)}>{canSelf?'Открыть тест':'Посмотреть тест'}</Button>
        {canAssess && !row.plan_id && !row.cancelled && !row.finalized_at && <Button onClick={()=>Modal.confirm({title:'Отменить назначение?',onOk:()=>mutation.mutateAsync({id:row.assignment_id,value:{}})})}>Отменить назначение</Button>}
      </Space>},
    ]}/>
    {opened && <TestAttemptDialog request={request} employee={employee} assignment={opened} self={canSelf} close={()=>setOpened(undefined)}/>}
    {assign && <Modal open title="Назначить самостоятельный тест" footer={null} onCancel={()=>setAssign(false)}>
      <TalentError error={forms.error || mutation.error}/>
      <Form layout="vertical" initialValues={{minutes:30}} onFinish={(values: {test_version_id:string;day:string;clock:string;minutes:number})=>{
        const deadline=toOrganizationInstant(values.day,values.clock,zone);
        if (deadline) mutation.mutate({value:{
          request_id:requestId,test_version_id:values.test_version_id,deadline,duration:values.minutes*60,
        }});
      }}>
        <Form.Item name="test_version_id" label="Версия теста — Обязательное поле" rules={required}><Select {...forms.props}/></Form.Item>
        <div className="form-grid">
          <Form.Item name="day" label="Дата окончания — Обязательное поле" rules={required}><CalendarDateInput /></Form.Item>
          <Form.Item name="clock" label={`Время окончания (${zone}) — Обязательное поле`} dependencies={['day']}
            rules={[...required, ({ getFieldValue }) => ({ validator: async (_, clock: string) => {
              const day = getFieldValue('day');
              if (day && clock && !toOrganizationInstant(day, clock, zone)) {
                throw new Error('Введите однозначное время в формате ЧЧ:ММ');
              }
            } })]}><Input placeholder="ЧЧ:ММ" maxLength={5} /></Form.Item>
        </div>
        <Form.Item name="minutes" label="Длительность в минутах — Обязательное поле" rules={required}><InputNumber min={1} max={10080} precision={0}/></Form.Item>
        <Button htmlType="submit" type="primary" loading={mutation.isPending}>Назначить</Button>
      </Form>
    </Modal>}
  </Card>;
}
