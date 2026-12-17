const assert = require('node:assert/strict');
const { chromium } = require('playwright');
const { setup, until } = require('./stage8-analytics.cjs');

async function signIn(page, origin, user) {
  await page.goto(origin);
  await page.getByLabel('Электронная почта',{exact:true}).fill(user.email);
  await page.getByLabel('Пароль').fill(user.password);
  await page.getByRole('button',{name:'Войти',exact:true}).click();
  await page.getByRole('button',{name:'Мой профиль',exact:true}).waitFor();
}

async function buttons(page, labels) {
  for (const name of labels) await page.getByRole('button',{name,exact:true}).waitFor();
}

async function run() {
  const { fixture,login } = await setup();
  const load = await login(fixture.participant);
  await until(async()=>{
    try {return await load('/talent/people/'+fixture.participant.id);}
    catch (error) {if (!error.message.includes('PROJECTION_PENDING')) throw error;return null;}
  },profile=>profile?.development.some(plan=>plan.plan_id===fixture.plan),'Employee revision reached Talent');
  const browser = await chromium.launch({headless:true});
  try {
    const staff=await browser.newPage();
    await signIn(staff,fixture.origin,fixture.participant);
    await buttons(staff,['Мой профиль','Компетенции','Мой ИПР','Обучение','Уведомления']);
    assert.equal(await staff.getByRole('button',{name:'Аналитика',exact:true}).count(),0);
    assert.equal(await staff.getByRole('button',{name:'Кадровый резерв',exact:true}).count(),0);
    await staff.getByRole('button',{name:'Компетенции',exact:true}).click();
    await staff.getByText('ИПР и адаптация',{exact:true}).waitFor();
    await staff.getByRole('button',{name:'План адаптации',exact:true}).first().waitFor();
    await staff.getByRole('button',{name:'Обучение',exact:true}).click();
    await staff.getByText('Назначенные тесты',{exact:true}).waitFor();
    await staff.close();

    const manager=await browser.newPage();
    await signIn(manager,fixture.origin,fixture.manager);
    await buttons(manager,['Команда','Оценка','Планы развития','ИПР команды','Аналитика']);
    await manager.getByRole('button',{name:'ИПР команды',exact:true}).click();
    await manager.getByRole('button',{name:/Проверка аналитики/}).first().waitFor();
    await manager.getByRole('button',{name:'Аналитика',exact:true}).click();
    await manager.getByText('Индивидуальные планы развития',{exact:true}).waitFor();
    const [queued]=await Promise.all([
      manager.waitForResponse(response=>response.url().endsWith('/api/v1/analytics/reports')&&
        response.request().method()==='POST'&&response.status()===202),
      manager.getByRole('button',{name:'Сформировать XLSX',exact:true}).click(),
    ]);
    const {job_id}=await queued.json();
    const request=manager.locator('tr[data-row-key="'+job_id+'"]').getByRole('button',{name:'Скачать XLSX',exact:true});
    await request.waitFor({timeout:45000});
    const [download]=await Promise.all([manager.waitForEvent('download'),request.click()]);
    assert.match(download.suggestedFilename(),/^analytics-.*\.xlsx$/);
    assert.equal(await download.failure(),null);
    await manager.close();

    const hr=await browser.newPage();
    await signIn(hr,fixture.origin,fixture.hr);
    await buttons(hr,['Сотрудники','Оргструктура','Компетенции','Карьерные профили','Адаптация','Кадровый резерв','Аналитика','Интеграции']);
    await hr.getByRole('button',{name:'Кадровый резерв',exact:true}).click();
    await hr.getByRole('button',{name:'Настроить критерии',exact:true}).waitFor();
    await hr.getByRole('combobox',{name:'Целевой профиль',exact:true}).click();
    await hr.getByText(fixture.reserve.name,{exact:true}).click();
    await hr.getByText('Соответствует критериям',{exact:true}).first().waitFor();
    await hr.getByRole('row').filter({hasText:'Соответствует критериям'}).first().getByRole('button',{name:'История',exact:true}).click();
    const log=hr.getByRole('dialog',{name:'История резерва'});
    await log.getByText('Основание включения',{exact:true}).first().waitFor();
    await log.getByText('Основание исключения',{exact:true}).waitFor();
    console.log('Chromium: employee, manager and HR menus, composite profile, scoped analytics, XLSX download and decision history passed');
  } finally { await browser.close(); }
}
run().catch(error=>{console.error(error);process.exitCode=1;});
