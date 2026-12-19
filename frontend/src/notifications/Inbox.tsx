import { useDateTime } from '../shared/ui/dateTime';
import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Alert, Badge, Button, Card, Checkbox, Space, Table, Tabs } from 'antd';
import { Bell } from 'lucide-react';
import { Link, useNavigate } from 'react-router-dom';
import type { Request } from '../talent/api';

type Notice={id:number;category:string;kind:string;title:string;plan_id:string|null;created_at:string;read_at:string|null;mail_status:string|null};
type Listing={items:Notice[];unread:number;cursor:number};
type Preference={category:string;in_app:boolean;email:boolean;mandatory_in_app:boolean};
type OpenStream=(after:number,signal:AbortSignal)=>Promise<Response>;
const categories:Record<string,string>={plans:'Назначения планов',plan_status:'Изменения состояния планов',deadlines:'Сроки и просрочки',review:'Проверка заданий',checkpoints:'Контрольные точки',assessments:'Оценка компетенций'};

async function consumeStream(response:Response,accept:(frame:string)=>void){
  if(!response.ok || !response.body)throw new Error('Поток уведомлений недоступен');
  const stream=response.body.pipeThrough(new TextDecoderStream()).getReader();
  try{
    let buffer='';
    for(;;){
      const next=await stream.read();
      if(next.done)return;
      buffer+=next.value;
      let end=buffer.indexOf('\n\n');
      while(end>=0){
        accept(buffer.slice(0,end));buffer=buffer.slice(end+2);end=buffer.indexOf('\n\n');
      }
    }
  }finally{stream.releaseLock();}
}

export function useNotificationInbox({employee,admin,request,openStream,tab,visible}:{
  employee:string;admin:boolean;request:Request;openStream:OpenStream;tab:string;visible:boolean;
}){
  const navigate=useNavigate();
  const dateTime=useDateTime();
  const [connection,setConnection]=useState('connecting');
  const cache=useQueryClient();
  const inbox=useQuery({queryKey:['notifications',employee],queryFn:()=>request<Listing>('/notifications')});
  const active=inbox.isSuccess;
  const preferences=useQuery({queryKey:['notification-settings',employee],queryFn:()=>request<Preference[]>('/notifications/settings'),enabled:visible && tab==='settings'});
  const actions=useMutation({
    mutationFn:({path,body,method}:{path:string;body?:object;method:string})=>request(path,body,method),
    onSuccess:async()=>{await cache.invalidateQueries({queryKey:['notifications',employee]});await cache.invalidateQueries({queryKey:['notification-settings',employee]});},
  });
  useEffect(()=>{
    if(!active)return;
    const controller=new AbortController();
    const key=['notifications',employee];
    let cursor=cache.getQueryData<Listing>(key)?.cursor??0;
    let backoff=1500;
    async function reconnect(){
      while(!controller.signal.aborted){
        try{
          const response=await openStream(cursor,controller.signal);
          if(!response.ok)throw new Error('Сеанс уведомлений недоступен');
          if(controller.signal.aborted)return;
          setConnection('online');
          backoff=1500;
          await consumeStream(response,frame=>{
            const id=frame.split('\n').find(line=>line.startsWith('id: '));
            if(id){
              const next=Number(id.slice(4));
              if(Number.isSafeInteger(next) && next>cursor){cursor=next;void cache.invalidateQueries({queryKey:key});}
            }else if(frame.includes('event: refresh')){void cache.invalidateQueries({queryKey:key});}
          });
        }catch{
          if(!controller.signal.aborted){setConnection('offline');backoff=Math.min(backoff*2,15000);}
        }
        if(controller.signal.aborted)return;
        await new Promise<void>(resolve=>{
          const finish=()=>{window.clearTimeout(timer);controller.signal.removeEventListener('abort',finish);resolve();};
          const timer=window.setTimeout(finish,backoff);
          controller.signal.addEventListener('abort',finish,{once:true});
        });
      }
    }
    void reconnect();
    return ()=>controller.abort();
  },[active,cache,employee,openStream]);
  function mark(row:Notice){
    if(row.read_at===null) actions.mutate({path:'/notifications/'+row.id+'/read',method:'POST',body:{}});
  }
  const error=inbox.error||preferences.error||actions.error;
  const badge=<Badge count={inbox.data?.unread??0}><Link className="header-icon" to="/notifications"
    aria-label={`Уведомления · непрочитано ${inbox.data?.unread??0}`}><Bell size={18} aria-hidden="true" /></Link></Badge>;
  const panel=<Card>
      {error && <Alert type="error" message={error.message}/>}
      {connection==='offline' && <Alert type="info" message="Соединение восстанавливается. Сохранённые уведомления доступны."/>}
      <Tabs activeKey={tab} onChange={key=>navigate(key==='settings'?'/notifications/settings':'/notifications')} items={[
        {key:'inbox',label:'Входящие',children:<Table<Notice> rowKey="id" size="small" loading={inbox.isPending}
          dataSource={inbox.data?.items} locale={{emptyText:'Уведомлений нет'}} columns={[
            {title:'Уведомление',render:(_,row)=><Space direction="vertical" size={0}><span style={{fontWeight:row.read_at?400:600}}>{row.title}</span><span>{dateTime(row.created_at)}</span></Space>},
            {title:'Прочтение',render:(_,row)=>row.read_at?'Прочитано':'Новое'},
            {title:'Действия',render:(_,row)=><Space wrap>
              {!row.read_at && <Button onClick={()=>mark(row)}>Прочитано</Button>}
              {admin && row.kind === 'adaptation_template_missing' && <Link to="/adaptation-templates" onClick={()=>mark(row)}>Открыть адаптацию</Link>}
              {row.plan_id && <Link to={'/plans/'+row.plan_id} state={{from:'/notifications'}} onClick={()=>mark(row)}>Открыть план</Link>}
              {admin && row.mail_status==='failed' && <Button onClick={()=>actions.mutate({path:'/notifications/'+row.id+'/retry-email',method:'POST',body:{}})}>Повторить письмо</Button>}
            </Space>},
          ]}/>},
        {key:'settings',label:'Настройки',children:<Table<Preference> rowKey="category" size="small" pagination={false} loading={preferences.isPending} dataSource={preferences.data} columns={[
          {title:'Категория',render:(_,row)=>categories[row.category]},
          {title:'В приложении',render:(_,row)=><Checkbox aria-label={'В приложении · '+categories[row.category]} checked={row.in_app} disabled={row.mandatory_in_app||actions.isPending}
            onChange={event=>actions.mutate({path:'/notifications/settings',method:'PUT',body:{...row,in_app:event.target.checked}})}/>},
          {title:'По почте',render:(_,row)=><Checkbox aria-label={'По почте · '+categories[row.category]} checked={row.email} disabled={actions.isPending}
            onChange={event=>actions.mutate({path:'/notifications/settings',method:'PUT',body:{...row,email:event.target.checked}})}/>},
        ]}/>},
      ]}/>
  </Card>;
  return { badge, panel };
}
