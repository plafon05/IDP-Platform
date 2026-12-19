/* Run only on the isolated LOCAL/OIDC Compose project described in README.md. */
const { chromium } = require('playwright');
const { readFile } = require('node:fs/promises');
const assert = require('node:assert/strict');
const app = process.env.STAGE3_ORIGIN || 'http://localhost:8081';

(async () => {
  const browser = await chromium.launch({
    headless: true,
    args: process.env.STAGE3_FIXTURE_SPKI ? ['--ignore-certificate-errors-spki-list=' + process.env.STAGE3_FIXTURE_SPKI] : [],
  });
  try {
    if (process.argv[2] === 'bind') {
      const page = await browser.newPage();
      const credentials = JSON.parse(await readFile(process.env.STAGE3_CREDENTIALS || '/tmp/idp-test-credentials.json', 'utf8'));
      const loginResponse = page.waitForResponse(response => response.url() === app + '/api/v1/auth/login' && response.ok());
      const identityResponse = page.waitForResponse(response => response.url() === app + '/api/v1/me' && response.ok());
      await page.goto(app);
      await page.getByLabel('Электронная почта', { exact: true }).fill(credentials.email);
      await page.getByLabel('Пароль', { exact: true }).fill(credentials.password);
      await page.getByRole('button', { name: 'Войти', exact: true }).click();
      const identity = await (await identityResponse).json();
      const { access_token: token } = await (await loginResponse).json();
      async function post(path, data, status = 201) {
        const response = await page.request.post(app + '/api/v1' + path, {
          headers: { Origin: app, Authorization: 'Bearer ' + token }, data,
        });
        assert.equal(response.status(), status);
        return response.json();
      }
      const positionName = 'HRIS fixture position';
      await post('/positions', { name: positionName }, 200);
      const group = await post('/talent/groups', { name: 'HRIS fixture' });
      const competency = await post('/talent/competencies', {
        name: 'HRIS fixture skill', group_id: group.id, levels: ['Works with guidance', 'Works independently'],
      });
      await post('/talent/position-profiles', {
        name: 'HRIS fixture Developer', requirements: [{ competency_id: competency.id, level: 2 }],
      });
      await page.getByRole('link', { name: 'Интеграции' }).click();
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
      await page.getByLabel('Кадровая должность', { exact: true }).press('ArrowDown');
      await page.getByText(positionName, { exact: true }).click();
      await page.getByLabel('Профиль должности Talent').press('ArrowDown');
      await page.getByText('HRIS fixture Developer', { exact: true }).click();
      const mapped = page.waitForResponse(response => response.url() === app + '/api/v1/integrations/actions' && response.ok());
      await page.getByRole('button', { name: 'Сохранить сопоставление' }).click();
      await mapped;
      const employee = page.getByRole('row').filter({ hasText: 'Stage 3 HRIS Developer' });
      await employee.getByRole('button', { name: 'Создать новую запись' }).click();
      await employee.waitFor({ state: 'detached' });
      await page.getByRole('link', { name: 'Сотрудники', exact: true }).click();
      const imported = page.getByRole('row').filter({ hasText: 'hris-developer@example.test' });
      await imported.getByRole('link', { name: 'Профиль развития' }).click();
      for (let attempt = 0; attempt < 20; attempt++) {
        if (await page.getByText('Текущий профиль · HRIS fixture Developer · версия 1', { exact: true }).count()) break;
        await page.waitForTimeout(500);
        const refresh = page.getByRole('button', { name: 'Обновить', exact: true });
        if (await refresh.count()) await refresh.click();
      }
      await page.getByText('Текущий профиль · HRIS fixture Developer · версия 1', { exact: true }).waitFor();
      console.log('HR bound the IAM identity and checked the HRIS position mapping in Talent');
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
          await page.getByRole('link', { name: 'Интеграции' }).waitFor();
          assert.equal(await page.getByText('Сменить пароль', { exact: true }).count(), 0);
          assert.equal(await page.evaluate(() => location.search), '');
          const storage = await page.evaluate(() => Object.values(localStorage).concat(Object.values(sessionStorage)).join(''));
          assert(!storage.includes('access_token'));
          await page.getByRole('button', { name: 'Выйти', exact: true }).click();
          await page.getByRole('button', { name: 'Войти через корпоративный IAM' }).waitFor();
        } else {
          await page.getByText('Корпоративный вход не выполнен.', { exact: false }).waitFor();
          assert.equal(await page.getByRole('link', { name: 'Интеграции' }).count(), 0);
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
