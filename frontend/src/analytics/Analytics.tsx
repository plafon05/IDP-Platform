import { CalendarDateInput } from '../shared/ui/CalendarDateInput';
import { useDateTime } from '../shared/ui/dateTime';
import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, Button, Card, Descriptions, Form, Progress, Select, Space, Spin, Statistic, Table, Typography } from 'antd';
import { Link } from 'react-router-dom';
import { StatusTag } from '../stage2/workspace';
import type { Request } from '../talent/api';

type Filter = { department_id?: string; position_id?: string; from?: string; to?: string; employee_id?: string };
type Summary = { plans: Record<string, number>; progress: number | null; overdue_tasks: number; overdue_stages: number };
type Person = { employee_id: string; name: string; department_id: string | null; department_name: string | null;
  position_id: string | null; position_name: string | null; requirements_known: boolean; gap: number; unassessed: number;
  reserve_memberships: number; development: Summary; adaptation: Summary };
type Task = { id: string; status: string; weight: number; due_at: string | null };
type Plan = { plan_id: string; adaptation: boolean; status: string; stages: { id: string; due_at: string | null; tasks: Task[] }[] };
type History = { employee_id: string; kind: string; occurred_at: string; revision: number;
  payload: { level?: number; included?: boolean; profile_id: string; profile_version?: number; version?: number; competency_id?: string } };
type Overview = { as_of: string; updated_at: string | null; partial: boolean; employees: Person[]; plan_details: Plan[]; history: History[];
  history_truncated: boolean; development: Summary; adaptation: Summary; gap: number; unassessed: number;
  unknown_requirements: number; unknown_organization: number; reserve_memberships: number };
type Job = { job_id: string; format: 'xlsx' | 'pdf'; state: string; created_at: string; updated_at: string | null; error_code: string | null };
const root = '/analytics';
const percent = (value: number | null) => value === null ? 'Не рассчитано' : value.toFixed(1) + ' %';
const status: Record<string,string> = { draft:'Черновик',active:'Действует',completed:'Завершён',cancelled:'Отменён',
  queued:'В очереди',running:'Формируется',succeeded:'Готов',failed:'Ошибка' };
const taskStates: Record<string,string> = { completed:'Выполнено',in_progress:'В работе',on_review:'На проверке' };
const events: Record<string,string> = { final:'Окончательная оценка',goal:'Карьерная цель',reserve:'Решение по резерву' };
const errors: Record<string,string> = { SCOPE_REVOKED:'Права изменились',DEPENDENCY_UNAVAILABLE:'Данные или хранилище недоступны',
  RENDER_FAILED:'Не удалось сформировать файл',RETRY_EXHAUSTED:'Исчерпаны повторы',EXPIRED:'Срок хранения истёк',REPORT_TOO_LARGE:'Уточните фильтры' };

function options(people: Person[], id: 'department_id' | 'position_id', name: 'department_name' | 'position_name') {
  const values = new Map<string,string>();
  for (const person of people) {
    const value = person[id];
    if (value) values.set(value, person[name] || value);
  }
  return [...values].map(([value,label]) => ({value,label})).sort((a,b) => a.label.localeCompare(b.label,'ru'));
}
function PlanStats({ title, summary }: { title: string; summary: Summary }) {
  return <Card title={title} style={{flex:'1 1 300px'}}>
    <Descriptions column={1} size="small" items={[
      {key:'plans',label:'Действуют / завершены / отменены',children:[summary.plans.active,summary.plans.completed,summary.plans.cancelled].join(' / ')},
      {key:'progress',label:'Взвешенное выполнение',children:percent(summary.progress)},
      {key:'tasks',label:'Просрочены задания',children:summary.overdue_tasks},
      {key:'stages',label:'Просрочены этапы',children:summary.overdue_stages},
    ]}/>
  </Card>;
}

