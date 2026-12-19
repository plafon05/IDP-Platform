const assert = require('node:assert/strict');
const { randomUUID } = require('node:crypto');
const { chromium } = require('playwright');
const { setup, until } = require('./stage8-analytics.cjs');

const { signIn } = require('./browser-signin.cjs');

async function links(page, labels) {
  for (const name of labels) await page.getByRole('link',{name,exact:true}).waitFor();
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
    await links(staff,['Мой профиль','Компетенции','Мой ИПР','Обучение','Уведомления']);
    assert.equal(await staff.getByRole('link',{name:'Аналитика',exact:true}).count(),0);
    assert.equal(await staff.getByRole('link',{name:'Кадровый резерв',exact:true}).count(),0);
    await staff.getByRole('link',{name:'Компетенции',exact:true}).click();
    await staff.getByText('ИПР и адаптация',{exact:true}).waitFor();
    await staff.getByRole('link',{name:'План адаптации',exact:true}).first().waitFor();
    await staff.getByRole('link',{name:'Обучение',exact:true}).click();
    await staff.getByText('Назначенные тесты',{exact:true}).waitFor();
    await staff.goto(fixture.origin + '/analytics');
    await staff.getByText('Нет доступа к разделу',{exact:true}).waitFor();
    await staff.goto(fixture.origin + '/plans/' + fixture.plan);
    await staff.getByRole('button',{name:'История ПА',exact:true}).waitFor();
    await staff.setViewportSize({width:390,height:844});
    await staff.getByRole('button',{name:'Открыть меню',exact:true}).click();
    await staff.getByRole('dialog').getByRole('link',{name:'Мой ИПР',exact:true}).click();
    await staff.getByRole('heading',{name:'Мой ИПР',exact:true}).waitFor();
    assert(await staff.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await staff.close();

    const manager=await browser.newPage();
    await signIn(manager,fixture.origin,fixture.manager);
    await links(manager,['Команда','Оценка','Планы развития','ИПР команды','Аналитика']);
    await manager.getByRole('link',{name:'ИПР команды',exact:true}).click();
    await manager.getByRole('link',{name:/Проверка аналитики/}).first().waitFor();
    const assessment = fixture.origin + '/assessment/' + fixture.participant.id;
    await manager.goto(assessment);
    await manager.getByRole('heading',{name:'Оценка компетенций',exact:true}).waitFor();
    await manager.getByRole('tab',{name:'История оценок',exact:true}).click();
    const historyUrl=manager.url();
    assert.match(historyUrl, /view=history/);
    await manager.reload();
    await manager.getByRole('tab',{name:'История оценок',selected:true}).waitFor();
    assert.equal(manager.url(),historyUrl);
    await manager.getByRole('link',{name:'Аналитика',exact:true}).click();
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
    await links(hr,['Сотрудники','Оргструктура','Компетенции','Карьерные профили','Адаптация','Кадровый резерв','Аналитика','Интеграции']);
    await hr.getByRole('link',{name:'Кадровый резерв',exact:true}).click();
    await hr.getByRole('button',{name:'Настроить критерии',exact:true}).waitFor();
    await hr.getByRole('combobox',{name:'Целевой профиль',exact:true}).click();
    await hr.getByText(fixture.reserve.name,{exact:true}).click();
    await hr.getByText('Соответствует критериям',{exact:true}).first().waitFor();
    await hr.getByRole('row').filter({hasText:'Соответствует критериям'}).first().getByRole('button',{name:'История',exact:true}).click();
    const log=hr.getByRole('dialog',{name:'История резерва'});
    await log.getByText('Основание включения',{exact:true}).first().waitFor();
    await log.getByText('Основание исключения',{exact:true}).waitFor();
    await log.getByRole('button',{name:/close|закрыть/i}).click();
    await log.waitFor({state:'hidden'});
    await hr.getByRole('link',{name:'Компетенции',exact:true}).click();
    const existing = hr.getByRole('main').getByRole('row').getByRole('link').first();
    await existing.click();
    assert.match(hr.url(), /competency=/);
    await hr.reload();
    await hr.getByRole('columnheader',{name:'Уровень',exact:true}).waitFor();
    await hr.getByRole('button',{name:'Добавить компетенцию',exact:true}).click();
    const edit=hr.getByRole('dialog',{name:'Новая компетенция'});
    const name='Компетенция Chromium '+randomUUID().slice(0,8);
    await edit.getByLabel('Название компетенции',{exact:true}).fill(name);
    await edit.getByLabel('Группа',{exact:true}).press('ArrowDown');
    await edit.getByLabel('Группа',{exact:true}).press('Enter');
    await edit.getByLabel('Описание уровня 1',{exact:true}).fill('Выполняет с поддержкой');
    await edit.getByLabel('Описание уровня 2',{exact:true}).fill('Выполняет самостоятельно');
    await edit.getByRole('button',{name:'Сохранить компетенцию',exact:true}).click();
    await edit.waitFor({state:'hidden'});
    const search = hr.getByLabel('Поиск компетенции',{exact:true});
    await search.fill(name);
    await search.press('Enter');
    await hr.getByRole('link',{name,exact:true}).click();
    await hr.getByRole('cell',{name:'Выполняет самостоятельно',exact:true}).waitFor();
    console.log('Chromium: employee, manager and HR menus, composite profile, scoped analytics, XLSX download and decision history passed');
  } finally { await browser.close(); }
}
run().catch(error=>{console.error(error);process.exitCode=1;});
