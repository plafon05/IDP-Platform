/* Run only on the isolated LOCAL/OIDC Compose project described in README.md. */
const { chromium } = require('playwright');
const { readFile } = require('node:fs/promises');
const assert = require('node:assert/strict');
const app = 'http://localhost:8081';

(async () => {
  const browser = await chromium.launch({
    headless: true,
    args: process.env.STAGE3_FIXTURE_SPKI ? ['--ignore-certificate-errors-spki-list=' + process.env.STAGE3_FIXTURE_SPKI] : [],
  });
  try {
    if (process.argv[2] === 'bind') {
      const page = await browser.newPage();
      const credentials = JSON.parse(await readFile('/tmp/idp-test-credentials.json', 'utf8'));
      const identityResponse = page.waitForResponse(response => response.url() === app + '/api/v1/me' && response.ok());
      await page.goto(app);
      await page.getByLabel('Электронная почта', { exact: true }).fill(credentials.email);
      await page.getByLabel('Пароль', { exact: true }).fill(credentials.password);
      await page.getByRole('button', { name: 'Войти', exact: true }).click();
      const identity = await (await identityResponse).json();
      await page.getByRole('button', { name: 'Интеграции' }).click();
      await page.getByLabel('Тип сопоставления').press('ArrowDown');
      await page.getByText('Привязать аккаунт IAM', { exact: true }).click();
      await page.getByLabel('Subject из IAM').fill('fixture-linked');
      await page.getByLabel('UUID сотрудника').fill(identity.employee_id);
      await page.getByRole('button', { name: 'Сохранить сопоставление' }).click();
      await page.getByText('Операция принята').waitFor();
      const department = page.getByRole('row').filter({ hasText: 'Stage 3 Engineering' });
      await department.getByRole('button', { name: 'Создать новую запись' }).click();
      await department.waitFor({ state: 'detached' });
      await page.getByLabel('Тип сопоставления').press('ArrowDown');
      await page.getByText('Должность и квалификация HRIS', { exact: true }).click();
      await page.getByLabel('Код должности HRIS').fill('dev');
      await page.getByLabel('Код квалификации HRIS').fill('senior');
      await page.getByLabel('UUID профиля Talent').fill('f24e35d1-e5b8-4147-a892-98e57fefdb31');
      const mapped = page.waitForResponse(response => response.url() === app + '/api/v1/integrations/actions' && response.ok());
      await page.getByRole('button', { name: 'Сохранить сопоставление' }).click();
      await mapped;
      const employee = page.getByRole('row').filter({ hasText: 'Stage 3 HRIS Developer' });
      await employee.getByRole('button', { name: 'Создать новую запись' }).click();
      await employee.waitFor({ state: 'detached' });
      await page.getByRole('button', { name: 'Сотрудники', exact: true }).click();
      await page.getByRole('cell', { name: 'hris-developer@example.test', exact: true }).waitFor();
      console.log('HR bound the IAM identity and resolved HRIS records from LOCAL');
      return;
    }
    for (const [account, works] of [['Unlinked employee', false], ['Invalid nonce', false], ['Invalid state', false], ['Linked employee', true]]) {
      const context = await browser.newContext();
      try {
        const page = await context.newPage();
        await page.goto(app);
        await page.getByRole('button', { name: 'Войти через корпоративный IAM' }).click();
        await page.getByRole('link', { name: account, exact: true }).click();
        if (works) {
          await page.getByRole('button', { name: 'Интеграции' }).waitFor();
          assert.equal(await page.getByText('Сменить пароль', { exact: true }).count(), 0);
          assert.equal(await page.evaluate(() => location.search), '');
          const storage = await page.evaluate(() => Object.values(localStorage).concat(Object.values(sessionStorage)).join(''));
          assert(!storage.includes('access_token'));
          await page.getByRole('button', { name: 'Выйти', exact: true }).click();
          await page.getByRole('button', { name: 'Войти через корпоративный IAM' }).waitFor();
        } else {
          await page.getByText('Корпоративный вход не выполнен.', { exact: false }).waitFor();
          assert.equal(await page.getByRole('button', { name: 'Интеграции' }).count(), 0);
        }
      } finally {
        await context.close();
      }
    }
    console.log('OIDC browser flow passed, including PKCE, state, nonce and local identity enforcement');
  } finally {
    await browser.close();
  }
})().catch(error => { console.error(error); process.exitCode = 1; });
