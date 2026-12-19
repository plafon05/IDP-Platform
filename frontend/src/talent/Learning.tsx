import { useDateTime } from '../shared/ui/dateTime';
import { Alert, Button, Card, Form, Input, Select, Space, Table, Typography } from 'antd';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { TalentError } from './Catalog';
import { courseKey,coursePath,type Learning } from './learningApi';
import { catalogKey, catalogPath, required, type Catalog, type Request } from './api';

type Recommendations = {
  recommendations: { items: {id:string;source_id?:string;kind:string;title:string;score:number;source_version:number;url?:string}[]; assess_first:string[] };
  programs_available:boolean; lms_configured:boolean; lms_available:boolean;
};
export function LearningAdmin({ request }: {request: Request}) {
  const date = useDateTime();
  const cache=useQueryClient();
  const learning=useQuery({queryKey:['learning'],queryFn:()=>request<Learning>(coursePath),refetchInterval:10000});
  const catalog=useQuery({queryKey:catalogKey,queryFn:()=>request<Catalog>(catalogPath)});
  const people=useQuery({queryKey:['learning','employees'],queryFn:()=>request<{items:{id:string;full_name:string}[]}>('/employees?limit=100')});
  const save=useMutation({
    mutationFn:({path,payload}:{path:string;payload:unknown})=>request('/talent/learning/'+path,payload,'PUT'),
    onSuccess:()=>cache.invalidateQueries({queryKey:['learning']}),
  });
  return <Space direction="vertical" style={{width:'100%'}}>
    <TalentError error={learning.error || save.error || catalog.error || people.error}/>
    <Card title="Синхронизация LMS">
      {learning.isPending && <p>Загрузка состояния…</p>}
      {learning.data && <p>{learning.data.connected?'Подключена':'Не подключена'}</p>}
      {learning.data?.configuration_error && <Alert type="error" message="Проверьте параметры HTTPS и авторизации LMS в конфигурации Talent"/>}
      {learning.data?.status.map(row=><Alert key={row.source_id+row.feed} type={row.last_error?'warning':'info'} message={row.source_id+' · '+(row.feed==='courses'?'Каталог':'Результаты')} description={[
        row.last_success?'Последнее обновление '+date(row.last_success):'Успешных обновлений пока нет',row.last_error?'Ошибка синхронизации: '+row.last_error:'',
      ].filter(Boolean).join(' · ')}/>)}
    </Card>
    {learning.data?.connected && <Card title="Сопоставление сотрудников">
      <Form layout="vertical" onFinish={({employee,external_id})=>save.mutate({path:'employee-mappings/'+employee,payload:{source_id:learning.data?.source_id,external_id}})}>
        <Form.Item name="employee" label="Сотрудник — Обязательное поле" rules={required}><Select showSearch optionFilterProp="label" options={people.data?.items.map(p=>({value:p.id,label:p.full_name}))}/></Form.Item>
        <p>Источник {learning.data.source_id}</p>
        <Form.Item name="external_id" label="Идентификатор сотрудника в LMS — Обязательное поле" rules={required}><Input maxLength={200}/></Form.Item>
        <Button type="primary" htmlType="submit" loading={save.isPending}>Сохранить сопоставление</Button>
      </Form>
    </Card>}
    <Card title="Курсы LMS">
      {learning.data?.courses.length===0 && <p>Курсов нет</p>}
      {learning.data?.courses.map(course=><Form key={courseKey(course)} layout="inline" initialValues={{competency_ids:course.competency_ids}} onFinish={values=>save.mutate({
        path:'course-mappings',payload:{source_id:course.source_id,course_id:course.course_id,competency_ids:values.competency_ids||[]},
      })}>
        <Typography.Paragraph><a href={course.url} target="_blank" rel="noreferrer">{course.title}</a> · {course.source_id}</Typography.Paragraph>
        <Form.Item name="competency_ids" label="Компетенции"><Select mode="multiple" style={{minWidth:220}} options={catalog.data?.competencies.map(c=>({value:c.id,label:c.name}))}/></Form.Item>
        <Button htmlType="submit" loading={save.isPending}>Сохранить связи</Button>
      </Form>)}
    </Card>
  </Space>;
}

export function DevelopmentRecommendations({ request, employee, catalog }: { request: Request; employee:string; catalog:Catalog }) {
  const query=useQuery({queryKey:['recommendations',employee],queryFn:()=>request<Recommendations>('/talent/people/'+employee+'/recommendations')});
  const labels=new Map(catalog.competencies.map(c=>[c.id,c.name]));
  const data=query.data;
  return <Card title="Рекомендации по развитию">
    <TalentError error={query.error}/>
    {data && !data.programs_available && <Alert type="warning" message="Каталог программ временно недоступен"/>}
    {data && !data.lms_available && <Alert type="info" message={data.lms_configured?'Каталог LMS не актуализирован. Доступны сохранённые курсы.':'LMS не подключена'}/>}
    {!!data?.recommendations.assess_first.length && <p>Сначала оцените {data.recommendations.assess_first.map(id=>labels.get(id)||id).join(', ')}</p>}
    <Table rowKey={row=>JSON.stringify([row.kind,row.source_id,row.id])} size="small" dataSource={data?.recommendations.items} loading={query.isPending} locale={{emptyText:'Подходящих рекомендаций нет'}} columns={[
      {title:'Материал',render:(_,row)=>row.url?<a href={row.url} target="_blank" rel="noreferrer">{row.title}</a>:row.title},
      {title:'Источник',render:(_,row)=>({plan:'Программа развития',task:'Задание программы',lms_course:'Курс LMS'})[row.kind]},
      {title:'Версия',dataIndex:'source_version'},
      {title:'Баллы по дефицитам',dataIndex:'score'},
    ]}/>
  </Card>;
}

type LearningResult={source_id:string;course_id:string;result_id:string;title:string;url:string;completed:boolean;score:number|null;result_at:string};

export function PersonLearning({request,employee}:{request:Request;employee:string}) {
  const date = useDateTime();
  const result=useQuery({queryKey:['learning','person',employee],queryFn:()=>request<LearningResult[]>('/talent/people/'+employee+'/learning-results')});
  return <Card title="Результаты внешнего обучения">
    <TalentError error={result.error}/>
    <Table<LearningResult> size="small" rowKey={row=>JSON.stringify([row.source_id,row.result_id])} loading={result.isPending} dataSource={result.data} locale={{emptyText:'Результатов обучения нет'}} columns={[
      {title:'Курс',render:(_,row)=><a href={row.url} target="_blank" rel="noreferrer">{row.title}</a>},
      {title:'Состояние',render:(_,row)=>row.completed?'Завершён':'Не завершён'},
      {title:'Баллы',render:(_,row)=>row.score??'Нет данных'},
      {title:'Дата',render:(_,row)=>date(row.result_at)},
    ]}/>
  </Card>;
}
