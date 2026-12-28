// 每一页都打开看看：顺着页面上的链接走遍全站，新加的页面不用来这里登记。
// 看的是：打得开、脚本不出错、不往右撑开、有标题、没有漏填的字。
const { test, expect, BOSS, DOG } = require('./site.js');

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
      test.setTimeout(180_000);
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
