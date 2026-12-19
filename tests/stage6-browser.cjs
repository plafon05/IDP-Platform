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
    await editor.getByRole('button',{name:'Сохранить',exact:true}).click();
    await editor.waitFor({state:'hidden'});
    await manager.getByRole('combobox',{name:'Раздел'}).press('ArrowDown');
    await manager.getByText('Личный архив',{exact:true}).click();
    const [published] = await Promise.all([
      manager.waitForResponse(response => response.request().method() === 'PUT' && response.url().includes('/api/v1/talent/tests/')),
      manager.getByRole('row').filter({hasText:title}).first().getByRole('button',{name:'Опубликовать',exact:true}).click(),
    ]);
    assert.equal(published.status(),200,'Publication of the test version');
    await manager.getByRole('row').filter({hasText:title}).first().getByRole('button',{name:'Снять с публикации',exact:true}).waitFor();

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
