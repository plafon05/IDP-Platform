/* Run with NODE_PATH pointing to a temporary Playwright installation. */
const { chromium } = require('playwright');
const fs = require('node:fs/promises');
const crypto = require('node:crypto');
const assert = require('node:assert/strict');

(async () => {
  const base = 'http://localhost:8081';
  const credentials = JSON.parse(await fs.readFile('/tmp/idp-test-credentials.json','utf8'));
  const browser = await chromium.launch({ headless: true });
  const context = await browser.newContext();
  const page = await context.newPage();
  const errors = [];
  let token = '';
  let rootEmployee = '';
  page.on('pageerror', error => errors.push(error.message));
  page.on('request', request => {
    if (request.url().endsWith('/api/v1/me')) token = request.headers()['authorization'] || '';
  });
  async function login(email,password) {
    await page.getByLabel('Электронная почта',{exact:true}).fill(email);
    await page.getByLabel('Пароль',{exact:true}).fill(password);
    await page.getByRole('button',{name:'Войти',exact:true}).click();
    await page.getByRole('button',{name:'Мой профиль',exact:true}).waitFor({timeout:15000});
  }
  try {
    await page.goto(base);
    await login(credentials.email,credentials.password);
    rootEmployee = await page.evaluate(async auth => (await (await fetch('/api/v1/me',{headers:{Authorization:auth}})).json()).employee_id,token);
    await page.getByRole('button',{name:'Сотрудники',exact:true}).click();
    await page.getByRole('button',{name:'Создать сотрудника',exact:true}).click();
    const suffix = crypto.randomBytes(5).toString('hex');
    const email = 'browser-'+suffix+'@example.test';
    await page.getByLabel('ФИО — Обязательное поле',{exact:true}).fill('Проверка браузера '+suffix);
    await page.getByLabel('Электронная почта — Обязательное поле',{exact:true}).fill(email);
    await page.getByLabel('Должность',{exact:true}).fill('Инженер');
    await page.getByRole('button',{name:'Создать и отправить активацию',exact:true}).click();
    await page.getByRole('cell',{name:email,exact:true}).waitFor();
    await page.getByRole('button',{name:'Выйти',exact:true}).click();
    await page.getByRole('button',{name:'Войти',exact:true}).waitFor();
    let activation;
    for (let attempt=0;attempt<60;attempt++) {
      const messages = await (await fetch('http://localhost:8026/api/v1/messages')).json();
      const match = messages.messages.find(message => message.To.some(to => to.Address === email));
      if (match) {
        const message = await (await fetch('http://localhost:8026/api/v1/message/'+match.ID)).json();
        activation = message.Text.match(/http:\/\/localhost:8081\/activate#token=[A-Za-z0-9_-]+/)[0];
        break;
      }
      await new Promise(resolve => setTimeout(resolve,1000));
    }
    assert(activation,'activation mail missing');
    await page.goto(activation);
    assert.equal(await page.evaluate(() => location.hash),'','activation fragment must be removed');
    const password = crypto.randomBytes(24).toString('base64url');
    await page.getByLabel('Пароль — от 12 до 128 символов',{exact:true}).fill(password);
    await page.getByRole('button',{name:'Подтвердить',exact:true}).click();
    await page.getByText('Данные сохранены. Войдите в аккаунт.',{exact:true}).waitFor();
    await page.getByRole('link',{name:'Перейти ко входу'}).click();
    await login(email,password);
    await page.getByText(email,{exact:true}).waitFor();
    assert.equal(await page.getByRole('button',{name:'Сотрудники',exact:true}).count(),0);
    assert.equal(await page.getByRole('button',{name:'Оргструктура',exact:true}).count(),0);
    const denial = await page.evaluate(async ({auth,id}) => {
      const response = await fetch('/api/v1/employees/'+id,{headers:{Authorization:auth}});
      const data=await response.json();
      return {status:response.status,correlation:data.correlation_id,header:response.headers.get('X-Request-ID')};
    },{auth:token,id:rootEmployee});
    assert.equal(denial.status,403);
    assert.equal(denial.correlation,denial.header);
    assert.deepEqual(errors,[]);
    await page.screenshot({path:'/tmp/idp-stage2-browser.png',fullPage:true});
    await page.getByRole('button',{name:'Выйти',exact:true}).click();
    console.log('Browser HR creation -> Mailpit -> activation -> employee login -> access denial passed');
  } finally { await browser.close(); }
})().catch(error=>{console.error(error.message);process.exit(1)});
