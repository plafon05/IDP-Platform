const assert = require('node:assert/strict');
const { readFile } = require('node:fs/promises');
const { chromium } = require('playwright');

async function signIn(page, origin, user) {
  await page.goto(origin);
  await page.getByLabel('Электронная почта', { exact: true }).fill(user.email);
  await page.getByLabel('Пароль').fill(user.password);
  await page.getByRole('button', { name: 'Войти', exact: true }).click();
  await page.getByRole('button', { name: 'Адаптация', exact: true }).waitFor();
}

async function run() {
  const fixture = JSON.parse(await readFile(process.env.STAGE7_FIXTURE || '/tmp/idp-stage7-fixture.json', 'utf8'));
  const browser = await chromium.launch({ headless: true });
  try {
    const staff = await browser.newPage();
    const live = staff.waitForResponse(response => response.url().includes('/api/v1/notifications/stream') && response.status() === 200);
    await signIn(staff, fixture.origin, fixture.participant);
    await live;
    await staff.getByRole('button', { name: 'Адаптация', exact: true }).click();
    await staff.getByRole('tab', { name: 'Персональные планы адаптации' }).waitFor();
    await staff.getByRole('button', { name: /Точный шаблон/ }).click();
    await staff.getByRole('button', { name: 'История ПА' }).waitFor();
    assert.equal(await staff.getByRole('tab', { name: 'Шаблоны адаптации' }).count(), 0);
    await staff.getByRole('button', { name: 'Уведомления', exact: true }).click();
    const dialog = staff.getByRole('dialog', { name: 'Уведомления' });
    await dialog.getByRole('tab', { name: 'Входящие' }).waitFor();
    const reviewed = dialog.getByRole('row').filter({ hasText: 'Результат задания подтверждён' }).first();
    await reviewed.waitFor();
    const markRead = reviewed.getByRole('button', { name: 'Прочитано', exact: true });
    if (await markRead.count()) await markRead.click();
    await reviewed.getByRole('cell', { name: 'Прочитано', exact: true }).waitFor();
    await dialog.getByRole('tab', { name: 'Настройки' }).click();
    const mandatory = dialog.getByRole('checkbox', { name: 'В приложении · Назначения планов' });
    await mandatory.waitFor();
    assert(await mandatory.isDisabled());
    assert(await mandatory.isChecked());
    const mail = dialog.getByRole('checkbox', { name: 'По почте · Назначения планов' });
    const previous = await mail.isChecked();
    await Promise.all([
      staff.waitForResponse(response => response.url().endsWith('/api/v1/notifications/settings') &&
        response.request().method() === 'PUT' && response.status() === 204),
      mail.click(),
    ]);
    await staff.waitForFunction(expected =>
      document.querySelector('input[aria-label="По почте · Назначения планов"]')?.checked === expected, !previous);
    await dialog.getByRole('tab', { name: 'Входящие' }).click();
    await dialog.getByRole('row').filter({ hasText: 'Результат задания подтверждён' }).first()
      .getByRole('button', { name: 'Открыть план' }).click();
    await staff.getByRole('button', { name: 'История ИПР' }).waitFor();
    await staff.close();

    const hr = await browser.newPage();
    await signIn(hr, fixture.origin, fixture.hr);
    await hr.getByRole('button', { name: 'Адаптация', exact: true }).click();
    await hr.getByRole('tab', { name: 'Шаблоны адаптации' }).waitFor();
    await hr.getByRole('button', { name: 'Создать шаблон' }).waitFor();
    await hr.getByText('Результаты назначения адаптации', { exact: false }).first().waitFor();
    console.log('Stage 7 Chromium: separate adaptation, HR workspace, inbox, read state, preferences and SSE passed');
  } finally {
    await browser.close();
  }
}

run().catch(error => { console.error(error); process.exitCode = 1; });
