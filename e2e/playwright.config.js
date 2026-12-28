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
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: ci ? [['list'], ['github']] : 'list',
  use: {
    browserName: 'chromium',
    actionTimeout: 10_000,
    screenshot: 'only-on-failure',
    trace: ci ? 'on-first-retry' : 'off', // 每条都录要多花三分之一的时间；查毛病时加 --trace on 单独跑那一条
  },
});
