const assert=require('node:assert/strict');
const {randomUUID}=require('node:crypto');
const {readFile}=require('node:fs/promises');
const {chromium}=require('playwright');

const { signIn } = require('./browser-signin.cjs');

async function run() {
  const data=JSON.parse(await readFile(process.env.STAGE6_FIXTURE || '/tmp/idp-stage6-fixture.json','utf8'));
  const browser=await chromium.launch({headless:true});
  try {
    const manager=await browser.newPage();
    await signIn(manager,data.origin,data.manager);
    await manager.getByRole('link',{name:'Библиотека тестов'}).click();
    await manager.getByRole('button',{name:'Создать тест',exact:true}).click();
    const editor=manager.getByRole('dialog',{name:'Новый тест'});
    const title='Тест Chromium '+randomUUID().slice(0,8);
    await editor.getByLabel('Название — Обязательное поле').fill(title);
    await editor.getByRole('button',{name:'Добавить вопрос'}).click();
    await editor.getByLabel('Вопрос — Обязательное поле').fill('Проверить форму');
    await editor.getByLabel('Тип — Обязательное поле').press('ArrowDown');
    await manager.getByText('Свободный ответ',{exact:true}).click();
    const testsUrl = data.origin + '/api/v1/talent/tests';
    const [created] = await Promise.all([
      manager.waitForResponse(response => response.request().method() === 'POST' && response.url() === testsUrl),
      editor.getByRole('button',{name:'Сохранить',exact:true}).click(),
    ]);
    assert.equal(created.status(),200,'Creation of the private test');
    const draft = await created.json();
    assert.equal(draft.published,false);
    await editor.waitFor({state:'hidden'});

    const section = manager.getByRole('combobox',{name:'Раздел'});
    await section.press('ArrowDown');
    await manager.getByText('Личный архив',{exact:true}).click();
    const row = manager.getByRole('row').filter({has:manager.getByRole('cell',{name:title,exact:true})});
    await row.getByRole('button',{name:'Предпросмотр',exact:true}).click();
    const preview=manager.getByRole('dialog',{name:'Предпросмотр от лица сотрудника'});
    await preview.getByRole('button',{name:'Начать тест'}).click();
    await preview.getByLabel(/Проверить форму/).fill('Пробный ответ');
    await preview.getByRole('button',{name:'Отправить ответы'}).click();
    await preview.getByText('Предпросмотр завершён. Ответы не сохранены.').waitFor();
    await preview.locator('.ant-modal-close').click();
    await preview.waitFor({state:'hidden'});
    const publish = row.getByRole('button',{name:'Опубликовать',exact:true});
    await publish.waitFor();
    const archiveUrl = testsUrl + '?scope=archive&q=&page=1&page_size=20';
    await manager.route(archiveUrl, route => route.fulfill({status:503,json:{code:'UNAVAILABLE'}}),{times:1});
    const [published, archiveRefresh] = await Promise.all([
      manager.waitForResponse(response => response.request().method() === 'PUT' && response.url() === testsUrl + '/' + draft.id),
      manager.waitForResponse(response => response.url() === archiveUrl),
      publish.click(),
    ]);
    assert.equal(published.status(),200,'Publication of the test version');
    assert.deepEqual(await published.json(),{...draft,published:true,revision:draft.revision+1});
    assert.equal(archiveRefresh.status(),503,'Archive refresh failure was exercised');
    const unpublish = row.getByRole('button',{name:'Снять с публикации',exact:true});
    await unpublish.waitFor();

    await section.press('ArrowDown');
    await manager.getByText('Общая библиотека',{exact:true}).click();
    await unpublish.waitFor();

    const staff=await browser.newPage();
    await signIn(staff,data.origin,data.employee);
    assert.equal(await staff.getByRole('link',{name:'Библиотека тестов'}).count(),0);
    await staff.getByRole('link',{name:'Компетенции',exact:true}).click();
    await staff.getByRole('tab',{name:'Обучение и тесты'}).click();
    await staff.getByText('Назначенные тесты',{exact:true}).waitFor();
    await staff.getByText('Рекомендации по развитию',{exact:true}).waitFor();
    await staff.getByRole('link',{name:'Мой ИПР',exact:true}).click();
    await staff.getByRole('button',{name:'Уведомления о контрольных точках'}).click();
    const notices=staff.getByRole('dialog',{name:'Уведомления о контрольных точках'});
    await notices.getByRole('button',{name:'Открыть план',exact:true}).first().click();
    await staff.getByText('Контрольная точка достигнута',{exact:true}).waitFor();
    await staff.getByRole('button',{name:'Открыть тест',exact:true}).click();
    await staff.getByText('Тест проверен. Баллы: 9',{exact:true}).waitFor();
    console.log('Stage 6 Chromium: constructor, publication, assignments, recommendations and checkpoint notice passed');
  } finally {await browser.close();}
}
run().catch(error=>{console.error(error);process.exitCode=1;});
