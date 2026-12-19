import { CalendarDateInput } from '../shared/ui/CalendarDateInput';
import { formatCalendarDate, formatDateTime, formatInstantDate, normalizeTimeZone, useDateTime, useOrganizationTimeZone } from '../shared/ui/dateTime';
import { AdaptationTemplates } from "./Adaptation";
import { useEffect, useState } from 'react';
import { useQuery, useQueryClient, useMutation } from '@tanstack/react-query';
import { Alert, Button, Card, Checkbox, Form, Input, InputNumber, Modal, Pagination, Progress, Radio, Result, Select, Space, Spin, Table, Typography, Upload } from 'antd';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { PageHeading, StatusTag } from '../app/workspace';
import type { Request, Catalog } from '../talent/api';
import { TestAttemptDialog } from '../talent/Testing';
import { useTestPicker } from '../talent/testPicker';
import { courseKey, coursePath, type Course, type Learning } from '../talent/learningApi';

type CourseRef = { source_id: string; course_id: string; external_assignment_id?: string };
type Rule = { id?: string; competency_id: string; target_level: number; mode: string; test_task_id?: string; minimum_score?: number; outcome?: string };
type Checkpoint = { id?: string; title: string; task_ids: string[]; reached?: boolean; rules?: Rule[] };
type ReminderPolicy = {before_hours:number[];overdue:boolean};
type Task = { reminders?: ReminderPolicy; due_at?:string|null; responsible?: string; test_version_id?:string; duration?:number; minimum_score?:number; course?:CourseRef; competency_ids?:string[]; assignment_id?:string; assignment_state?:string; result_score?:number; id?: string; title: string; instructions: string; deadline: string; weight: number; criterion: string; requires_review: boolean; links: string[]; attachments: string[]; status?: string; result_id?: string };
type Stage = { reminders?:ReminderPolicy; due_at?:string|null; id?: string; title: string; deadline: string; tasks: Task[]; checkpoints?: Checkpoint[] };
type Content = { time_zone?: string; title: string; goals: string; career_goals: string; theme: string; profile_ids: string[]; competency_ids: string[]; start_date: string; end_date: string; stages: Stage[] };
type Program = { id: string; author_id: string; version: number; published: boolean; published_version: number | null; archived: boolean; content: Content };
type Plan = { hire_id?: string; adaptation_template_version?:number; id: string; employee_id: string; revision: number; status: string; shared: boolean; content: Content; progress: number | null; basis: unknown; source_program_id: string | null; source_version: number | null };
type Notice = { plan_id: string; checkpoint_id: string; reached_at: string };
type File = { id: string; filename: string; size: number };
type Detail = { plan: Plan; can_manage: boolean; can_submit: boolean; attachments: File[]; comments: { id: string; kind: string; body: string; occurred_at: string }[]; results: { id: string; task_id: string; body: string; attachments: string[] }[] };
type User = { employee_id: string; roles: string[]; hr_department_id: string | null };
const empty: Content = { title: '', goals: '', career_goals: '', theme: '', profile_ids: [], competency_ids: [], start_date: '', end_date: '', stages: [] };
const rules = [{ required: true, message: 'Обязательное поле' }];
const status: Record<string, string> = { draft: 'Черновик', active: 'Выполняется', completed: 'Завершён', cancelled: 'Отменён', not_started: 'Не начато', in_progress: 'Выполняется', on_review: 'На проверке' };
function ErrorMessage({ error }: { error: unknown }) { return error ? <Alert type="error" showIcon message={error instanceof Error ? error.message : 'Ошибка операции'} /> : null; }

function ReminderFields({prefix}:{prefix:(string|number)[]}) {
  return <Space wrap align="baseline">
    <Form.Item name={[...prefix,'reminders','before_hours']} label="Напомнить до срока">
      <Select mode="multiple" style={{minWidth:175}} options={[1,4,12,24,48,72,168,336,720].map(value=>({value,label:value+' ч'}))}/>
    </Form.Item>
    <Form.Item name={[...prefix,'reminders','overdue']} valuePropName="checked"><Checkbox>Сообщить о просрочке</Checkbox></Form.Item>
  </Space>;
}

