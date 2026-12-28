// 普通模式的编辑框：打字、点按钮、粘贴以后，存下来的 Markdown 对不对。
const { test, expect, DOG } = require('./site.js');

test('编辑框写出来的 Markdown', async ({ open, problems }) => {
  test.setTimeout(120_000);
  const page = await open(DOG);
  await page.goto('/new');
  await page.waitForFunction(() => document.querySelector('#body')._ve);
  const k = page.keyboard;
  const press = async (...keys) => {
    for (const key of keys) await k.press(key);
  };
  const tool = name => page.click(`[data-ed="${name}"]`);
  const cover = async () => {
    await page.click('[data-spoiler-menu] summary');
    await page.click('[data-spoiler-insert]:not([data-block])');
  };
  const paste = (html, text) =>
    page.evaluate(
      ([h, t]) => {
        const d = new DataTransfer();
        if (h) d.setData('text/html', h);
        d.setData('text/plain', t);
        const e = new ClipboardEvent('paste', { clipboardData: d, bubbles: true, cancelable: true });
        document.querySelector('#body-ve').dispatchEvent(e);
      },
      [html, text],
    );
  const vscode = lines =>
    '<meta charset="utf-8"><div style="font-family:Menlo,Consolas,monospace;white-space:pre;">' +
    lines.map(l => `<div><span>${l}</span></div>`).join('') +
    '</div>';

  // 每条是：名字、怎么操作、应该得到什么
  const cases = [
    ['开了粗体又关掉', async () => { await tool('bold'); await tool('bold'); await k.type('字'); }, '字'],
    ['又粗又斜', async () => { await tool('bold'); await tool('italic'); await k.type('字'); }, '**[字]{i}**'],
    ['关掉粗体、换行、变列表', async () => { await tool('bold'); await k.type('粗'); await tool('bold'); await press('Enter'); await tool('list'); await k.type('后'); }, '**粗**\n\n- 后'],
    ['开了粗体再变引用', async () => { await tool('bold'); await tool('quote'); await k.type('字'); }, '> **字**'],
    ['粗体后面关掉、变列表、接着打', async () => { await tool('bold'); await k.type('粗'); await tool('bold'); await tool('list'); await k.type('后'); }, '- **粗**后'],
    ['代码多行', async () => { await tool('code'); await k.type('a'); await press('Enter'); await k.type('b'); }, '```\na\nb\n```'],
    ['代码最后两下回车出来', async () => { await tool('code'); await k.type('a'); await press('Enter', 'Enter'); await k.type('外面'); }, '```\na\n```\n\n外面'],
    ['代码中间插一行', async () => { await tool('code'); await k.type('ab'); await press('ArrowLeft', 'Enter'); await k.type('X'); }, '```\na\nXb\n```'],
    ['行内代码后面接着打', async () => { await k.type('用'); await tool('code'); await k.type('foo'); await press('ArrowRight'); await k.type('后'); }, '用`foo`后'],
    ['列表接着打', async () => { await tool('list'); await k.type('甲'); await press('Enter'); await k.type('乙'); }, '- 甲\n- 乙'],
    ['数字列表', async () => { await k.type('一'); await tool('olist'); await k.type('二'); }, '1. 一二'],
    ['取消列表接着打', async () => { await k.type('甲'); await press('Enter'); await k.type('乙'); await tool('list'); await tool('list'); await k.type('丙'); }, '甲\n乙丙'],
    ['选中几行变列表', async () => { await k.type('甲'); await press('Enter'); await k.type('乙'); await press('Control+a'); await tool('list'); }, '- 甲\n- 乙'],
    ['引用', async () => { await tool('quote'); await k.type('甲'); }, '> 甲'],
    ['剧透后面接着打', async () => { await k.type('前'); await cover(); await k.type('秘密'); await press('ArrowRight'); await k.type('后'); }, '前||秘密||后'],
    ['选中的字盖住', async () => { await k.type('凶手是他'); await press('Shift+ArrowLeft', 'Shift+ArrowLeft'); await cover(); await press('ArrowRight'); await k.type('后'); }, '凶手||是他||后'],
    ['粘贴网页上的字', () => paste('<p>一段 <b>粗</b></p><p>两段</p>', '一段 粗\n两段'), '一段 **粗**\n\n两段'],
    ['粘贴 VS Code 里的一行', async () => { await k.type('用'); await paste(vscode(['foo()']), 'foo()'); }, '用foo()'],
    ['粘贴 VS Code 里的几行', () => paste(vscode(['func a() {', '    return 1', '}']), 'func a() {\n    return 1\n}'), '```\nfunc a() {\n    return 1\n}\n```'],
    ['粘贴进代码块', async () => { await tool('code'); await paste('', 'a\n  b\nc'); }, '```\na\n  b\nc\n```'],
    ['字里的星号原样留着', () => k.type('2*3*4 和 _下划线_'), null],
  ];
  for (const [name, run, want] of cases) {
    await page.evaluate(() => {
      const v = document.querySelector('#body')._ve;
      v.clear();
      v.focus();
    });
    await run();
    const text = () => page.locator('#body').evaluate(e => (e._ve.sync(), e.value.trim()));
    if (want !== null) {
      await expect.soft.poll(text, { message: name, timeout: 2000 }).toBe(want);
      continue;
    }
    // 切到预览，看到的和打的一样
    await page.click('[data-ed-tab="preview"]');
    await expect.soft(page.locator('.ed-preview'), name).toHaveText('2*3*4 和 _下划线_');
  }
  // 粘贴来的网页里带着样式，浏览器解析时会说一句"不让用"。样式本来就不要，说的不是我们的页面
  const mine = problems.filter(x => !/inline style/.test(x));
  problems.splice(0, problems.length, ...mine);
});
