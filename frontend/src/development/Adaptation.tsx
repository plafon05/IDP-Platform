import { formatInstantDate, useOrganizationTimeZone } from '../shared/ui/dateTime';
import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, Button, Card, Checkbox, Form, Input, InputNumber, Modal, Select, Space, Table } from 'antd';
import type { Department, Position } from '../stage2/organizationTypes';
import type { Request } from '../talent/api';

type Template = { id: string; position_id: string; department_id?: string; version: number; active: boolean; content: {title:string;stages:unknown[]} };
type Hire = { hire_id: string; employee_id: string; position_id?: string; department_id?: string; state: string; hired_at: string; plan_id?: string };
const required = [{required:true,message:'Обязательное поле'}];
const base = '/development/adaptation';

export function AdaptationTemplates({request,openPlan}:{request:Request;openPlan:(id:string)=>void}) {
  const cache=useQueryClient();
  const timeZone=useOrganizationTimeZone();
  const [form]=Form.useForm();
  const [editor,setEditor]=useState<Template|true>();
  const [history,setHistory]=useState<string>();
  const templates=useQuery({queryKey:['adaptation','templates'],queryFn:()=>request<Template[]>(base+'/templates')});
  const hires=useQuery({queryKey:['adaptation','hires'],queryFn:()=>request<Hire[]>(base+'/hires')});
  const positions=useQuery({queryKey:['positions'],queryFn:()=>request<Position[]>('/positions')});
  const departments=useQuery({queryKey:['departments'],queryFn:()=>request<Department[]>('/departments')});
  const people=useQuery({queryKey:['adaptation','people'],queryFn:()=>request<{items:{id:string;full_name:string}[]}>('/employees?limit=100')});
  const versions=useQuery({queryKey:['adaptation','versions',history],enabled:!!history,queryFn:()=>request<{version:number;content:Template['content']}[]>(base+'/templates/'+history+'/versions')});
  const mutation=useMutation({
    mutationFn:({path,body,method}:{path:string;body:object;method?:string})=>request(base+path,body,method),
    onSuccess:async()=>{setEditor(undefined);await cache.invalidateQueries({queryKey:['adaptation']});await cache.invalidateQueries({queryKey:['development']});},
  });
  function open(template?:Template,copy=false) {
    const values=template?structuredClone(template):{active:true,content:{title:'',stages:[]}};
    if(copy) {Object.assign(values,{position_id:undefined,department_id:undefined});}
    setEditor(template && !copy?template:true);
    form.resetFields();form.setFieldsValue(values);mutation.reset();
  }
  const error=mutation.error||templates.error||hires.error||positions.error||departments.error;
  return <Space direction="vertical" style={{width:'100%'}}>
    {error && <Alert type="error" message={error.message}/>}
    <Card title="Шаблоны адаптации" extra={<Button type="primary" onClick={()=>open()}>Создать шаблон</Button>}>
      <Table<Template> rowKey="id" loading={templates.isPending} dataSource={templates.data} locale={{emptyText:'Шаблонов нет'}} columns={[
        {title:'Название',render:(_,row)=>row.content.title},
        {title:'Должность',render:(_,row)=>positions.data?.find(p=>p.id===row.position_id)?.name??row.position_id},
        {title:'Подразделение',render:(_,row)=>departments.data?.find(d=>d.id===row.department_id)?.name||(row.department_id??'Все подразделения')},
        {title:'Версия',dataIndex:'version'},
        {title:'Доступность',render:(_,row)=>row.active?'Действует':'Отключён'},
        {title:'Действия',render:(_,row)=><Space wrap>
          <Button onClick={()=>open(row)}>Изменить</Button>
          <Button onClick={()=>open(row,true)}>Создать копию</Button>
          <Button onClick={()=>setHistory(row.id)}>Версии</Button>
        </Space>},
      ]}/>
    </Card>
    <Card title="Результаты назначения адаптации" extra={<Button onClick={()=>void hires.refetch()}>Обновить</Button>}>
      <Table<Hire> rowKey="hire_id" loading={hires.isPending} dataSource={hires.data} locale={{emptyText:'Приёмов нет'}} columns={[
        {title:'Сотрудник',render:(_,row)=>people.data?.items.find(p=>p.id===row.employee_id)?.full_name??row.employee_id},
        {title:'Дата приёма',render:(_,row)=>formatInstantDate(row.hired_at,timeZone)},
        {title:'Должность',render:(_,row)=>positions.data?.find(p=>p.id===row.position_id)?.name??'Не указана'},
        {title:'Статус',render:(_,row)=>({assigned:'Назначен',inactive:'Приём не действует',no_template:'Шаблон не найден'} as Record<string,string>)[row.state]},
        {title:'Действия',render:(_,row)=>row.plan_id?<Button onClick={()=>openPlan(row.plan_id!)}>Открыть ПА</Button>:
          <Button loading={mutation.isPending} onClick={()=>mutation.mutate({path:'/hires/'+row.hire_id+'/retry',body:{}})}>Повторить подбор</Button>},
      ]}/>
    </Card>
    <Modal open={!!editor} title={editor===true?'Новый шаблон адаптации':'Версия шаблона адаптации'} width={720} footer={null} onCancel={()=>setEditor(undefined)}>
      {mutation.error && <Alert type="error" message={mutation.error.message}/>}
      <Form form={form} layout="vertical" onFinish={values=>mutation.mutate({
        path:'/templates'+(editor && editor!==true?'/'+editor.id:''),
        body:{position_id:values.position_id,department_id:values.department_id,active:values.active,content:values.content,expected_version:editor && editor!==true?editor.version:0},
        method:editor===true?'POST':'PUT',
      })}>
        <Form.Item name="position_id" label="Кадровая должность — Обязательное поле" rules={required}><Select disabled={editor!==true} showSearch optionFilterProp="label" options={positions.data?.map(p=>({value:p.id,label:p.name}))}/></Form.Item>
        <Form.Item name="department_id" label="Подразделение"><Select disabled={editor!==true} allowClear options={departments.data?.map(d=>({value:d.id,label:d.name}))}/></Form.Item>
        <Form.Item name="active" valuePropName="checked"><Checkbox>Использовать при приёме</Checkbox></Form.Item>
        <Form.Item name={['content','title']} label="Название — Обязательное поле" rules={required}><Input maxLength={300}/></Form.Item>
        <Form.List name={['content','stages']}>{(stages,actions)=><>
          {stages.map(stage=><Card key={stage.key} size="small" title="Этап" extra={<Button onClick={()=>actions.remove(stage.name)}>Убрать этап</Button>}>
            <Form.Item name={[stage.name,'title']} label="Название этапа" rules={required}><Input/></Form.Item>
            <Form.Item name={[stage.name,'due_days']} label="Срок этапа в днях от приёма" rules={required}><InputNumber min={0} max={3650} precision={0}/></Form.Item>
            <Form.List name={[stage.name,'tasks']}>{(tasks,taskActions)=><>
              {tasks.map(task=><Card key={task.key} size="small" title="Мероприятие" extra={<Button onClick={()=>taskActions.remove(task.name)}>Убрать мероприятие</Button>}>
                <Form.Item name={[task.name,'title']} label="Название мероприятия" rules={required}><Input/></Form.Item>
                <Form.Item name={[task.name,'instructions']} label="Инструкции"><Input.TextArea/></Form.Item>
                <Form.Item name={[task.name,'due_days']} label="Срок мероприятия в днях от приёма" rules={required}><InputNumber min={0} max={3650} precision={0}/></Form.Item>
                <Form.Item name={[task.name,'weight']} label="Вес" rules={required}><InputNumber min={1} max={1000000} precision={0}/></Form.Item>
                <Form.Item name={[task.name,'responsible']} label="Ответственный" rules={required}><Select options={[{value:'employee',label:'Сотрудник'},{value:'manager',label:'Руководитель'}]}/></Form.Item>
                <Form.Item name={[task.name,'requires_review']} valuePropName="checked"><Checkbox>Требуется проверка руководителя</Checkbox></Form.Item>
                <Form.Item name={[task.name,'links']} label="Материалы"><Select mode="tags"/></Form.Item>
              </Card>)}
              <Button onClick={()=>taskActions.add({title:'',instructions:'',due_days:0,weight:1,responsible:'employee',requires_review:false,links:[]})}>Добавить мероприятие</Button>
            </>}</Form.List>
          </Card>)}
          <Button onClick={()=>actions.add({title:'',due_days:0,tasks:[]})}>Добавить этап</Button>
        </>}</Form.List>
        <Button type="primary" htmlType="submit" loading={mutation.isPending}>Сохранить шаблон</Button>
      </Form>
    </Modal>
    <Modal open={!!history} title="Версии шаблона адаптации" footer={null} onCancel={()=>setHistory(undefined)}>
      {versions.error && <Alert type="error" message={versions.error.message}/>}
      <Table rowKey="version" loading={versions.isPending} dataSource={versions.data} columns={[
        {title:'Версия',dataIndex:'version'},{title:'Название',render:(_,row)=>row.content.title},{title:'Этапов',render:(_,row)=>row.content.stages.length},
      ]}/>
    </Modal>
  </Space>;
}