function ContentFields({ catalog, files, instance, assigned, testPicker, courses, adaptation }: { adaptation?:boolean; catalog?: Catalog; files: File[]; instance: boolean; assigned: boolean; testPicker: ReturnType<typeof useTestPicker>; courses: Course[] }) {
  return <>
    <Form.Item name={['content', 'title']} label="Название — Обязательное поле" rules={rules}><Input maxLength={300} /></Form.Item>
    <Form.Item name={['content', 'goals']} label="Профессиональные цели"><Input.TextArea /></Form.Item>
    <Form.Item name={['content', 'career_goals']} label="Карьерные цели"><Input.TextArea /></Form.Item>
    <Form.Item name={['content', 'theme']} label="Тема"><Input /></Form.Item>
    <Form.Item name={['content', 'profile_ids']} label="Профили должностей"><Select mode="multiple" options={catalog?.profiles.map(p => ({ value: p.id, label: p.name }))} /></Form.Item>
    <Form.Item name={['content', 'competency_ids']} label="Компетенции"><Select mode="multiple" options={catalog?.competencies.map(c => ({ value: c.id, label: c.name }))} /></Form.Item>
    {instance && <div className="form-grid">
      <Form.Item name={['content', 'start_date']} label="Начало — Обязательное поле" rules={rules}><CalendarDateInput /></Form.Item>
      <Form.Item name={['content', 'end_date']} label="Окончание — Обязательное поле" rules={rules}><CalendarDateInput /></Form.Item>
    </div>}
    <Form.List name={['content', 'stages']}>{(stages, stageActions) => <>
      {stages.map(stage => <Card key={stage.key} size="small" title="Этап" extra={<Button danger onClick={() => stageActions.remove(stage.name)}>Убрать этап</Button>}>
        <Form.Item name={[stage.name, 'id']} hidden><Input /></Form.Item>
        <Form.Item name={[stage.name, 'title']} label="Название этапа — Обязательное поле" rules={rules}><Input /></Form.Item>
        <Form.Item name={[stage.name, 'deadline']} label="Срок этапа"><CalendarDateInput /></Form.Item>
        <ReminderFields prefix={[stage.name]}/>
        <Form.List name={[stage.name, 'tasks']}>{(tasks, taskActions) => <>
          {tasks.map(task => <Card key={task.key} size="small" title="Задание" extra={<Button danger onClick={() => taskActions.remove(task.name)}>Убрать задание</Button>}>
            <Form.Item name={[task.name, 'id']} hidden><Input /></Form.Item>
            <Form.Item name={[task.name, 'title']} label="Задание — Обязательное поле" rules={rules}><Input /></Form.Item>
            <Form.Item name={[task.name, 'instructions']} label="Инструкции"><Input.TextArea /></Form.Item>
            <Form.Item name={[task.name, 'deadline']} label={assigned ? "Срок задания — Обязательное поле" : "Срок задания (обязателен для назначения)"} rules={assigned ? rules : []}><CalendarDateInput /></Form.Item>
            <ReminderFields prefix={[task.name]}/>
            <Form.Item name={[task.name, 'weight']} label="Вес — Обязательное поле" rules={[...rules,{type:"number",min:1,message:"Вес должен быть положительным целым числом"}]}><InputNumber min={1} max={1000000} precision={0} /></Form.Item>
            <Form.Item name={[task.name, 'criterion']} label="Критерий выполнения — Обязательное поле" rules={rules}><Select disabled={adaptation} options={[{ value: 'employee_mark', label: 'Отметка сотрудника с результатом' }, {value:'test_result',label:'Результат теста'}, {value:'lms_result',label:'Результат курса LMS'}]} /></Form.Item>
            <Form.Item name={[task.name,'competency_ids']} label="Компетенции задания"><Select mode="multiple" options={catalog?.competencies.map(c=>({value:c.id,label:c.name}))}/></Form.Item>
            <Form.Item noStyle shouldUpdate>{({getFieldValue})=>{
              const criterion=getFieldValue(['content','stages',stage.name,'tasks',task.name,'criterion']);
              return <>
                {criterion==='test_result' && <>
                  <Form.Item name={[task.name,'test_version_id']} label="Версия теста — Обязательное поле" rules={rules}><Select {...testPicker.props}/></Form.Item>
                  <Form.Item name={[task.name,'duration']} label="Длительность теста в секундах — Обязательное поле" rules={rules}><InputNumber min={1} max={604800} precision={0}/></Form.Item>
                </>}
                {criterion==='lms_result' && <>
                  <Form.Item name={[task.name,'course']} label="Курс LMS — Обязательное поле" rules={rules}
                    getValueProps={(value?:CourseRef)=>({value:value?JSON.stringify([value.source_id,value.course_id]):undefined})}
                    getValueFromEvent={(value:string)=>{const course=courses.find(c=>courseKey(c)===value);return course&&{source_id:course.source_id,course_id:course.course_id};}}>
                    <Select showSearch optionFilterProp="label" options={courses.map(c=>({value:courseKey(c),label:c.title+' · '+c.source_id}))}/>
                  </Form.Item>
                  <Form.Item name={[task.name,'course','external_assignment_id']} label="Идентификатор назначения в LMS"><Input maxLength={200}/></Form.Item>
                </>}
                {criterion!=='employee_mark' && <Form.Item name={[task.name,'minimum_score']} label="Минимальный балл"><InputNumber min={0} max={100000} precision={0}/></Form.Item>}
              </>;
            }}</Form.Item>
            {adaptation && <Form.Item name={[task.name,'responsible']} label="Ответственный" rules={rules}><Select options={[{value:'employee',label:'Сотрудник'},{value:'manager',label:'Руководитель'}]}/></Form.Item>}
            <Form.Item name={[task.name, 'requires_review']} valuePropName="checked"><Checkbox>Требуется подтверждение руководителя</Checkbox></Form.Item>
            <Form.Item name={[task.name, 'links']} label="Внешние ссылки"><Select mode="tags" tokenSeparators={[' ']} /></Form.Item>
            <Form.Item name={[task.name, 'attachments']} label="Материалы"><Select mode="multiple" options={files.map(f => ({ value: f.id, label: f.filename }))} /></Form.Item>
          </Card>)}
          <Button onClick={() => taskActions.add({ id:crypto.randomUUID(), title: '', instructions: '', deadline: '', weight: 1, criterion: 'employee_mark', responsible:adaptation?'employee':undefined, requires_review: false, links: [], attachments: [] })}>Добавить задание</Button>
        </>}</Form.List>
        <Form.List name={[stage.name,'checkpoints']}>{(points, pointActions)=><>
          {points.map(point=><Card key={point.key} title="Контрольная точка" size="small" extra={<Button onClick={()=>pointActions.remove(point.name)}>Убрать точку</Button>}>
            <Form.Item name={[point.name,'id']} hidden><Input/></Form.Item>
            <Form.Item name={[point.name,'title']} label="Название точки — Обязательное поле" rules={rules}><Input maxLength={300}/></Form.Item>
            <Form.Item noStyle shouldUpdate>{({getFieldValue})=>{
              const tasks=(getFieldValue(['content','stages',stage.name,'tasks'])||[]) as Task[];
              return <Form.Item name={[point.name,'task_ids']} label="Задания, которые нужно завершить — Обязательное поле" rules={rules}>
                <Select mode="multiple" options={tasks.filter(t=>t.id).map((t,i)=>({value:t.id,label:t.title||'Задание '+(i+1)}))}/>
              </Form.Item>;
            }}</Form.Item>
            {instance && <Form.List name={[point.name,'rules']}>{(ruleList,ruleActions)=><>
              {ruleList.map(rule=><Card key={rule.key} title="Изменение уровня" size="small" extra={<Button onClick={()=>ruleActions.remove(rule.name)}>Убрать правило</Button>}>
                <Form.Item name={[rule.name,'id']} hidden><Input/></Form.Item>
                <Form.Item name={[rule.name,'competency_id']} label="Компетенция — Обязательное поле" rules={rules}><Select options={catalog?.competencies.map(c=>({value:c.id,label:c.name}))}/></Form.Item>
                <Form.Item noStyle shouldUpdate>{({getFieldValue})=>{
                  const prefix=['content','stages',stage.name,'checkpoints',point.name,'rules',rule.name];
                  const levels=catalog?.competencies.find(c=>c.id===getFieldValue([...prefix,'competency_id']))?.levels;
                  const tasks=(getFieldValue(['content','stages',stage.name,'tasks'])||[]) as Task[];
                  return <>
                    <Form.Item name={[rule.name,'target_level']} label="Установить уровень — Обязательное поле" rules={rules}><Select options={levels?.map(level=>({value:level.level,label:(level.name || level.level)+' · '+level.description}))}/></Form.Item>
                    <Form.Item name={[rule.name,'test_task_id']} label="Дополнительное условие по тесту"><Select allowClear options={tasks.filter(t=>t.id && t.criterion==='test_result').map(t=>({value:t.id,label:t.title}))}/></Form.Item>
                    {getFieldValue([...prefix,'test_task_id']) && <Form.Item name={[rule.name,'minimum_score']} label="Минимальный балл — Обязательное поле" rules={rules}><InputNumber min={0} max={100000} precision={0}/></Form.Item>}
                  </>;
                }}</Form.Item>
                <Form.Item name={[rule.name,'mode']} label="Режим — Обязательное поле" rules={rules}><Select options={[{value:'final',label:'Окончательный'},{value:'pending',label:'Ожидает подтверждения'}]}/></Form.Item>
              </Card>)}
              <Button onClick={()=>ruleActions.add({mode:'pending'})}>Добавить правило компетенции</Button>
            </>}</Form.List>}
          </Card>)}
          <Button onClick={()=>pointActions.add({title:'',task_ids:[]})}>Добавить контрольную точку</Button>
        </>}</Form.List>
      </Card>)}
      <Button onClick={() => stageActions.add({ title: '', deadline: '', tasks: [] })}>Добавить этап</Button>
    </>}</Form.List>
  </>;
}

