// 每一页都打开看看：顺着页面上的链接走遍全站，新加的页面不用来这里登记。
// 看的是：打得开、脚本不出错、不往右撑开、有标题、没有漏填的字。
const { secs, test, expect, startSite, login, BOSS, DOG, OWL } = require('./site.js');

const phone = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true };
const small = { viewport: { width: 320, height: 640 }, isMobile: true, hasTouch: true };

// 外观、语言、宽度搭着来，不是每样都配一遍
const looks = [
  ['潮汐 电脑', { skin: 'tide', lang: 'zh-CN' }],
  ['缪斯 手机 英文', { skin: 'muse', lang: 'en', mode: 'dark', ...phone }],
  ['纳米缪斯 小手机 英文', { skin: 'nano', lang: 'en', ...small }], // 英文最宽，小屏幕上最容易撑开
  ['清爽 手机 繁体', { skin: 'clean', lang: 'zh-TW', mode: 'dark', ...phone }],
  ['潮汐 大屏幕 英文', { skin: 'tide', lang: 'en', viewport: { width: 2560, height: 1300 } }],
];

// 谁来看、从哪几页开始、至少要走到哪些页（走漏了说明链接断了，或者这份检查坏了）
const visitors = [
  ['游客', '', ['/', '/login', '/pics'], ['/', '/b/*', '/t/#', '/u/*', '/pics', '/search', '/login', '/register', '/privacy']],
  ['会员', DOG, ['/', '/settings'], ['/new', '/notifications', '/messages', '/messages/*', '/settings', '/settings/security', '/wallet']],
  ['站长', BOSS, ['/admin'], ['/admin', '/admin/webhooks', '/admin/users', '/admin/boards/#', '/admin/site', '/admin/log', '/admin/backup']],
];

// 点了会改东西的、下载的、不是网页的，不走
const skip = /^\/(skin|mode|lang|theme|density|random|logout|oauth|static|uploads|files|site)(\/|$)|\/feed\.xml$|\.(txt|css|xml|png|svg|webmanifest)$|\/img\/|^\/admin\/backups\//;

// 同一种页面只看几张：编号、名字都一样看待，参数只看有哪几个
function kind(u) {
  const path = u.pathname
    .replace(/\/(u|b|messages)\/[^/]+/, '/$1/*')
    .replace(/\/\d+(?=\/|$)/g, '/#')
    .replace(/\/[0-9a-f]{12,}(?=\/|$)/g, '/#');
  const keys = [...u.searchParams].map(([k, v]) => (/^(tab|sort|view|kind|state)$/.test(k) ? k + '=' + v : k));
  return keys.length ? path + '?' + keys.sort().join('&') : path;
}
const enough = k => (k === '/t/#' ? 12 : k === '/b/*' || k === '/u/*' ? 3 : 1);

