const assert = require('node:assert/strict');
const { setTimeout: wait } = require('node:timers/promises');

async function signIn(page, origin, user) {
  await page.goto(origin);
  await page.getByLabel('Электронная почта', {exact:true}).fill(user.email);
  await page.getByLabel('Пароль', {exact:true}).fill(user.password);
  for (let attempt = 0; attempt < 2; attempt++) {
    const [response] = await Promise.all([
      page.waitForResponse(result => result.url() === origin+'/api/v1/auth/login'),
      page.getByRole('button', {name:'Войти', exact:true}).click(),
    ]);
    if (response.status() === 429 && attempt === 0) {
      const seconds = Number(response.headers()['retry-after']) || 60;
      await wait(seconds * 1000 + 200);
      continue;
    }
    assert.equal(response.status(), 200, 'Browser login failed');
    break;
  }
  await page.getByRole('button', {name:'Мой профиль', exact:true}).waitFor();
}

module.exports = { signIn };
