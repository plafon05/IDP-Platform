const {chromium}=require('playwright');
const {readFile}=require('node:fs/promises');
const {randomUUID}=require('node:crypto');
const assert=require('node:assert/strict');
const {setTimeout:wait}=require('node:timers/promises');
const day = offset => new Date(Date.now() + offset * 86400000).toISOString().slice(0,10).split('-').reverse().join('.');
async function enterDate(field, offset) {
 await field.fill(day(offset));
 await field.press('Tab');
}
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
   await page.getByRole('link',{name:'Мой профиль',exact:true}).waitFor();
  }
  await enter(manager,f.manager.email,f.manager.password,'Manager');
  await manager.getByRole('link',{name:'Планы развития',exact:true}).click();
  await manager.getByRole('button',{name:'Создать ПР',exact:true}).click();
  const name='Программа браузера '+suffix;
  let dialog=manager.getByRole('dialog');
  await dialog.getByLabel('Название — Обязательное поле',{exact:true}).fill(name);
  await dialog.getByRole('button',{name:'Добавить этап',exact:true}).click();
  await dialog.getByLabel('Название этапа — Обязательное поле',{exact:true}).fill('Этап браузера');
  await dialog.getByRole('button',{name:'Добавить задание',exact:true}).click();
  await dialog.getByLabel('Задание — Обязательное поле',{exact:true}).fill('Практика браузера');
  await enterDate(dialog.getByLabel('Срок задания (обязателен для назначения)',{exact:true}), 30);
  await dialog.getByRole('checkbox',{name:'Требуется подтверждение руководителя',exact:true}).check();
  await dialog.getByRole('button',{name:'Сохранить',exact:true}).click();
  await dialog.waitFor({state:'hidden'});
  const row=manager.getByRole('row').filter({hasText:name});
  await row.getByRole('button',{name:'Редактировать ПР',exact:true}).click();
  await manager.getByRole('dialog',{name:'Программа развития'}).getByLabel('Название — Обязательное поле',{exact:true}).fill(name+' (черновик)');
  await manager.getByRole('dialog',{name:'Программа развития'}).getByRole('button',{name:'Сохранить',exact:true}).click();
  await manager.getByRole('dialog',{name:'Программа развития'}).waitFor({state:'hidden'});
  await row.getByRole('button',{name:'Опубликовать',exact:true}).click();
  const publish=manager.getByRole('dialog',{name:'Публикация версии ПР'});
  await publish.getByRole('combobox',{name:'Версия ПР для публикации'}).press('ArrowDown');
  await manager.locator('.ant-select-dropdown:visible').getByText('Версия 1 · '+name,{exact:true}).click();
  await publish.getByRole('button',{name:'Опубликовать',exact:true}).click();
  await publish.waitFor({state:'hidden'});
  await row.getByText('Общая библиотека',{exact:true}).waitFor();
  await row.getByRole('button',{name:'Удалить',exact:true}).click();
  const deletion=manager.getByRole('dialog',{name:'Удалить «'+name+' (черновик)»?'});
  await deletion.getByRole('button',{name:'Удалить',exact:true}).waitFor();
  await deletion.getByRole('button',{name:'Отмена',exact:true}).click();
  await row.getByRole('link',{name:name+' (черновик)',exact:true}).click();
  assert.match(manager.url(), /\/programs\/[^/]+$/);
  await manager.reload();
  await manager.getByText('Практика браузера',{exact:true}).waitFor();
  await manager.getByRole('link',{name:'ИПР команды',exact:true}).click();
  await manager.getByRole('button',{name:'Создать ИПР',exact:true}).click();
  dialog=manager.getByRole('dialog');
  await dialog.getByLabel('Сотрудник — Обязательное поле',{exact:true}).fill(suffix);
  await manager.getByText('Браузер '+suffix,{exact:true}).click();
  await dialog.getByLabel('Источник программы',{exact:true}).press('ArrowDown');
  await manager.locator('.ant-select-dropdown:visible').getByText(name+' (черновик)',{exact:true}).click();
  await dialog.getByLabel('Версия ПР — Обязательное поле',{exact:true}).press('ArrowDown');
  await manager.locator('.ant-select-dropdown:visible').getByText('Версия 1 · '+name,{exact:true}).click();
  await enterDate(dialog.getByLabel('Начало — Обязательное поле',{exact:true}), -3);
  await enterDate(dialog.getByLabel('Окончание — Обязательное поле',{exact:true}), 30);
  await dialog.getByRole('button',{name:'Сохранить',exact:true}).click();
  await dialog.waitFor({state:'hidden'});
  await manager.getByRole('heading',{name,exact:true}).waitFor();
  await manager.getByRole('button',{name:'Назначить',exact:true}).click();
  await enter(employee,email,password,'Employee');
  await employee.getByRole('link',{name:'Мой профиль',exact:true}).click();
  const profile=employee.getByRole('main');
  const [savedAvatar]=await Promise.all([
    employee.waitForResponse(response=>response.request().method()==='PUT' && new URL(response.url()).pathname==='/api/v1/me/avatar'),
    profile.locator('input[type="file"]').setInputFiles({name:'avatar.png',mimeType:'image/png',buffer:Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNgSPoPAAHHAWKAn5TOAAAAAElFTkSuQmCC','base64')}),
  ]);
  assert.equal(savedAvatar.status(),204);
  await profile.getByRole('img',{name:/Аватар Браузер/}).waitFor();
  await employee.getByRole('link',{name:'Мой ИПР',exact:true}).click();
  await employee.getByRole('link',{name,exact:true}).click();
  await employee.getByRole('link',{name:'Отправить результат',exact:true}).click();
  assert.match(employee.url(), /\/plans\/[^/]+\/tasks\/[^/]+$/);
  await employee.getByLabel('Описание результата',{exact:true}).fill('Практика выполнена');
  await employee.getByRole('button',{name:'Сохранить результат',exact:true}).click();
  await employee.getByText('На проверке',{exact:true}).waitFor();
  await employee.goBack();
  await employee.getByText('0 %',{exact:true}).waitFor();
  await employee.goForward();
  await employee.getByRole('heading',{name:'Практика браузера',exact:true}).waitFor();
  await employee.getByRole('button',{name:'История задания',exact:true}).click();
  const taskHistory=employee.getByRole('dialog',{name:/История задания/});
  await taskHistory.getByText('Получение результата',{exact:true}).waitFor();
  await taskHistory.locator('.ant-modal-close').click();
  observed=manager;
  const planUrl=manager.url();
  await manager.reload();
  assert.equal(manager.url(),planUrl);
  await manager.getByRole('link',{name:'Проверить результат',exact:true}).click();
  await manager.getByLabel('Комментарий к решению',{exact:true}).fill('Подтверждено');
  await manager.getByRole('button',{name:'Сохранить результат',exact:true}).click();
  await manager.getByText('Выполнено',{exact:true}).waitFor();
  await manager.getByRole('link',{name:'К плану',exact:true}).click();
  await manager.getByText('100 %',{exact:true}).waitFor();
  await manager.getByText('Выполняется',{exact:true}).waitFor();
  await manager.getByRole('button',{name:'Завершить ИПР',exact:true}).click();
  await manager.getByText('Завершён',{exact:true}).first().waitFor();
  await manager.getByRole('button',{name:'История ИПР',exact:true}).click();
  const history = manager.getByRole('dialog',{name:'История и сохранённые основания'});
  await history.getByRole('columnheader',{name:'Время',exact:true}).waitFor();
  await history.getByText(new RegExp(process.env.STAGE5_TIME_ZONE || 'UTC')).first().waitFor();
  const outsider=await browser.newPage();
  await enter(outsider,f.employee.email,f.employee.password,'Outsider');
  const denied=outsider.waitForResponse(response => response.url().endsWith('/api/v1/development' + new URL(planUrl).pathname));
  await outsider.goto(planUrl);
  assert.equal((await denied).status(),403);
  await outsider.getByText('План недоступен',{exact:true}).waitFor();
  assert.equal(await outsider.getByRole('heading',{name,exact:true}).count(),0);

  console.log('Stage 5 Chromium: program, independent plan, assignment, submission, review and explicit completion passed');
 }catch(error){if(observed)console.error((await observed.locator('.ant-typography').allTextContents()).filter(t=>t.includes('Прогресс')).join(' / '));throw error}finally{await browser.close()}
})().catch(error=>{console.error(error.message);process.exit(1)});