// look 看一页，返回不对的地方
const look = () => {
  const bad = [];
  const over = document.documentElement.scrollWidth - document.documentElement.clientWidth;
  if (over > 0) {
    const w = document.documentElement.clientWidth;
    const who = [...document.querySelectorAll('body *')].filter(e => e.checkVisibility() && e.getBoundingClientRect().right > w + 1);
    bad.push(`往右撑开了 ${over} 像素：` + who.slice(0, 3).map(e => e.tagName.toLowerCase() + '.' + e.className).join('、'));
  }
  if (!document.title.trim()) bad.push('没有网页标题');
  if (!document.querySelector('h1')) bad.push('没有 h1');
  const chrome = document.body.cloneNode(true);
  chrome.querySelectorAll('script, style, textarea, pre, code, .post-body').forEach(e => e.remove());
  const odd = /%!\w?\(|\bundefined\b|\bNaN\b|\[object |<nil>|%!\(EXTRA/.exec(chrome.textContent);
  if (odd) bad.push('漏填的字：' + chrome.textContent.slice(Math.max(0, odd.index - 20), odd.index + 30));
  return bad;
};

for (const [name, options] of looks) {
  for (const [who, account, starts, must] of visitors) {
    test(`${who}走遍全站 ${name}`, async ({ open, site, problems }) => {
      test.setTimeout(secs(180));
      const page = await open(account, options);
      const seen = new Map();
      const queue = [...starts];
      const queued = new Set(queue);
      const bad = [];
      while (queue.length) {
        const path = queue.shift();
        const before = problems.length;
        const r = await page.goto(path);
        if (!/^text\/html/.test(r.headers()['content-type'])) {
          // 接口的说明这些：Safari 用自己的查看器显示，查看器往里塞样式会报错，不是我们的
          problems.push(...problems.splice(before).filter(x => !x.startsWith('控制台：')));
          continue;
        }
        const wrong = r.ok() ? await page.evaluate(look) : [];
        for (const w of [...wrong, ...problems.splice(before)]) bad.push(`${path} ${w}`);
        const links = await page.$$eval('a[href]:not([download])', as => as.map(a => a.href));
        for (const href of links) {
          const u = new URL(href);
          if (u.origin !== site.url || skip.test(u.pathname)) continue;
          const next = u.pathname + u.search;
          const k = kind(u);
          const n = seen.get(k) || 0;
          if (queued.has(next) || n >= enough(k)) continue;
          seen.set(k, n + 1);
          queued.add(next);
          queue.push(next);
        }
      }
      console.log(`${who} ${name}：看了 ${queued.size} 页`);
      const kinds = new Set([...seen.keys(), ...starts].map(k => k.replace(/\?.*/, '')));
      expect(must.filter(k => !kinds.has(k)), '没走到的页').toEqual([]);
      expect(bad).toEqual([]);
    });
  }
}

// 页头东西多，窗口拉到哪个宽度都不能挤成两行、顶出去
for (const skin of ['clean', 'muse', 'nano', 'tide']) {
  test(`页头在各种宽度下都放得下 ${skin}`, async ({ open }) => {
    const bad = [];
    for (const lang of ['zh-CN', 'en']) {
      const page = await open(BOSS, { skin, lang });
      await page.goto('/');
      for (const width of [2560, 1600, 1440, 1366, 1280, 1200, 1120, 1080, 1024, 900, 768, 600, 480, 390, 360, 320]) {
        await page.setViewportSize({ width, height: 800 });
        const wrong = await page.evaluate(() => {
          const over = document.documentElement.scrollWidth - document.documentElement.clientWidth;
          const two = [...document.querySelectorAll('.nav-main a')].filter(a => {
            if (!a.offsetWidth) return false;
            const range = document.createRange();
            range.selectNodeContents(a);
            const tops = [...range.getClientRects()].filter(r => r.width > 2).map(r => r.top);
            return tops.length && Math.max(...tops) - Math.min(...tops) > 12;
          });
          return [over > 0 && `撑开 ${over}`, two.length && '两行：' + two.map(a => a.textContent.trim()).join('、')].filter(Boolean);
        });
        for (const w of wrong) bad.push(`${lang} ${width} 宽 ${w}`);
      }
    }
    expect(bad).toEqual([]);
  });
}

// 名字、标题、简介写到最长，中间又没有空格时，页面也不能被撑宽
test('一长串不带空格的字撑不宽页面', async ({ browser }) => {
  test.setTimeout(secs(120));
  const site = await startSite(); // 单开一个站，别的检查看不到这些长名字
  try {
    const options = { baseURL: site.url, locale: 'zh-CN' };
    const signed = {};
    for (const who of [BOSS, DOG, OWL]) {
      const c = await browser.newContext(options);
      await login(await c.newPage(), who);
      signed[who] = c;
    }
    const send = async (who, path, form) => {
      const r = await signed[who].request.post(path, { form });
      expect(r.ok(), `${path} ${r.status()}`).toBe(true);
      return new URL(r.url()).pathname;
    };
    const long = n => 'W'.repeat(n);
    await send(BOSS, '/admin/boards', { slug: 'long', name: long(30), description: long(200), color: 'blue', icon: 'cup' });
    const page = await signed[BOSS].newPage();
    await send(BOSS, '/u/' + encodeURIComponent('小狗子') + '/rename', { username: long(20) });
    await page.goto('/new?board=long');
    const board = await page.locator('select[name=board] option').evaluateAll(os => os.find(o => o.textContent.includes('WWWW'))?.value);
    const thread = await send(DOG, '/new', { board, title: long(120), body: '正文' });
    await send(DOG, thread + '/reply', { body: '第二层' });
    await page.goto(thread);
    const me = '/u/' + long(20);
    const first = (await page.locator('[id^=cm]').first().getAttribute('id')).slice(2);
    await send(OWL, `/p/${first}/report`, { reason: 'spam' });

    const bad = [];
    for (const skin of ['tide', 'clean', 'muse', 'nano']) {
      await signed[BOSS].addCookies([{ name: 'skin', value: skin, url: site.url }]);
      for (const path of ['/', '/b/long', thread, me, '/top', '/admin/boards', '/admin/reports']) {
        for (const width of [360, 390, 820, 1100, 1400]) {
          await page.setViewportSize({ width, height: 900 });
          await page.goto(path);
          for (const w of await page.evaluate(look)) bad.push(`${skin} ${path} ${width} 宽 ${w}`);
        }
      }
    }
    expect(bad).toEqual([]);
  } finally {
    await site.stop();
  }
});

// 手机浏览器遇到伸出屏幕的东西会把整页缩小，脚本再挪回来也不会放大回去，所以一开始就不能伸出去
test('手机上点开表态，整页不缩小', async ({ open }) => {
  for (const options of [phone, small]) {
    const page = await open(OWL, options);
    await page.goto('/');
    const threads = await page.$$eval('a[href^="/t/"]', as => [...new Set(as.map(a => new URL(a.href).pathname))].filter(p => /^\/t\/\d+$/.test(p)).slice(0, 4));
    let n = 0;
    for (const path of threads) {
      await page.goto(path);
      const width = await page.evaluate(() => innerWidth);
      expect(width).toBe(options.viewport.width);
      for (const plus of (await page.locator('.rx-add > summary').all()).slice(0, 5)) {
        await plus.tap();
        await expect(page.locator('.rx-add[open] .rx-menu')).toBeVisible();
        await page.waitForTimeout(80);
        expect(await page.evaluate(() => innerWidth), path).toBe(width);
        const box = await page.locator('.rx-add[open] .rx-menu').boundingBox();
        expect(box.x).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width).toBeLessThanOrEqual(width);
        await plus.tap();
        n++;
      }
    }
    expect(n).toBeGreaterThan(3);
  }
});

// 五十列的表格、套了几十层的引用和列表：自己横着滚，或者不再往里缩，整页不能变宽
test('怪正文不把页面撑宽', async ({ open }) => {
  const words = '一二三四五六七八九十'.repeat(12);
  const row = (cell, n) => '|' + (cell + '|').repeat(n);
  const body = [
    row('列名', 50) + '\n' + row('-', 50) + '\n' + row('值', 50),
    '- - 甲\n\n    ' + row('列名', 12) + '\n    ' + row('-', 12),
    '> '.repeat(50) + words,
    '- '.repeat(40) + words,
    '123456. '.repeat(20) + words,
  ].join('\n\n---\n\n');
  for (const options of [phone, small, {}]) {
    const page = await open(DOG, options);
    await page.goto('/t/5');
    await page.evaluate(async body => {
      const html = await (await fetch('/preview', { method: 'POST', body: new URLSearchParams({ body }) })).text();
      const box = document.createElement('div');
      box.innerHTML = html;
      document.querySelector('.post-body').replaceWith(box.querySelector('.post-body') || box);
    }, body);
    await expect(page.locator('.post-body table')).toHaveCount(2);
    expect(await page.evaluate(look)).toEqual([]);
    // 字不能挤成一列一个
    const thin = await page.evaluate(() => Math.min(...[...document.querySelectorAll('.post-body :is(th, li, blockquote)')].filter(e => e.textContent.trim()).map(e => e.clientWidth)));
    expect(thin).toBeGreaterThan(40);
  }
});
