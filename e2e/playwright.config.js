// 浏览器检查：把论坛真的开起来，用真的浏览器走一遍。Go 的测试看不到页面上的脚本和样式，这里补上。
// 怎么跑见 docs/develop.md 的"浏览器检查"。
const { defineConfig } = require('@playwright/test');

const ci = !!process.env.CI;

module.exports = defineConfig({
  globalSetup: './build.js',
  outputDir: 'test-results',
  fullyParallel: true, // 一条检查一个窗口，互相不靠，几条同时跑
  forbidOnly: ci,
  retries: ci ? 1 : 0, // CI 的机器忽快忽慢，给一次机会；重跑才过的会单独列出来
  workers: ci ? 4 : undefined,
  timeout: ci ? 120_000 : 60_000, // CI 的机器慢的时候只有一半快；自己定了时限的几条用 site.js 的 secs
  expect: { timeout: 10_000 },
  reporter: ci ? [['list'], ['github']] : 'list',
  // 三种内核各跑一遍：Chrome 和 Edge、火狐、苹果的 Safari（iPhone 上的浏览器大多用它的内核）。
  // 只跑一种用 --project=chromium；CI 里一种一个任务，同时跑
  projects: ['chromium', 'firefox', 'webkit'].map(name => ({ name, use: { browserName: name } })),
  use: {
    actionTimeout: 10_000,
    screenshot: 'only-on-failure',
    trace: ci ? 'on-first-retry' : 'off', // 每条都录要多花三分之一的时间；查毛病时加 --trace on 单独跑那一条
  },
});
