const assert = require('node:assert/strict');
const { readFile } = require('node:fs/promises');
const { chromium } = require('playwright');

const { signIn } = require('./browser-signin.cjs');

async function run() {
  const fixture = JSON.parse(await readFile(process.env.STAGE7_FIXTURE || '/tmp/idp-stage7-fixture.json', 'utf8'));
  const browser = await chromium.launch({ headless: true });
  try {
    const admin=await browser.newPage();
    await signIn(admin,fixture.origin,fixture.hr);
    await admin.getByRole('link',{name:'Уведомления',exact:true}).click();
    await admin.getByText('Для нового сотрудника не найден шаблон адаптации',{exact:true}).first().waitFor();
    const link=admin.getByRole('link',{name:'Открыть адаптацию',exact:true}).first();
    await link.click();
    assert.match(admin.url(),/\/adaptation-templates$/);
    await admin.close();
    const staff = await browser.newPage();
    const live = staff.waitForResponse(response => response.url().includes('/api/v1/notifications/stream') && response.status() === 200);
    await signIn(staff, fixture.origin, fixture.participant);
    await live;
    await staff.getByRole('link', { name: 'Адаптация', exact: true }).click();
    await staff.getByText('Персональные планы адаптации', {exact:true}).last().waitFor();
    await staff.getByRole('link', { name: /Точный шаблон/ }).click();
    await staff.getByRole('button', { name: 'История ПА' }).waitFor();
    assert.equal(await staff.locator('a[href="/adaptation-templates"]').count(), 0);
    await staff.getByRole('link', { name: 'Уведомления', exact: true }).click();
    const inbox = staff.getByRole('main');
    await inbox.getByRole('tab', { name: 'Входящие' }).waitFor();
    const reviewed = inbox.getByRole('row').filter({ hasText: 'Результат задания подтверждён' }).first();
    await reviewed.waitFor();
    const markRead = reviewed.getByRole('button', { name: 'Прочитано', exact: true });
    if (await markRead.count()) await markRead.click();
    await reviewed.getByRole('cell', { name: 'Прочитано', exact: true }).waitFor();
    await inbox.getByRole('tab', { name: 'Настройки' }).click();
    const mandatory = inbox.getByRole('checkbox', { name: 'В приложении · Назначения планов' });
    await mandatory.waitFor();
    assert(await mandatory.isDisabled());
    assert(await mandatory.isChecked());
    const mail = inbox.getByRole('checkbox', { name: 'По почте · Назначения планов' });
    const previous = await mail.isChecked();
    await Promise.all([
      staff.waitForResponse(response => response.url().endsWith('/api/v1/notifications/settings') &&
        response.request().method() === 'PUT' && response.status() === 204),
      mail.click(),
    ]);
    await staff.waitForFunction(expected =>
      document.querySelector('input[aria-label="По почте · Назначения планов"]')?.checked === expected, !previous);
    await inbox.getByRole('tab', { name: 'Входящие' }).click();
    const planLink = inbox.getByRole('row').filter({ hasText: 'Результат задания подтверждён' }).first()
      .getByRole('link', { name: 'Открыть план' });
    const planPath = await planLink.getAttribute('href');
    assert.match(planPath, /^\/plans\/[0-9a-f-]{36}$/);
    await planLink.click();
    const historyLabel = planPath.endsWith('/' + fixture.plan) ? 'История ПА' : 'История ИПР';
    await staff.getByRole('button', { name: historyLabel, exact: true }).waitFor();
    assert.equal(new URL(staff.url()).pathname, planPath);
    await staff.goBack();
    await inbox.getByRole('tab', { name: 'Входящие', selected: true }).waitFor();
    await staff.close();

    const hr = await browser.newPage();
    await signIn(hr, fixture.origin, fixture.hr);
    await hr.locator('a[href="/adaptation-templates"]').click();
    await hr.getByRole('button', { name: 'Создать шаблон' }).waitFor();
    await hr.getByText('Результаты назначения адаптации', { exact: false }).first().waitFor();
    console.log('Stage 7 Chromium: separate adaptation, HR workspace, inbox, read state, preferences and SSE passed');
  } finally {
    await browser.close();
  }
}

run().catch(error => { console.error(error); process.exitCode = 1; });
