// 写 @ 时提示名字：列出来的人对不对、回车和点是不是补全、会不会碰坏别的按键。
const { test, expect, DOG } = require('./site.js');

const names = page => page.locator('.at-pop:not([hidden]) .at-one:not([hidden])').evaluateAll(a => a.map(x => x.dataset.name));

test('写 @ 时提示名字', async ({ open }) => {
  const page = await open(DOG);
  await page.goto('/t/6');
  await page.waitForFunction(() => document.querySelector('#reply-body')._ve);
  const k = page.keyboard;
  const text = () => page.locator('#reply-body').evaluate(e => (e._ve.on && e._ve.sync(), e.value));

  await page.click('#reply-body-ve');
  const top = await page.evaluate(() => scrollY);
  await k.type('你好@');
  await expect.poll(() => names(page)).toContain('阿猫');
  expect(await names(page)).not.toContain('小狗子'); // 自己不在里面
  await expect(page.locator('.at-pop')).toBeInViewport({ ratio: 1 });
  expect(Math.abs((await page.evaluate(() => scrollY)) - top)).toBeLessThan(3); // 弹出来时页面不能滚走
  await k.type('阿');
  await expect.poll(() => names(page)).toEqual(['阿猫']);
  await k.press('Enter');
  await k.type('在吗');
  await expect.poll(text).toBe('你好@阿猫 在吗');
  await expect(page.locator('.at-pop')).toBeHidden();

  // Esc 关掉以后，回车照样换行
  await k.type(' @阿');
  await expect.poll(() => names(page)).toEqual(['阿猫']);
  await k.press('Escape');
  await k.press('Enter');
  await k.type('下一行');
  await expect.poll(text).toMatch(/^你好@阿猫 在吗 @阿\n+下一行$/);

  // Markdown 里也有，鼠标点也行；代码里的不提示
  await page.click('[data-ed-tab="write"]');
  await page.fill('#reply-body', '');
  await page.click('#reply-body');
  await k.type('一 @moc');
  await page.click('.at-one[data-name="Mochi"]');
  await k.type('好');
  await expect.poll(text).toBe('一 @Mochi 好');
  await page.fill('#reply-body', '');
  const asked = [];
  page.on('request', r => /\/mentions/.test(r.url()) && asked.push(r.url()));
  await k.type('`@阿');
  await page.waitForTimeout(300);
  expect(asked).toEqual([]);
  await page.fill('#reply-body', '');

  // 楼中楼：名单开着时回车是用上，不是发出去
  await page.locator('[data-cm-open]').first().click();
  const box = page.locator('.cm-form:not([hidden]) .cm-input');
  await box.focus();
  await k.type('@阿');
  await expect.poll(() => names(page)).toEqual(['阿猫']);
  await k.press('Enter');
  await expect(box).toHaveValue('@阿猫 ');

  // 前面的网关插进来别的页面（要验证是不是真人）：当没有名单，不出错，接着能打字
  await page.route(/\/mentions\?/, r => r.fulfill({ contentType: 'text/html', body: '<h1>请先验证</h1>' }));
  const got = page.waitForResponse(/\/mentions\?/);
  await k.type('@m');
  await got;
  await expect(page.locator('.at-pop')).toBeHidden();
  await expect(page.locator('.at-pop h1')).toHaveCount(0);
  await expect(box).toHaveValue('@阿猫 @m');
});
