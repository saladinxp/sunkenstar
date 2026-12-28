// 后台：改一处，前面看得到。
const { test, expect, BOSS, DOG } = require('./site.js');

test('改站名、建版块，首页马上变', async ({ open }) => {
  const boss = await open(BOSS);
  await boss.goto('/admin/site');
  await boss.fill('#site_name', '星海茶馆');
  await boss.locator('form[action="/admin/site"] button[type=submit]').click();
  await expect(boss.locator('main .callout-ok')).toBeVisible();

  await boss.goto('/admin/boards/new');
  await boss.fill('#slug', 'e2e');
  await boss.fill('#name', '新开的版块');
  await boss.locator('form[action="/admin/boards"] label').filter({ has: boss.locator('input[name=icon][value=cup]') }).click();
  await expect(boss.locator('input[name=icon][value=cup]')).toBeChecked();
  await boss.locator('form[action="/admin/boards"] button[type=submit]').click();
  await boss.waitForURL(u => u.pathname !== '/admin/boards/new');

  const guest = await open('');
  await guest.goto('/');
  await expect(guest).toHaveTitle(/星海茶馆/);
  await guest.goto('/b/e2e');
  await expect(guest.locator('h1')).toContainText('新开的版块');
});

test('打开商城，前面才有；关掉就没了', async ({ open }) => {
  const boss = await open(BOSS);
  const guest = await open(DOG);
  const link = guest.locator('a[href="/shop"]').first();
  await guest.goto('/');
  await expect(link).toHaveCount(0);

  const toggle = boss.locator('form[action="/admin/plugins/shop/toggle"] button');
  await boss.goto('/admin/plugins');
  await toggle.click();
  await expect(toggle).toHaveAttribute('aria-checked', 'true');
  await guest.goto('/');
  await expect(link).toBeAttached();
  await link.evaluate(a => a.click());
  await guest.waitForURL('**/shop');
  await expect(guest.locator('h1')).toBeVisible();

  await toggle.click();
  await expect(toggle).toHaveAttribute('aria-checked', 'false');
  await guest.goto('/');
  await expect(link).toHaveCount(0);
});

test('后台搜设置，点结果到那一页', async ({ open }) => {
  const boss = await open(BOSS);
  await boss.goto('/admin');
  const box = boss.locator('main form[action="/admin/find"] input[name=q]:visible').first();
  await box.pressSequentially('验证码');
  await boss.locator('main a[href^="/admin/captcha"]').first().click();
  await expect(boss.locator('h1')).toHaveText('人机验证');
});