export function Analytics({ request }: { request: Request }) {
  const date = useDateTime();
  const cache = useQueryClient();
  const [filter,setFilter] = useState<Filter>({});
  const [form] = Form.useForm<Filter>();
  const query = useQuery({
    queryKey:['analytics',filter],
    queryFn:()=>request<Overview>(root+'/overview?'+new URLSearchParams(Object.entries(filter).filter(([,value])=>value))),
    refetchInterval:query=>query.state.data?.partial?3000:false,
  });
  const available = useQuery({queryKey:['analytics',filter.to?{to:filter.to}:{}],
    queryFn:()=>request<Overview>(root+'/overview'+(filter.to?'?to='+encodeURIComponent(filter.to):''))});
  const jobs = useQuery({queryKey:['analytics-reports'],queryFn:()=>request<Job[]>(root+'/reports'),
    refetchInterval:query=>query.state.data?.some(job=>job.state==='queued'||job.state==='running')?2000:false});
  const create = useMutation({
    mutationFn:(format:Job['format'])=>request(root+'/reports',{command_id:crypto.randomUUID(),format,filters:filter}),
    onSuccess:()=>cache.invalidateQueries({queryKey:['analytics-reports']}),
  });
  const download = useMutation({mutationFn:async(job:Job)=>{
    const blob=await request<Blob>(root+'/reports/'+job.job_id+'/file');
    const url=URL.createObjectURL(blob);
    const link=document.createElement('a');
    link.href=url;link.download='analytics-'+job.job_id+'.'+job.format;link.click();
    window.setTimeout(()=>URL.revokeObjectURL(url),30000);
  }});
  const data=query.data;
  const people=available.data?.employees||[];
  const error=query.error||available.error||jobs.error||create.error||download.error;
  return <Space direction="vertical" size="middle" style={{width:'100%'}}>
    <Card title="Область отчёта" extra={<Button onClick={()=>void query.refetch()} loading={query.isFetching}>Обновить</Button>}>
      {error&&<Alert type="error" message={error.message}/>}
      <Form<Filter> form={form} layout="vertical" onFinish={values=>setFilter(Object.fromEntries(Object.entries(values).filter(([,v])=>v)))}>
        <Space wrap align="end">
          <Form.Item label="Подразделение" name="department_id"><Select allowClear showSearch optionFilterProp="label" style={{minWidth:180}}
            options={options(people,'department_id','department_name')}/></Form.Item>
          <Form.Item label="Должность" name="position_id"><Select allowClear showSearch optionFilterProp="label" style={{minWidth:180}}
            options={options(people,'position_id','position_name')}/></Form.Item>
          <Form.Item label="Начало периода" name="from"><CalendarDateInput/></Form.Item>
          <Form.Item label="Конец периода" name="to"><CalendarDateInput/></Form.Item>
          <Form.Item><Button htmlType="submit" type="primary">Применить</Button></Form.Item>
          <Form.Item><Button onClick={()=>{form.resetFields();setFilter({});}}>Сбросить</Button></Form.Item>
        </Space>
      </Form>
      {data&&<Space direction="vertical">
        {data.partial&&<Alert type="warning" message="Проекции обновляются. Данные могут быть неполными."/>}
        <Typography.Text>Актуализация · {data.updated_at ? date(data.updated_at) : 'Нет данных'}</Typography.Text>
        <Typography.Text>Срез · {date(data.as_of)}</Typography.Text>
      </Space>}
    </Card>
    {query.isPending && <Spin tip="Загрузка показателей"><div style={{minHeight:80}} /></Spin>}
    {data&&<>
      <div className="metrics-grid">
        <Card><Statistic title="ИПР в работе" value={data.development.plans.active ?? 0} /></Card>
        <Card><Statistic title="Завершённые ИПР" value={data.development.plans.completed ?? 0} /></Card>
        <Card><Statistic title="Просроченные задания ИПР" value={data.development.overdue_tasks} /></Card>
        <Card><Statistic title="Взвешенное выполнение ИПР" value={percent(data.development.progress)} /></Card>
      </div>
      <div style={{display:'flex',flexWrap:'wrap',gap:16}}>
        <PlanStats title="Индивидуальные планы развития" summary={data.development}/>
        <PlanStats title="Планы адаптации" summary={data.adaptation}/>
        <Card title="Компетенции и резерв" style={{flex:'1 1 300px'}}>
          <Descriptions size="small" column={1} items={[
            {key:'gap',label:'Дефициты',children:data.gap},{key:'missing',label:'Без Final',children:data.unassessed},
            {key:'requirements',label:'Без известных требований',children:data.unknown_requirements},
            {key:'organization',label:'Без исторических кадровых данных',children:data.unknown_organization},
            {key:'reserve',label:'Активные включения в резерв',children:data.reserve_memberships},
          ]}/>
        </Card>
      </div>
      <Card title="Детализация по сотрудникам" extra={filter.employee_id&&<Button onClick={()=>setFilter({...filter,employee_id:undefined})}>Вся выборка</Button>}>
        <Table<Person> rowKey="employee_id" dataSource={data.employees} locale={{emptyText:'Сотрудников в выбранной области нет'}} columns={[
          {title:'Сотрудник',render:(_,p)=><Button type="link" onClick={()=>setFilter({...filter,employee_id:p.employee_id})}>{p.name}</Button>},
          {title:'ИПР',render:(_,p)=>p.development.progress === null ? percent(null) :
            <div className="registry-progress"><Progress size="small" status="normal" percent={p.development.progress} format={() => percent(p.development.progress)} /></div>},
          {title:'Адаптация',render:(_,p)=>percent(p.adaptation.progress)},
          {title:'Дефициты / без Final',render:(_,p)=>p.requirements_known?p.gap+' / '+p.unassessed:'Недостаточно данных'},
          {title:'Включения в резерв',dataIndex:'reserve_memberships'},
        ]}/>
        {data.plan_details.length>0&&<Table<Plan> rowKey="plan_id" dataSource={data.plan_details}
          expandable={{expandedRowRender:p=><ul>{p.stages.flatMap(s=>s.tasks).map(t=><li key={t.id}>
            {taskStates[t.status]||t.status} · вес {t.weight} · срок {date(t.due_at)}
          </li>)}</ul>}}
          columns={[
            {title:'План',render:(_,p)=><Link to={'/plans/'+p.plan_id} state={{from:'/analytics'}}>{p.adaptation?'План адаптации':'ИПР'}</Link>},
            {title:'Статус',render:(_,p)=><StatusTag value={p.status}>{status[p.status]||p.status}</StatusTag>},{title:'Этапы',render:(_,p)=>p.stages.length},
          ]}/>}
      </Card>
      <Card title="История уровней, карьерных целей и резерва">
        {data.history_truncated&&<Alert type="info" message="Показано 500 последних фактов. Уточните период или сотрудника."/>}
        <Table<History> rowKey={r=>[r.employee_id,r.kind,r.payload.competency_id,r.payload.profile_id,r.revision].join(':')}
          dataSource={data.history} locale={{emptyText:'Событий за выбранный период нет'}} columns={[
            {title:'Сотрудник',render:(_,r)=>data.employees.find(p=>p.employee_id===r.employee_id)?.name},
            {title:'Событие',render:(_,r)=>events[r.kind]||r.kind},{title:'Время',render:(_,r)=>date(r.occurred_at)},
            {title:'Версия требований',render:(_,r)=>r.payload.profile_version??r.payload.version??'Нет данных'},
            {title:'Значение',render:(_,r)=>r.payload.included===undefined?r.payload.level??'—':r.payload.included?'Включён':'Исключён'},
          ]}/>
      </Card>
    </>}
    <Card title="Отчёты" extra={<Space>
      <Button disabled={!data||data.partial} loading={create.isPending} onClick={()=>create.mutate('xlsx')}>Сформировать XLSX</Button>
      <Button disabled={!data||data.partial} loading={create.isPending} onClick={()=>create.mutate('pdf')}>Сформировать PDF</Button>
    </Space>}>
      <Table<Job> rowKey="job_id" dataSource={jobs.data} loading={jobs.isPending} locale={{emptyText:'Отчётов пока нет'}} columns={[
        {title:'Формат',render:(_,job)=>job.format.toUpperCase()},{title:'Создан',render:(_,job)=>date(job.created_at)},
        {title:'Актуализация',render:(_,job)=>date(job.updated_at)},
        {title:'Статус',render:(_,job)=>job.error_code?errors[job.error_code]||status[job.state]:status[job.state]},
        {title:'Файл',render:(_,job)=>job.state==='succeeded'&&<Button loading={download.isPending} onClick={()=>download.mutate(job)}>Скачать {job.format.toUpperCase()}</Button>},
      ]}/>
    </Card>
  </Space>;
}