const assignmentLabels:Record<string,string>={preparing:'Назначение подготавливается',ready:'Тест доступен',finished:'Результат теста получен',rejected:'Назначение отклонено'};
const ruleLabels:Record<string,string>={processing:'Ожидает обработки',final:'Применён окончательный уровень',pending:'Ожидает подтверждения',scope_changed:'Изменилась подчинённость',invalid_level_or_profile:'Уровень или профиль недоступен',newer_assessment:'Есть более новая оценка'};
function applicableContent(content: Content): Content {
  return {...content,stages:content.stages?.map(stage=>({...stage,
    reminders:stage.deadline && (stage.reminders?.overdue || stage.reminders?.before_hours?.length)?stage.reminders:undefined,
    tasks:stage.tasks.map(task=>({...task,reminders:task.deadline && (task.reminders?.overdue || task.reminders?.before_hours?.length)?task.reminders:undefined,test_version_id:task.criterion==='test_result'?task.test_version_id:undefined,
      duration:task.criterion==='test_result'?task.duration:undefined,course:task.criterion==='lms_result'?task.course:undefined,
      minimum_score:task.criterion==='employee_mark'?undefined:task.minimum_score})),
    checkpoints:stage.checkpoints?.map(point=>({...point,rules:point.rules?.map(rule=>({...rule,minimum_score:rule.test_task_id?rule.minimum_score:undefined}))})),
  }))};
}

type Revision = { revision?: number; version?: number; actor_id?: string; author_id?: string; occurred_at: string; action?: string; reason: string; content?: Content; snapshot?: Plan };
function HistoryView({ value, timeZone, catalog, onTask }: { value: unknown; timeZone: string; catalog?: Catalog; onTask?: (task:Task)=>void }) {
  if (Array.isArray(value)) return <Table<Revision> rowKey={row => String(row.revision || row.version)} dataSource={value as Revision[]} columns={[
    { title: 'Версия', render: (_, row) => row.revision || row.version },
    { title: 'Автор', render: (_, row) => row.actor_id || row.author_id },
    { title: 'Время', render: (_, row) => formatDateTime(row.occurred_at, timeZone) },
    { title: 'Изменение', render: (_,row) => ({create:'Создание',edit:'Правка содержания',share:'Доступ к черновику',assign:'Назначение',complete:'Завершение',cancel:'Отмена',submit:'Результат',review:'Проверка результата',comment:'Комментарий',proposal:'Предложение'} as Record<string,string>)[row.action || ''] || 'Версия программы' }, { title: 'Причина', dataIndex: 'reason' },
  ]} expandable={{ expandedRowRender: row => {
    const content = row.snapshot?.content || row.content;
    return <><p>{content?.title}</p><p>{content?.goals}</p>{content?.stages.map(stage => <div key={stage.id}><strong>{stage.title}</strong>{stage.tasks.map(task => <p key={task.id}>{task.title} · вес {task.weight} · {status[task.status || 'not_started']} · {task.instructions} {onTask && task.id && <Button type="link" onClick={()=>onTask(task)}>История задания</Button>}</p>)}</div>)}</>;
  } }} />;
  const basis = value as { captured_at?: string; career_goal?: { started_at: string }; current?: { name: string; version: number; gap: { competency_id: string; level: number; final: number | null; status: string; delta: number | null }[] }; target?: { name: string; version: number; gap: { competency_id: string; level: number; final: number | null; status: string; delta: number | null }[] } };
  return <><p>Снимок от {basis.captured_at && formatDateTime(basis.captured_at, timeZone)}</p>
    {basis.career_goal && <p>Карьерная цель действует с {formatInstantDate(basis.career_goal.started_at, timeZone)}</p>}
    {[basis.current, basis.target].map((profile, index) => profile && <Card key={index} title={profile.name + ' · версия ' + profile.version}>
      {profile.gap.map(gap => <p key={gap.competency_id}>{catalog?.competencies.find(c => c.id === gap.competency_id)?.name || gap.competency_id} · требуется {gap.level} · окончательный уровень {gap.final ?? 'Не оценена'} · {gap.status === 'not_assessed' ? 'Сначала нужна оценка' : gap.status === 'deficit' ? 'Дефицит ' + gap.delta : 'Требование выполнено'}</p>)}
    </Card>)}
  </>;
}

