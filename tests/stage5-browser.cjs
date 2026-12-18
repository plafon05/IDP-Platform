const {chromium}=require('playwright');
const {readFile}=require('node:fs/promises');
const {randomUUID}=require('node:crypto');
const assert=require('node:assert/strict');
const {setTimeout:wait}=require('node:timers/promises');
const day = offset => new Date(Date.now() + offset * 86400000).toISOString().slice(0,10);
(async()=>{
 const f=JSON.parse(await readFile(process.env.STAGE5_FIXTURE || '/tmp/idp-stage5-fixture.json','utf8'));
 const root=JSON.parse(await readFile(process.env.STAGE5_HR_CREDENTIALS || '/tmp/idp-stage5-root.json','utf8'));
 const suffix=randomUUID().slice(0,8),password=randomUUID(),email='browser5-'+suffix+'@example.test';
 assert.equal(root.origin, f.origin, 'Use fixtures from the same isolated stack');
 const authWindow = 60000;
 async function api(path,body,token,expected=200){
  for (let attempt = 0; ; attempt++) {
   const response=await fetch(f.origin+'/api/v1'+path,{
    method:body?'POST':'GET',
    headers:{Origin:f.origin,'Content-Type':'application/json',...(token&&{Authorization:'Bearer '+token})},
    body:body&&JSON.stringify(body),
   });
   const data=response.status===204?null:await response.json();
   if (response.status === 429 && path.startsWith('/auth/') && attempt === 0) {
    console.log(path + ' limited; waiting for the authentication window');
    await wait(authWindow);
    continue;
   }
   assert.equal(response.status,expected,path+' '+data?.code);
   return data;
  }
 }
 const login=await api('/auth/login',{email:root.email,password:root.password});
 await api('/employees',{full_name:'Браузер '+suffix,email,roles:['employee'],manager_id:f.manager.id,active:true},login.access_token);
 let activated=false;
 for(let i=0;i<45;i++){
  const {messages}=await(await fetch(f.mailpit+'/api/v1/messages')).json();
  const msg=messages.find(m=>m.To.some(t=>t.Address===email));
  if(msg){const detail=await(await fetch(f.mailpit+'/api/v1/message/'+msg.ID)).json();await api('/auth/activate',{token:detail.Text.match(/activate#token=([A-Za-z0-9_-]+)/)[1],password},null,204);activated=true;break}
  await wait(1000);
 }
 assert(activated);
 const browser=await chromium.launch({headless:true});
 let observed;
 try{
  const manager=await browser.newPage(),employee=await browser.newPage();observed=employee;
  async function enter(page,email,password,role){
   observed=page;
   for (let attempt = 0; attempt < 2; attempt++) {
    await page.goto(f.origin);
    await page.getByLabel('Электронная почта',{exact:true}).fill(email);
    await page.getByLabel('Пароль',{exact:true}).fill(password);
    const [response] = await Promise.all([
     page.waitForResponse(r => new URL(r.url()).pathname === '/api/v1/auth/login'),
     page.getByRole('button',{name:'Войти',exact:true}).click(),
    ]);
    if (response.status() === 429 && attempt === 0) {
     console.log(role + ' browser login limited; waiting for the authentication window');
     await wait(authWindow);
     continue;
    }
    assert.equal(response.status(), 200, role + ' browser login');
    break;
   }
   await page.getByRole('button',{name:'Мой профиль',exact:true}).waitFor();
  }
  await enter(manager,f.manager.email,f.manager.password,'Manager');
  await manager.getByRole('button',{name:'Планы развития',exact:true}).click();
  await manager.getByRole('button',{name:'Создать ПР',exact:true}).click();
  const name='Программа браузера '+suffix;
  let dialog=manager.getByRole('dialog');
  await dialog.getByLabel('Название — Обязательное поле',{exact:true}).fill(name);
  await dialog.getByRole('button',{name:'Добавить этап',exact:true}).click();
  await dialog.getByLabel('Название этапа — Обязательное поле',{exact:true}).fill('Этап браузера');
  await dialog.getByRole('button',{name:'Добавить задание',exact:true}).click();
  await dialog.getByLabel('Задание — Обязательное поле',{exact:true}).fill('Практика браузера');
  await dialog.getByLabel('Срок задания (обязателен для назначения)',{exact:true}).fill(day(30));
  await dialog.getByRole('checkbox',{name:'Требуется подтверждение руководителя',exact:true}).check();
  await dialog.getByRole('button',{name:'Сохранить',exact:true}).click();
  await dialog.waitFor({state:'hidden'});
  const row=manager.getByRole('row').filter({hasText:name});
  await row.getByRole('button',{name:'Опубликовать',exact:true}).click();
  await row.getByText('Общая библиотека',{exact:true}).waitFor();
  await manager.getByRole('button',{name:'ИПР команды',exact:true}).click();
  await manager.getByRole('button',{name:'Создать ИПР',exact:true}).click();
  dialog=manager.getByRole('dialog');
  await dialog.getByLabel('Сотрудник — Обязательное поле',{exact:true}).click();
  await manager.getByText('Браузер '+suffix,{exact:true}).click();
  await dialog.getByLabel('Источник программы',{exact:true}).click();
  await manager.getByText(name+' · v2',{exact:true}).click();
  await dialog.getByLabel('Начало — Обязательное поле',{exact:true}).fill(day(-3));
  await dialog.getByLabel('Окончание — Обязательное поле',{exact:true}).fill(day(30));
  await dialog.getByRole('button',{name:'Сохранить',exact:true}).click();
  await dialog.waitFor({state:'hidden'});
  await manager.getByRole('button',{name,exact:true}).click();
  await manager.getByRole('button',{name:'Назначить',exact:true}).click();
  await enter(employee,email,password,'Employee');
  await employee.getByRole('button',{name:'Мой ИПР',exact:true}).click();
  await employee.getByRole('button',{name,exact:true}).click();
  await employee.getByRole('button',{name:'Отправить результат',exact:true}).click();
  dialog=employee.getByRole('dialog');
  await dialog.getByLabel('Результат или комментарий к решению',{exact:true}).fill('Практика выполнена');
  await dialog.getByRole('button',{name:'Сохранить результат',exact:true}).click();
  await dialog.waitFor({state:'hidden'});
  await employee.getByText(/Прогресс 0\.00%/).waitFor();
  observed=manager;
  await manager.reload();
  await manager.getByRole('button',{name:'ИПР команды',exact:true}).click();
  await manager.getByRole('button',{name,exact:true}).click();
  await manager.getByRole('button',{name:'Проверить результат',exact:true}).click();
  dialog=manager.getByRole('dialog');
  await dialog.getByLabel('Результат или комментарий к решению',{exact:true}).fill('Подтверждено');
  await dialog.getByRole('button',{name:'Сохранить результат',exact:true}).click();
  await dialog.waitFor({state:'hidden'});
  await manager.getByText(/Выполняется · Версия .*Прогресс 100\.00%/).waitFor();
  await manager.getByRole('button',{name:'Завершить ИПР',exact:true}).click();
  await manager.getByText(/Завершён · Версия .*Прогресс 100\.00%/).waitFor();
  await manager.getByRole('button',{name:'История ИПР',exact:true}).click();
  const history = manager.getByRole('dialog',{name:'История и сохранённые основания'});
  await history.getByRole('columnheader',{name:'Время ('+(process.env.STAGE5_TIME_ZONE || 'UTC')+')',exact:true}).waitFor();
  console.log('Stage 5 Chromium: program, independent plan, assignment, submission, review and explicit completion passed');
 }catch(error){if(observed)console.error((await observed.locator('.ant-typography').allTextContents()).filter(t=>t.includes('Прогресс')).join(' / '));throw error}finally{await browser.close()}
})().catch(error=>{console.error(error.message);process.exit(1)});
