// 全新的论坛，用网页安装向导装好，再进后台看看。
// 故意不用 127.0.0.1：浏览器把它当成安全的地址，会多发几个请求头。用服务器的 IP、没有 HTTPS 的域名装时没有这些，
// 以前就因为这个在真的服务器上装不上，本机却一直好好的。
const { test: base, expect, startSite, throughProxy, watch } = require('./site.js');

const HOST = 'forum.test';
const test = base.extend({
  fresh: async ({}, use) => {
    const site = await startSite({ demo: false });
    await use(site);
    await site.stop();
  },
});

test('装一个新论坛', async ({ browser, fresh, problems }) => {
  const url = `http://${HOST}:${fresh.port}`;
  const proxy = await throughProxy(fresh.port); // 这个域名不是真的，送到本机
  const context = await browser.newContext({ baseURL: url, locale: 'zh-CN', proxy: { server: proxy.server } });
  const done = await watch(context, url, problems);
  const page = await context.newPage();

  await page.goto('/');
  await expect(page, '还没装时，哪页都去安装向导').toHaveURL(/\/setup/);
  const [code] = /[0-9A-Z]{4}-[0-9A-Z]{4}-[0-9A-Z]{4}/.exec(fresh.log());
  const fill = async values => {
    for (const [id, value] of Object.entries(values)) await page.fill('#' + id, value);
    await page.click('.setup-form button[type=submit]');
  };
  const password = 'browser-check-1';
  await fill({ code: 'AAAA-BBBB-CCCC', site_name: '星海茶馆', username: '站长', email: 'boss@example.com', password, password2: password });
  await expect(page.locator('.setup .field-err').first(), '安装码不正确').toBeVisible();
  problems.length = 0; // 填错时回的是 4xx
  await expect(page.locator('#site_name'), '填错了，别的不用重填').toHaveValue('星海茶馆');

  // 选数据库：选了哪样只显示那样要做的；换成"大站"时地址清掉、加密打开，换回来再填上。
  const size = id => page.check('#db-' + id, { force: true });
  await expect(page.locator('.setup-lite')).toBeVisible();
  await expect(page.locator('.setup-pg')).toBeHidden();
  await size('postgres');
  await expect(page.locator('.setup-lite')).toBeHidden();
  await expect(page.locator('.setup-pg pre')).toBeVisible();
  await expect(page.locator('#pg_host')).toHaveValue('127.0.0.1');
  await size('remote');
  await expect(page.locator('.setup-pg pre')).toBeHidden();
  await expect(page.locator('#pg_host')).toHaveValue('');
  await expect(page.locator('#pg_sslmode')).toHaveValue('require');
  await size('postgres');
  await expect(page.locator('#pg_host')).toHaveValue('127.0.0.1');
  await expect(page.locator('#pg_sslmode')).toHaveValue('disable');
  await size('sqlite');

  await page.check('input[name=skin][value=muse]', { force: true });
  await fill({ code, password, password2: password });
  await page.waitForURL(u => !u.pathname.startsWith('/setup'));
  problems.length = 0; // 装好的那一下程序在重开，正好问到时连不上

  await page.goto('/');
  await expect(page).toHaveTitle(/星海茶馆/);
  await expect(page.locator('html')).toHaveAttribute('data-skin', 'muse');
  await expect(page.locator('body'), '装完就登录好了').toHaveAttribute('data-uid', /^\d+$/);
  await page.goto('/admin');
  await expect(page.locator('h1')).toBeVisible();
  done();
  await context.close();
  proxy.stop();
});