function DeadlineStatus({dueAt,active}:{dueAt?:string|null;active:boolean}) {
  const [now,setNow]=useState(()=>Date.now());
  useEffect(()=>{if(!active)return;const timer=window.setInterval(()=>setNow(Date.now()),60000);return ()=>window.clearInterval(timer);},[active]);
  return active && dueAt && new Date(dueAt).getTime()<=now ? <Typography.Text type="danger">Срок истёк</Typography.Text>:null;
}
export function Development({ request, user, initialPlan, taskId, initialTab, planScope, programId }: { request: Request; user: User; initialPlan?:string; taskId?:string; programId?:string; initialTab?:string; planScope?:'self'|'team' }) {
  const cache = useQueryClient();
  const dateTime = useDateTime();
  const organizationZone = useOrganizationTimeZone();
  const navigate = useNavigate();
  const location = useLocation();
  const [testAssignment,setTestAssignment]=useState<{employee:string;id:string;self:boolean}>();
  const [showNotices,setShowNotices]=useState(false);
  const notices=useQuery({queryKey:['checkpoint-notices'],queryFn:()=>request<Notice[]>('/notifications/checkpoints'),enabled:showNotices});
  const selected = initialPlan;
  const tab = initialTab || 'plans';
  const planPath = '/plans/' + selected;
  const planLink = (id: string) => '/plans/' + id;
  const linkState = { from: location.pathname };
  const openPlan = (id: string) => navigate(planLink(id), { state: linkState });
  const [editor, setEditor] = useState<{ kind: 'program' | 'plan'; value?: Program | Plan }>();
  const [historyTask,setHistoryTask] = useState<Task>();
  const [history, setHistory] = useState<{value: unknown; timeZone: string}>();
  const [form] = Form.useForm();
  const [commandForm] = Form.useForm();
  const [cancelOpen, setCancelOpen] = useState(false);
  const [fileError, setFileError] = useState<unknown>();
  const [programFiles, setProgramFiles] = useState<File[]>([]);
  const [source, setSource] = useState<string>();
  const [publication, setPublication] = useState<Program>();
  const [publishVersion, setPublishVersion] = useState<number>();
  const [peoplePage, setPeoplePage] = useState(1);
  const [peopleSearch, setPeopleSearch] = useState('');
  const [chosenPerson, setChosenPerson] = useState<{value:string;label:string}>();
  const manager = user.roles.includes('manager');
  const catalogAdmin = user.roles.includes('hr_admin') && user.hr_department_id === null;
  const library = manager || catalogAdmin;
  const testPicker=useTestPicker(request,manager && !!editor);
  const courses=useQuery({queryKey:['learning'],queryFn:()=>request<Learning>(coursePath)});
  const [search,setSearch]=useState('');const [profileFilter,setProfileFilter]=useState<string>();const [competencyFilter,setCompetencyFilter]=useState<string>();
  const programs = useQuery({ queryKey: ['development', 'programs',search,profileFilter,competencyFilter], enabled: library && tab === 'programs' && !selected && !programId, queryFn: () => request<Program[]>('/development/programs?q='+encodeURIComponent(search)+'&profile_id='+(profileFilter||'')+'&competency_id='+(competencyFilter||'')) });
  const allPrograms = useQuery({
    queryKey: ['development', 'programs', '', undefined, undefined],
    enabled: library && (!!programId || editor?.kind === 'plan' && !editor.value),
    queryFn: () => request<Program[]>('/development/programs'),
  });
  const selectedProgram = allPrograms.data?.find(row => row.id === programId);
  const [page,setPage]=useState(1); const [size,setSize]=useState(20);
  const adaptation=useQuery({queryKey:['development','adaptation',page,size],enabled:tab==='adaptation',queryFn:()=>request<{items:Plan[];total:number}>('/development/plans?kind=adaptation&page_size='+size+'&page='+page)});
  const plans = useQuery({ queryKey: ['development', 'plans',planScope,page,size], enabled: !selected && tab === 'plans', queryFn: () => request<{items:Plan[];total:number}>('/development/plans?scope='+(planScope||'')+'&page_size='+size+'&page='+page) });
  const detail = useQuery({ queryKey: ['development', 'plan', selected], enabled: !!selected, queryFn: () => request<Detail>('/development/plans/' + selected) });
  const people = useQuery({
    queryKey: ['development', 'people', peoplePage, peopleSearch],
    enabled: manager && editor?.kind === 'plan' && !editor.value,
    queryFn: () => request<{items:{id:string;full_name:string}[];total:number}>(
      '/employees?scope=team&active_only=true&page_size=20&page='+peoplePage+'&q='+encodeURIComponent(peopleSearch),
    ),
  });
  const versionProgram = publication?.id || source;
  const versions = useQuery({
    queryKey: ['development','program-versions',versionProgram],
    enabled: !!versionProgram,
    queryFn: () => request<(Revision & {version:number})[]>('/development/programs/'+versionProgram+'/versions'),
  });
  const versionOptions = versions.data?.slice().reverse().map(version => ({
    value:version.version,
    label:'Версия '+version.version+' · '+(version.content?.title || ''),
  }));
  const catalog = useQuery({ queryKey: ['talent', 'catalog'], queryFn: () => request<Catalog>('/talent/catalog') });
  const refresh = () => cache.invalidateQueries({ queryKey: ['development'] });
  const mutation = useMutation({ mutationFn: async ({ path, body }: { path: string; body: object }) => request<Plan | Program>(path, { command_id: crypto.randomUUID(), ...body }),
    onSuccess: async result => {
      const createdPlan = editor?.kind === 'plan' && !editor.value && result && 'status' in result;
      setEditor(undefined); setPublication(undefined); setCancelOpen(false); commandForm.resetFields(); await refresh();
      if (createdPlan) openPlan(result.id);
    } });
  function open(kind: 'program' | 'plan', value?: Program | Plan) {
    setEditor({ kind, value }); setSource(undefined); setPeoplePage(1); setPeopleSearch(''); setChosenPerson(undefined); setProgramFiles([]); mutation.reset(); form.resetFields();
    form.setFieldsValue({ content: value?.content || structuredClone(empty), reason: '' });
    if (kind === 'program' && value) request<File[]>('/development/programs/' + value.id + '/attachments').then(setProgramFiles).catch(setFileError);
  }
  function act(action: string, extra: object = {}) {
    if (!detail.data) return;
    mutation.mutate({ path: '/development/plans/' + selected + '/commands', body: { action, expected_revision: detail.data.plan.revision, ...extra } });
  }
  async function download(id: string, filename: string) {
    try {
      const blob = await request<Blob>('/development/plans/' + selected + '/attachments/' + id);
      const url = URL.createObjectURL(blob); const anchor = document.createElement('a'); anchor.href = url; anchor.download = filename; anchor.click(); URL.revokeObjectURL(url);
    } catch (error) { setFileError(error); }
  }
  const programActions = (row: Program) => <Space wrap>
    {manager && row.author_id === user.employee_id && !row.archived && <Button onClick={() => open('program', row)}>Редактировать ПР</Button>}
    <Button onClick={() => void request('/development/programs/' + row.id + '/versions').then(value => setHistory({value, timeZone: normalizeTimeZone(row.content.time_zone || organizationZone)})).catch(setFileError)}>Версии ПР</Button>
    {!row.archived && (manager && row.author_id === user.employee_id || catalogAdmin && row.published) && <>
      {manager && row.author_id === user.employee_id && <Button onClick={() => { mutation.reset(); setPublication(row); setPublishVersion(row.published_version ?? row.version); }}>{row.published ? 'Опубликовать другую версию' : 'Опубликовать'}</Button>}
      {row.published && <Button onClick={() => mutation.mutate({ path: '/development/programs/' + row.id + '/commands', body: { action: 'unpublish', expected_revision: row.version } })}>Снять с публикации</Button>}
      <Button danger onClick={() => Modal.confirm({ title: 'Удалить «' + row.content.title + '»?', okText: 'Удалить', cancelText: 'Отмена', onOk: () => mutation.mutateAsync({ path: '/development/programs/' + row.id + '/commands', body: { action: 'archive', expected_revision: row.version } }) })}>Удалить</Button>
    </>}
  </Space>;
  const p = detail.data?.plan;
  const planZone = p?.content.time_zone ? normalizeTimeZone(p.content.time_zone) : organizationZone;
  const closed = p?.status === 'completed' || p?.status === 'cancelled';
  const taskHistory = useQuery({
    queryKey:['development','task-history',selected,historyTask?.id],
    enabled:!!selected && !!historyTask?.id,
    queryFn:()=>request<{revision:number;actor_id:string;actor_kind:string;occurred_at:string;reason:string;action:string;before:Task|null;after:Task|null}[]>('/development/plans/'+selected+'/tasks/'+historyTask?.id+'/history'),
  });
  const currentTask = taskId ? p?.content.stages.flatMap(stage => stage.tasks).find(t => t.id === taskId) : undefined;
  function maySubmit(task: Task) {
    return !closed && p?.status === 'active' && task.criterion === 'employee_mark' &&
      task.status !== 'completed' && task.status !== 'on_review' &&
      (task.responsible === 'manager' ? detail.data?.can_manage : detail.data?.can_submit);
  }
  function mayReview(task: Task) {
    return !closed && detail.data?.can_manage && task.status === 'on_review';
  }
  const from = (location.state as {from?: string} | null)?.from;
  const listPath = from || (p?.hire_id ? '/adaptation' : p?.employee_id === user.employee_id ? '/my-plan' : manager ? '/team-plans' : '/profile');
  const area = p?.employee_id === user.employee_id ? 'personal' : manager ? 'team' : 'hr';
  const planColumns = [
    { title: 'Название', render: (_: unknown, row: Plan) => <Link to={planLink(row.id)} state={linkState}>{row.content.title}</Link> },
    { title: 'Статус', render: (_: unknown, row: Plan) => <StatusTag value={row.status}>{status[row.status] || row.status}</StatusTag> },
    { title: 'Прогресс', render: (_: unknown, row: Plan) => <PlanProgress progress={row.progress} /> },
  ];
  const pagination = (total?: number) => ({
    current: page, pageSize: size, total, pageSizeOptions: [20,50,100], showSizeChanger: true,
    onChange: (next: number, pageSize: number) => { setPage(next); setSize(pageSize); },
  });
  return <div className="stack">
    <ErrorMessage error={plans.error || programs.error || adaptation.error || mutation.error || fileError} />
    {!selected && tab === 'plans' && <Card title={planScope === 'team' ? 'Планы сотрудников' : 'Индивидуальные планы'} extra={
      manager && planScope === 'team' && <Button type="primary" onClick={() => open('plan')}>Создать ИПР</Button>
    }>
      <div className="toolbar"><Button onClick={() => setShowNotices(true)}>Уведомления о контрольных точках</Button></div>
      <Table<Plan> rowKey="id" loading={plans.isPending} dataSource={plans.data?.items} pagination={pagination(plans.data?.total)}
        locale={{ emptyText: 'ИПР нет' }} columns={planColumns} />
    </Card>}
    {!selected && tab === 'adaptation' && <Card title="Персональные планы адаптации">
      <Table<Plan> rowKey="id" loading={adaptation.isPending} dataSource={adaptation.data?.items} pagination={pagination(adaptation.data?.total)}
        locale={{emptyText:'Персональных планов адаптации нет'}} columns={planColumns} />
    </Card>}
    {!selected && tab === 'adaptation-templates' && library && <AdaptationTemplates request={request} openPlan={openPlan} />}
    {!selected && tab === 'programs' && library && !programId && <Card title="Программы развития" extra={
      manager && <Button type="primary" onClick={() => open('program')}>Создать ПР</Button>
    }>
        <div className="toolbar"><Input.Search className="directory-search" aria-label="Поиск программ" placeholder="Название или тема" allowClear onSearch={setSearch} />
        <Select aria-label="Фильтр профиля" placeholder="Профиль должности" allowClear style={{minWidth:180}} onChange={setProfileFilter} options={catalog.data?.profiles.map(p=>({value:p.id,label:p.name}))} />
        <Select aria-label="Фильтр компетенции" placeholder="Компетенция" allowClear style={{minWidth:180}} onChange={setCompetencyFilter} options={catalog.data?.competencies.map(c=>({value:c.id,label:c.name}))} /></div>
        <Table<Program> rowKey="id" dataSource={programs.data} loading={programs.isPending} locale={{ emptyText: 'Программ нет' }} columns={[
          { title: 'Название', render: (_, row) => <Link to={'/programs/' + row.id}>{row.content.title}</Link> }, { title: 'Версия', render: (_, row) => row.author_id === user.employee_id && manager ? row.version : row.published_version },
          { title: 'Доступ', render: (_, row) => row.archived ? 'Архивирована' : row.published ? 'Общая библиотека' : 'Личный архив' },
          { title: 'Действия', render: (_, row) => programActions(row) },
        ]} />
    </Card>}
    {programId && allPrograms.isPending && <Spin tip="Загрузка программы"><div style={{minHeight:96}} /></Spin>}
    {programId && !allPrograms.isPending && !selectedProgram && <Result status="warning" title="Программа недоступна"
      subTitle={allPrograms.error?.message} extra={<Link to="/programs">К программам развития</Link>} />}
    {programId && selectedProgram && <>
      <Card title={selectedProgram.content.title} extra={<Link to="/programs">К программам развития</Link>}>
        <div className="status-meta">
          <StatusTag value={selectedProgram.archived ? 'draft' : selectedProgram.published ? 'active' : 'draft'}>
            {selectedProgram.archived ? 'Архивирована' : selectedProgram.published ? 'Общая библиотека' : 'Личный архив'}
          </StatusTag>Версия {selectedProgram.version}
        </div>
        {selectedProgram.content.theme && <Typography.Paragraph>{selectedProgram.content.theme}</Typography.Paragraph>}
        {selectedProgram.content.goals && <Typography.Paragraph>{selectedProgram.content.goals}</Typography.Paragraph>}
        {selectedProgram.content.career_goals && <Typography.Paragraph>{selectedProgram.content.career_goals}</Typography.Paragraph>}
        {programActions(selectedProgram)}
      </Card>
      {selectedProgram.content.stages.map((stage, index) => <Card title={stage.title} key={stage.id || index}>
        {stage.tasks.map((entry, taskIndex) => <div className="comment" key={entry.id || taskIndex}>
          <strong>{entry.title}</strong>
          <div className="status-meta">Вес {entry.weight} · {entry.deadline ? formatCalendarDate(entry.deadline) : 'Без срока'}</div>
          {entry.instructions && <p>{entry.instructions}</p>}
        </div>)}
      </Card>)}
    </>}
    {selected && detail.isPending && <Spin tip="Загрузка плана"><div style={{minHeight:96}} /></Spin>}
    {detail.isError && <Result status="warning" title="План недоступен" subTitle={detail.error.message}
      extra={<Space wrap><Button onClick={() => void detail.refetch()}>Повторить</Button><Link to={from || '/my-plan'}>Вернуться к списку</Link></Space>} />}
    {taskId && p && !currentTask && <Result status="404" title="Задание не найдено" extra={<Link to={planPath} state={location.state}>Вернуться к плану</Link>} />}
    {p && detail.data && (!taskId || currentTask) && <>
      <PageHeading title={currentTask?.title || p.content.title} area={area}
        description={currentTask ? p.content.title : p.hire_id ? 'План адаптации' : 'Индивидуальный план развития'}
        action={<Link className="action-link" to={taskId ? planPath : listPath} state={taskId ? location.state : undefined}>{taskId ? 'К плану' : 'К списку'}</Link>} />
      {!taskId && <Card title="Сведения о плане">
      <div className="status-meta"><StatusTag value={p.status}>{status[p.status] || p.status}</StatusTag>Версия {p.revision}</div>
      <div className="plan-progress"><Typography.Text strong>Прогресс</Typography.Text><PlanProgress progress={p.progress} /></div>
      <Typography.Paragraph>{p.content.goals}</Typography.Paragraph>
      <Typography.Paragraph>{formatCalendarDate(p.content.start_date)} — {formatCalendarDate(p.content.end_date)} · {planZone}</Typography.Paragraph>
      <Space wrap>
        <Button onClick={() => void detail.refetch()}>Обновить ИПР</Button>
        <Button onClick={() => void request('/development/plans/' + p.id + '/history').then(value => setHistory({value, timeZone: planZone})).catch(setFileError)}>{p.hire_id?'История ПА':'История ИПР'}</Button>
        {p.basis == null && !p.hire_id && <Typography.Text type="secondary">Историческая версия профиля неизвестна</Typography.Text>}
        {p.basis != null && <Button onClick={() => setHistory({value: p.basis, timeZone: planZone})}>Основание из Talent</Button>}
        {detail.data.can_manage && !closed && <>
          <Button onClick={() => open('plan', p)}>{p.hire_id?'Изменить ПА':'Изменить ИПР'}</Button>
          {p.status === 'draft' && <><Button onClick={() => act('share', { shared: !p.shared })}>{p.shared ? 'Скрыть черновик' : 'Предоставить черновик'}</Button><Button type="primary" onClick={() => act('assign')}>Назначить</Button></>}
          {p.status === 'active' && <Button onClick={() => act('complete')}>{p.hire_id?'Завершить ПА':'Завершить ИПР'}</Button>}
          <Button danger onClick={() => { commandForm.resetFields(); setCancelOpen(true); }}>{p.hire_id?'Отменить ПА':'Отменить ИПР'}</Button>
        </>}
      </Space>
      </Card>}
      <div className={!currentTask || maySubmit(currentTask) || mayReview(currentTask) ? 'work-grid' : 'stack'}>
      <div className="stack">
      {p.content.stages.filter(stage => !taskId || stage.tasks.some(t => t.id === taskId)).map(stage => <Card key={stage.id} size="small" title={stage.title + (stage.deadline ? ' · ' + formatCalendarDate(stage.deadline) : '')}>
        <DeadlineStatus dueAt={stage.due_at} active={!closed && p.status==='active' && !(stage.tasks.length>0 && stage.tasks.every(t=>t.status==='completed'))} />
        {stage.tasks.filter(t => !taskId || t.id === taskId).map(t => <Card className="task-card" key={t.id} size="small" title={
          taskId || !t.id ? t.title : <Link to={planPath + '/tasks/' + t.id} state={location.state}>{t.title}</Link>
        }>
          <div className="status-meta"><StatusTag value={t.status || 'not_started'}>{t.status === 'completed' ? 'Выполнено' : status[t.status || 'not_started']}</StatusTag>
            <span>Вес {t.weight}</span><span>{t.deadline ? formatCalendarDate(t.deadline) : 'Без срока'}</span>
          </div>
          {t.instructions && <p>{t.instructions}</p>}
          <DeadlineStatus dueAt={t.due_at} active={!closed && p.status==='active' && t.status!=='completed'} />
          {t.assignment_state && <p>{assignmentLabels[t.assignment_state]}</p>}
          {t.id && <Button onClick={()=>setHistoryTask(t)}>История задания</Button>}
          {t.result_score != null && <p>Баллы {t.result_score}</p>}
          {t.assignment_id && t.assignment_state !== 'preparing' && t.assignment_state !== 'rejected' && (detail.data!.can_manage || detail.data!.can_submit) &&
            <Button onClick={()=>setTestAssignment({employee:p.employee_id,id:t.assignment_id!,self:detail.data!.can_submit})}>{detail.data!.can_submit?'Открыть тест':'Посмотреть ответы теста'}</Button>}
          {t.course && courses.data?.courses.filter(c=>c.source_id===t.course?.source_id && c.course_id===t.course?.course_id).map(c=><p key={courseKey(c)}><a href={c.url} target="_blank" rel="noreferrer">Открыть курс «{c.title}»</a></p>)}
          {t.links?.map(link => <p key={link}><a href={link} target="_blank" rel="noreferrer">{link}</a></p>)}
          {t.attachments?.map(id => { const file = detail.data!.attachments.find(f => f.id === id); return <Button key={id} onClick={() => void download(id, file?.filename || 'Материал')}>{file?.filename || 'Материал'}</Button>; })}
          {!taskId && t.id && (maySubmit(t) || mayReview(t)) && <div className="toolbar">
            <Link className="action-link" to={planPath + '/tasks/' + t.id} state={location.state}>
              {mayReview(t) ? 'Проверить результат' : 'Отправить результат'}
            </Link>
          </div>}
          {detail.data!.results.filter(result => result.task_id === t.id).map(result => <p key={result.id}>{t.criterion==='employee_mark'?result.body:'Результат получен из '+(t.criterion==='test_result'?'Talent':'LMS')}{result.attachments.map(id => <Button key={id} onClick={() => void download(id, detail.data!.attachments.find(f => f.id === id)?.filename || 'Результат')}>Скачать результат</Button>)}</p>)}
        </Card>)}
        {!taskId && stage.checkpoints?.map(point=><Card size="small" key={point.id} title={point.title}>
          <p>{point.reached?'Контрольная точка достигнута':'Ожидает завершения заданий'}</p>
          {detail.data!.can_manage && point.rules?.map(rule=><p key={rule.id}>{catalog.data?.competencies.find(c=>c.id===rule.competency_id)?.name} · уровень {rule.target_level} · {rule.outcome?ruleLabels[rule.outcome]:rule.mode==='final'?'Окончательный':'Предварительный'}</p>)}
        </Card>)}
      </Card>)}
      {p.content.stages.length === 0 && <Card title="Задания"><Typography.Text type="secondary">В плане пока нет этапов и заданий</Typography.Text></Card>}
      </div>
      <div className="stack">
      {currentTask && (maySubmit(currentTask) || mayReview(currentTask)) && <Card title={mayReview(currentTask) ? 'Решение по результату' : 'Отчёт о выполнении'}>
        {currentTask.requires_review && maySubmit(currentTask) && <Alert type="info" showIcon message="Выполнение будет учтено после проверки руководителем." />}
        <Form key={currentTask.id} name="task-result" form={commandForm} layout="vertical" initialValues={{approve:true}} onFinish={values =>
          act(mayReview(currentTask) ? 'review' : 'submit', {...values,task_id:currentTask.id,result_id:currentTask.result_id})
        }>
          <Form.Item name="body" label={mayReview(currentTask) ? 'Комментарий к решению' : 'Описание результата'}><Input.TextArea rows={5} /></Form.Item>
          {detail.data.can_submit && <Form.Item name="attachments" label="Подтверждающие файлы">
            <Select mode="multiple" options={detail.data.attachments.map(f => ({value:f.id,label:f.filename}))} />
          </Form.Item>}
          {mayReview(currentTask) && <Form.Item name="approve" label="Решение">
            <Radio.Group options={[{value:true,label:'Подтвердить выполнение'}, {value:false,label:'Вернуть на доработку'}]} />
          </Form.Item>}
          {(detail.data.can_manage || detail.data.can_submit) && <Upload showUploadList={false} beforeUpload={file => {
            const data = new FormData(); data.append('file', file);
            void request('/development/plans/' + p.id + '/attachments', data).then(refresh).catch(setFileError); return false;
          }}><Button>Загрузить вложение</Button></Upload>}
          <div className="form-actions"><Button htmlType="submit" type="primary" loading={mutation.isPending}>Сохранить результат</Button></div>
        </Form>
      </Card>}
      {!taskId && <Card title="Обсуждение плана">
      {!closed && (detail.data.can_manage || detail.data.can_submit && p.status === 'active') && <Upload showUploadList={false} beforeUpload={file => {
        const data = new FormData(); data.append('file', file);
        void request('/development/plans/' + p.id + '/attachments', data).then(refresh).catch(setFileError); return false;
      }}><Button>Загрузить вложение</Button></Upload>}
      {detail.data.comments.length === 0 && <p>Комментариев пока нет</p>}
      {detail.data.comments.map(c => <div className="comment" key={c.id}>
        <strong>{c.kind === 'proposal' ? 'Предложение' : c.kind === 'review' ? 'Решение руководителя' : 'Комментарий'}</strong>
        <div className="status-meta">{formatDateTime(c.occurred_at, planZone)}</div><p>{c.body}</p>
      </div>)}
      {!closed && (detail.data.can_manage || detail.data.can_submit) && <Form name="plan-comment" onFinish={values => act(values.kind, { body: values.body })} initialValues={{ kind: 'comment' }}>
        <Form.Item name="kind"><Select options={[{ value: 'comment', label: 'Комментарий' }, { value: 'proposal', label: 'Предложение изменения' }]} /></Form.Item>
        <Form.Item name="body" rules={rules}><Input.TextArea aria-label="Текст комментария" /></Form.Item>
        <Button htmlType="submit" loading={mutation.isPending}>Отправить комментарий</Button>
      </Form>}
      </Card>}</div></div>
    </>}
    <Modal open={!!editor} title={editor?.kind === 'program' ? 'Программа развития' : 'Индивидуальный план развития'} width={850} footer={null} onCancel={() => setEditor(undefined)} destroyOnHidden>
      <Form className="plan-editor" name="development-editor" form={form} layout="vertical" onFinish={values => {
        const value = editor!.value;
        const path = '/development/' + (editor!.kind === 'program' ? 'programs' : 'plans') + (value ? '/' + value.id + '/commands' : '');
        mutation.mutate({ path, body: { ...values, content: source ? values.content : applicableContent(values.content), action: value ? 'edit' : '', expected_revision: value ? ('revision' in value ? value.revision : value.version) : 0 } });
      }}>
        {editor?.kind === 'plan' && !editor.value && <div className="form-grid">
          <div>
            <Form.Item name="employee_id" label="Сотрудник — Обязательное поле" rules={rules}>
              <Select showSearch filterOption={false} loading={people.isFetching} searchValue={peopleSearch}
                notFoundContent={people.isFetching ? 'Загрузка…' : 'Сотрудники не найдены'}
                onSearch={value=>{setPeopleSearch(value);setPeoplePage(1);}}
                onSelect={(value,option)=>{setChosenPerson({value,label:option.label});setPeopleSearch('');setPeoplePage(1);}}
                options={[...(chosenPerson && !people.data?.items.some(person=>person.id===chosenPerson.value) ? [chosenPerson] : []), ...(people.data?.items.map(person=>({value:person.id,label:person.full_name})) || [])]} />
            </Form.Item>
            <Pagination size="small" current={peoplePage} pageSize={20} total={people.data?.total || 0} showSizeChanger={false} hideOnSinglePage onChange={setPeoplePage} />
            <ErrorMessage error={people.error} />
          </div>
          <Form.Item name="program_id" label="Источник программы"><Select allowClear showSearch optionFilterProp="label" loading={allPrograms.isFetching} onChange={id => {
            setSource(id);
            form.setFieldsValue({ program_version:undefined, content:structuredClone(empty) });
          }} options={allPrograms.data?.filter(p => !p.archived).map(p => ({ value: p.id, label: p.content.title }))} /></Form.Item>
          {source && <Form.Item name="program_version" label="Версия ПР — Обязательное поле" rules={rules}>
            <Select loading={versions.isFetching} options={versionOptions} />
          </Form.Item>}
          <ErrorMessage error={allPrograms.error || (source ? versions.error : undefined)} />
        </div>}
        {source ? <><Alert type="info" showIcon message="Содержание выбранной версии копируется. Персональные изменения доступны после создания ИПР." /><div className="form-grid">
          <Form.Item name={['content', 'start_date']} label="Начало — Обязательное поле" rules={rules}><CalendarDateInput /></Form.Item>
          <Form.Item name={['content', 'end_date']} label="Окончание — Обязательное поле" rules={rules}><CalendarDateInput /></Form.Item>
        </div></> : <ContentFields adaptation={!!(editor?.value && 'hire_id' in editor.value && editor.value.hire_id)} testPicker={testPicker} courses={courses.data?.courses || []} catalog={catalog.data} files={editor?.kind === 'program' ? programFiles : detail.data?.attachments || []} instance={editor?.kind === 'plan'} assigned={!!(editor?.value && 'status' in editor.value && editor.value.status === 'active')} />}
        <Form.Item name="reason" label={editor?.value && 'status' in editor.value && editor.value.status === 'active' ? 'Причина изменения — Обязательное поле' : 'Причина изменения'} rules={editor?.kind === 'plan' && editor.value && 'status' in editor.value && editor.value.status === 'active' ? rules : []}><Input.TextArea /></Form.Item>
        {editor?.kind === 'program' && editor.value && <Upload showUploadList={false} beforeUpload={file => {
          const data = new FormData(); data.append('file', file);
          void request<File>('/development/programs/' + editor.value!.id + '/attachments', data).then(file => setProgramFiles(previous => [...previous, file])).catch(setFileError); return false;
        }}><Button>Загрузить материал ПР</Button></Upload>}
        <ErrorMessage error={mutation.error || fileError || testPicker.error} /><Button type="primary" htmlType="submit" loading={mutation.isPending}>Сохранить</Button>
      </Form>
    </Modal>
    <Modal open={!!publication} title="Публикация версии ПР" okText="Опубликовать" cancelText="Отмена"
      onCancel={()=>setPublication(undefined)} confirmLoading={mutation.isPending}
      okButtonProps={{disabled:!publishVersion || !versionOptions?.some(option=>option.value===publishVersion)}}
      onOk={()=>publication && mutation.mutate({path:'/development/programs/'+publication.id+'/commands',body:{action:'publish',expected_revision:publication.version,program_version:publishVersion}})}>
      <Select aria-label="Версия ПР для публикации" value={publishVersion} onChange={setPublishVersion} loading={versions.isFetching} options={versionOptions} style={{width:'100%'}} />
      <ErrorMessage error={versions.error || mutation.error}/>
    </Modal>
    <Modal open={showNotices} title="Уведомления о контрольных точках" footer={null} onCancel={()=>setShowNotices(false)}>
      <ErrorMessage error={notices.error}/>
      <Table<Notice> size="small" rowKey="checkpoint_id" loading={notices.isPending} dataSource={notices.data} locale={{emptyText:'Уведомлений нет'}} columns={[
        {title:'Достигнута контрольная точка',render:(_,row)=>dateTime(row.reached_at)},
        {title:'ИПР',render:(_,row)=><Button onClick={()=>{openPlan(row.plan_id);setShowNotices(false);}}>Открыть план</Button>},
      ]}/>
    </Modal>
    {testAssignment && <TestAttemptDialog request={request} employee={testAssignment.employee} assignment={testAssignment.id} self={testAssignment.self} close={()=>{setTestAssignment(undefined);void detail.refetch();}}/>}
    <Modal open={cancelOpen} title={p?.hire_id ? 'Отмена ПА' : 'Отмена ИПР'} footer={null} onCancel={() => setCancelOpen(false)}>
      <Form name="cancel-plan" form={commandForm} layout="vertical" onFinish={values => act('cancel', {reason:values.reason})}>
        <Form.Item name="reason" label="Причина — Обязательное поле" rules={rules}><Input.TextArea /></Form.Item>
        <ErrorMessage error={mutation.error} /><Button htmlType="submit" danger loading={mutation.isPending}>Подтвердить отмену</Button>
      </Form>
    </Modal>
    {historyTask && <Modal open title={'История задания «'+historyTask.title+'»'} footer={null} width={800} onCancel={()=>setHistoryTask(undefined)}>
      <ErrorMessage error={taskHistory.error}/>
      <Table rowKey="revision" dataSource={taskHistory.data} loading={taskHistory.isFetching} columns={[
        {title:'Автор',render:(_,row)=>({lms:'LMS',talent:'Talent',system:'Система'} as Record<string,string>)[row.actor_kind] || (row.actor_id===user.employee_id?'Вы':row.actor_id)},
        {title:'Дата и время',render:(_,row)=>formatDateTime(row.occurred_at,planZone)},
        {title:'Изменение',render:(_,row)=>({added:'Добавление',removed:'Удаление',edited:'Правка',assign:'Назначение',submit:'Получение результата',review:'Проверка'} as Record<string,string>)[row.action]},
        {title:'Причина',dataIndex:'reason'},
      ]} expandable={{expandedRowRender:row=><Space direction="vertical">
        {row.before && <span>До: {row.before.title} · {status[row.before.status || 'not_started']} · вес {row.before.weight} · {row.before.deadline && formatCalendarDate(row.before.deadline)}</span>}
        {row.after && <span>После: {row.after.title} · {status[row.after.status || 'not_started']} · вес {row.after.weight} · {row.after.deadline && formatCalendarDate(row.after.deadline)}</span>}
      </Space>}}/>
    </Modal>}
    <Modal open={history !== undefined} title="История и сохранённые основания" width={850} footer={null} onCancel={() => setHistory(undefined)}>
      {history && <HistoryView {...history} catalog={catalog.data} onTask={selected?setHistoryTask:undefined} />}
    </Modal>
  </div>;
}

function PlanProgress({ progress }: { progress: number | null }) {
  return progress === null ? <Typography.Text type="secondary">Не рассчитано</Typography.Text> :
    <div className="registry-progress"><Progress percent={progress} status="normal" size="small" format={value => (value ?? 0).toLocaleString('ru-RU', { maximumFractionDigits: 2 }) + ' %'} /></div>;
}
