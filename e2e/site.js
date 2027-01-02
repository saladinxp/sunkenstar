// 几份检查共用的：开一个站、登录、盯着浏览器报的错。
const base = require('@playwright/test');
const { execFileSync, spawn } = require('node:child_process');
const fs = require('node:fs');
const http = require('node:http');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');

// 演示数据里的人，密码都一样。
const BOSS = 'demo1@example.com'; // 阿猫，站长
const DOG = 'demo2@example.com'; // 小狗子
const OWL = 'demo4@example.com'; // 夜猫子
const PASSWORD = 'demo-password';

const freePort = () =>
  new Promise((resolve, reject) => {
    const s = net.createServer();
    s.on('error', reject);
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      s.close(() => resolve(port));
    });
  });

// startSite 在一个临时目录里开一个站。demo 为真时先写进演示数据，不然是还没安装的。
async function startSite({ demo = true } = {}) {
  const bin = path.resolve(process.env.SUNKENSTAR_BIN);
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'sunkenstar-e2e-'));
  // 别把开发的人自己设的 SUNKENSTAR_… 带进来
  const env = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith('SUNKENSTAR_')));
  env.SUNKENSTAR_VIDEO_COVERS = 'false'; // 演示数据里有视频，别去视频网站抓封面
  if (demo) execFileSync(bin, ['seed', '--data-dir', dir], { env, stdio: 'pipe' });

  const port = await freePort();
  const url = `http://127.0.0.1:${port}`;
  let log = '';
  const child = spawn(bin, ['serve', '--data-dir', dir, '--addr', `127.0.0.1:${port}`], { env });
  child.stdout.on('data', d => (log += d));
  child.stderr.on('data', d => (log += d));
  const exited = new Promise(resolve => child.on('exit', resolve));

  const stop = async () => {
    child.kill('SIGTERM');
    await exited;
    fs.rmSync(dir, { recursive: true, force: true });
  };
  for (let i = 0; ; i++) {
    if (await fetch(url + '/healthz').then(r => r.ok, () => false)) break;
    if (child.exitCode !== null || i > 300) {
      await stop();
      throw new Error('站没开起来：\n' + log);
    }
    await new Promise(r => setTimeout(r, 100));
  }
  return { url, port, dir, stop, log: () => log };
}

// device 让每个浏览器环境像从不同的地方上网：登录、注册按 IP 限次数，都从本机来的话跑到后面就登不上了。
let devices = 0;
const device = () => {
  const n = ++devices;
  return { extraHTTPHeaders: { 'X-Forwarded-For': `10.${n >> 16}.${(n >> 8) & 255}.${n & 255}` } };
};

// throughProxy 开一个很小的代理，把 http://随便什么域名 都送到本机的 port。三种浏览器都认代理，不用改 hosts。
function throughProxy(port) {
  const server = http.createServer((req, res) => {
    const to = http.request({ host: '127.0.0.1', port, method: req.method, path: req.url.replace(/^http:\/\/[^/]+/, ''), headers: req.headers }, r => {
      res.writeHead(r.statusCode, r.rawHeaders);
      r.pipe(res);
    });
    to.on('error', () => res.destroy());
    res.on('close', () => to.destroy());
    req.pipe(to);
  });
  return new Promise(resolve => {
    server.listen(0, '127.0.0.1', () => resolve({ server: `http://127.0.0.1:${server.address().port}`, stop: () => server.closeAllConnections() || server.close() }));
  });
}

// watch 盯着一个浏览器环境：脚本出错、控制台报错、自己站上的东西打不开，都记进 problems。
// 外面网站的（视频封面这些）一律不去连：检查的结果不该跟着别人的网站变。
// 返回一个函数，关掉这个环境之前调一下就不记了：Playwright 关之前会截图，截图要往页面里塞样式，火狐、Safari 会为这个报错。
async function watch(context, url, list) {
  let on = true;
  const problems = { push: x => on && list.push(x) };
  const own = u => u.startsWith(url + '/');
  await context.route(
    u => !own(u.href) && /^https?:$/.test(u.protocol),
    r => r.abort(),
  );
  context.on('weberror', e => {
    // 跳走时没回来的请求断了，Safari 报成"没有权限"。都是自己站上的，不会真的没权限
    if (/ due to access control checks\.$/.test(e.error().message)) return;
    problems.push(`脚本出错：${e.error().message}（${e.page()?.url()}）`);
  });
  context.on('console', m => {
    const at = m.location().url;
    if (m.type() !== 'error' || (at && !own(at)) || /^Failed to load resource/.test(m.text())) return;
    problems.push(`控制台：${m.text()}（${m.page()?.url()}）`);
  });
  context.on('response', r => {
    if (own(r.url()) && r.status() >= 400) problems.push(`${r.status()}：${r.request().method()} ${r.url()}`);
  });
  return () => (on = false);
}

async function login(page, who) {
  await page.goto('/login');
  await page.fill('input[name=login]', who);
  await page.fill('input[name=password]', PASSWORD);
  await page.press('input[name=password]', 'Enter');
  await page.waitForURL(u => u.pathname !== '/login');
}

const test = base.test.extend({
  // 每个同时跑的进程一个站，各用各的数据
  site: [
    async ({}, use) => {
      const site = await startSite();
      await use(site);
      await site.stop();
    },
    { scope: 'worker' },
  ],

  // 登录过的状态留着，不用每条检查都登一遍（登录有次数限制）
  states: [async ({}, use) => use(new Map()), { scope: 'worker' }],

  baseURL: async ({ site }, use) => use(site.url),

  // 浏览器报的错。跑完必须是空的；故意出错的那几条自己清掉
  problems: async ({}, use) => {
    const problems = [];
    await use(problems);
    base.expect(problems, '浏览器里报的错').toEqual([]);
  },

  // open(谁, 选项) 用另一个浏览器环境打开，就像另一台设备。谁留空是没登录的。
  // skin、mode、lang 是外观、深浅、语言，别的选项照 Playwright 的来。
  open: async ({ browser, browserName, site, states, problems }, use) => {
    const opened = [];
    await use(async (who, { skin, mode, lang, ...options } = {}) => {
      if (browserName === 'firefox') delete options.isMobile; // 火狐里 Playwright 不会装成手机，只有窄和触屏
      const o = { baseURL: site.url, locale: 'zh-CN', viewport: { width: 1280, height: 900 }, ...options };
      if (who && !states.has(who)) {
        const c = await browser.newContext({ baseURL: site.url, locale: 'zh-CN', ...device() });
        await login(await c.newPage(), who);
        states.set(who, await c.storageState());
        await c.close();
      }
      const context = await browser.newContext({ ...o, ...device(), storageState: who ? states.get(who) : undefined });
      const cookies = Object.entries({ skin, mode, lang }).filter(([, value]) => value);
      await context.addCookies(cookies.map(([name, value]) => ({ name, value, url: site.url })));
      opened.push([context, await watch(context, site.url, problems)]);
      return context.newPage();
    });
    for (const [context, done] of opened) {
      done();
      await context.close();
    }
  },
});

// secs 是一条检查最多跑几秒。CI 的机器快慢能差一倍，那边放宽一倍，免得页面没毛病也算没过。
const secs = n => n * 1000 * (process.env.CI ? 2 : 1);

module.exports = { secs, test, expect: base.expect, startSite, throughProxy, watch, login, BOSS, DOG, OWL, PASSWORD };
