// 普通模式的编辑框：打字、点按钮、粘贴以后，存下来的 Markdown 对不对。
const { secs, test, expect, DOG } = require('./site.js');

test('编辑框写出来的 Markdown', async ({ open, problems }) => {
  test.setTimeout(secs(120));
  const page = await open(DOG);
  await page.goto('/new');
  await page.waitForFunction(() => document.querySelector('#body')._ve);
  const k = page.keyboard;
  const press = async (...keys) => {
    for (const key of keys) await k.press(key);
  };
  const tool = name => page.click(`[data-ed="${name}"]`);
  const cmd = (name, value) => page.evaluate(([n, v]) => document.querySelector('#body')._ve.cmd(n, v), [name, value]);
  const cover = async () => {
    await page.click('[data-spoiler-menu] summary');
    await page.click('[data-spoiler-insert]:not([data-block])');
  };
  const paste = (html, text) =>
    page.evaluate(
      ([h, t]) => {
        // 火狐不给自己造的 ClipboardEvent 读里面的东西，换成普通的事件，带上一样的剪贴板
        const data = { 'text/html': h, 'text/plain': t };
        const e = new Event('paste', { bubbles: true, cancelable: true });
        Object.defineProperty(e, 'clipboardData', { value: { files: [], types: Object.keys(data).filter(k => data[k]), getData: k => data[k] || '' } });
        document.querySelector('#body-ve').dispatchEvent(e);
      },
      [html, text],
    );
  const vscode = lines =>
    '<meta charset="utf-8"><div style="font-family:Menlo,Consolas,monospace;white-space:pre;">' +
    lines.map(l => `<div><span>${l}</span></div>`).join('') +
    '</div>';

  // 从折叠块的正文选到空着的标题。火狐按 Shift+↑ 不会选进空的标题，直接定好选区
  const upToTitle = () =>
    page.evaluate(() => {
      const box = document.querySelector('#body-ve .ve-box');
      getSelection().setBaseAndExtent(box.querySelector('.ve-bb').firstChild, 0, box.querySelector('.ve-bt'), 0);
    });

  // 每条是：名字、怎么操作、应该得到什么。几种浏览器断行的习惯不一样的写成正则
  const cases = [
    ['开了粗体又关掉', async () => { await tool('bold'); await tool('bold'); await k.type('字'); }, '字'],
    ['又粗又斜', async () => { await tool('bold'); await tool('italic'); await k.type('字'); }, '**[字]{i}**'],
    ['关掉粗体、换行、变列表', async () => { await tool('bold'); await k.type('粗'); await tool('bold'); await press('Enter'); await tool('list'); await k.type('后'); }, '**粗**\n\n- 后'],
    ['开了粗体再变引用', async () => { await tool('bold'); await tool('quote'); await k.type('字'); }, '> **字**'],
    ['粗体后面关掉、变列表、接着打', async () => { await tool('bold'); await k.type('粗'); await tool('bold'); await tool('list'); await k.type('后'); }, '- **粗**后'],
    ['关掉颜色再变列表', async () => { await cmd('color', 'red'); await k.type('红'); await cmd('color', ''); await tool('list'); await k.type('后'); }, '- [红]{red}后'],
    ['关掉下划线再变列表', async () => { await tool('underline'); await k.type('线'); await tool('underline'); await tool('list'); await k.type('后'); }, '- [线]{u}后'],
    ['下划线关了又开', async () => { await tool('underline'); await k.type('线'); await tool('underline'); await tool('underline'); await k.type('后'); }, '[线后]{u}'],
    ['又粗又红后面关掉红', async () => { await tool('bold'); await cmd('color', 'red'); await k.type('红'); await cmd('color', ''); await k.type('后'); }, '[**红**]{red}**后**'],
    ['红字换列表再换回来', async () => { await cmd('color', 'red'); await k.type('红'); await tool('list'); await tool('olist'); await tool('olist'); }, '[红]{red}'],
    ['红字退格并到上一行', async () => { await k.type('前'); await press('Enter'); await cmd('color', 'red'); await k.type('红字'); await press('Home', 'Backspace'); }, '前[红字]{red}'],
    ['全选变大再变列表', async () => { await k.type('甲'); await press('Enter'); await k.type('乙'); await press('ControlOrMeta+a'); await cmd('size', 'big'); await tool('list'); }, '- [甲]{big}\n- [乙]{big}'],
    ['变列表再撤销', async () => { await k.type('前'); await tool('list'); await press('ControlOrMeta+z'); await k.type('后'); }, '前后'],
    ['引用里回车', async () => { await tool('quote'); await k.type('甲'); await press('Enter'); await k.type('乙'); }, '> 甲\n> 乙'],
    ['引用里空一行再回车就出来', async () => { await tool('quote'); await k.type('甲'); await press('Enter', 'Enter'); await k.type('外面'); }, '> 甲\n\n外面'],
    ['全选加粗', async () => { await k.type('甲'); await press('Enter'); await k.type('乙'); await press('ControlOrMeta+a'); await tool('bold'); }, '**甲**\n**乙**'],
    ['全选变标题再上色', async () => { await k.type('甲'); await press('ControlOrMeta+a'); await cmd('head', '2'); await cmd('color', 'red'); }, '## [甲]{red}'],
    ['标题换回正文接着打', async () => { await cmd('head', '2'); await k.type('甲'); await cmd('head', '0'); await k.type('乙'); }, '甲乙'],
    ['全选清除格式', async () => { await tool('bold'); await k.type('甲乙'); await press('ControlOrMeta+a'); await tool('clear'); }, '甲乙'],
    ['列表里空的一项退回上一项', async () => { await tool('list'); await k.type('甲'); await press('Enter', 'Backspace'); await k.type('乙'); }, '- 甲乙'],
    ['代码多行', async () => { await tool('code'); await k.type('a'); await press('Enter'); await k.type('b'); }, '```\na\nb\n```'],
    ['代码最后两下回车出来', async () => { await tool('code'); await k.type('a'); await press('Enter', 'Enter'); await k.type('外面'); }, '```\na\n```\n\n外面'],
    ['代码中间插一行', async () => { await tool('code'); await k.type('ab'); await press('ArrowLeft', 'Enter'); await k.type('X'); }, '```\na\nXb\n```'],
    ['行内代码后面接着打', async () => { await k.type('用'); await tool('code'); await k.type('foo'); await press('ArrowRight'); await k.type('后'); }, '用`foo`后'],
    ['列表接着打', async () => { await tool('list'); await k.type('甲'); await press('Enter'); await k.type('乙'); }, '- 甲\n- 乙'],
    ['数字列表', async () => { await k.type('一'); await tool('olist'); await k.type('二'); }, '1. 一二'],
    ['取消列表接着打', async () => { await k.type('甲'); await press('Enter'); await k.type('乙'); await tool('list'); await tool('list'); await k.type('丙'); }, '甲\n乙丙'],
    ['选中几行变列表', async () => { await k.type('甲'); await press('Enter'); await k.type('乙'); await press('ControlOrMeta+a'); await tool('list'); }, '- 甲\n- 乙'],
    ['引用', async () => { await tool('quote'); await k.type('甲'); }, '> 甲'],
    ['剧透后面接着打', async () => { await k.type('前'); await cover(); await k.type('秘密'); await press('ArrowRight'); await k.type('后'); }, '前||秘密||后'],
    ['选中的字盖住', async () => { await k.type('凶手是他'); await press('Shift+ArrowLeft', 'Shift+ArrowLeft'); await cover(); await press('ArrowRight'); await k.type('后'); }, '凶手||是他||后'],
    ['粘贴网页上的字', () => paste('<p>一段 <b>粗</b></p><p>两段</p>', '一段 粗\n两段'), '一段 **粗**\n\n两段'],
    ['粘贴 VS Code 里的一行', async () => { await k.type('用'); await paste(vscode(['foo()']), 'foo()'); }, '用foo()'],
    ['粘贴 VS Code 里的几行', () => paste(vscode(['func a() {', '    return 1', '}']), 'func a() {\n    return 1\n}'), '```\nfunc a() {\n    return 1\n}\n```'],
    ['粘贴进代码块', async () => { await tool('code'); await paste('', 'a\n  b\nc'); }, '```\na\n  b\nc\n```'],
    ['开头空一格再打星号', () => k.type(' *'), '\\*'],
    ['开头空一格再打横线', () => k.type('  ---'), '\\---'],
    ['网址里的方括号和花括号', () => k.type('见 https://a.com/?f[a]=1 和 https://a.com/{id}/x 好'), '见 <https://a.com/?f[a]=1> 和 <https://a.com/{id}/x> 好'],
    ['网址最后的下划线', () => k.type('https://a.com/_me_ 好'), '<https://a.com/_me_> 好'],
    ['IP 地址里的下划线', () => k.type('http://10.0.0.1/_a_/b 好'), 'http://10.0.0.1/\\_a\\_/b 好'],
    ['行内代码里放图片', async () => { await k.type('见'); await tool('code'); await k.type('a'); await page.evaluate(() => document.querySelector('#body')._ve.drop([{ t: 'line', r: [{ img: '/static/favicon.svg', alt: '图', ti: '', m: {} }] }], false, true)); }, '见`a`![图](/static/favicon.svg)'],
    ['粗体里最后两段空格', () => paste('<b>甲 <span><font> </font></span></b><p>乙</p>', ''), '**甲**\n\n乙'],
    ['往上选到折叠块的标题再粘贴、回车', async () => { await page.evaluate(() => document.querySelector('#body')._ve.spoiler(true, '', '')); await upToTitle(); await paste('<p>题</p>', '题'); await press('Enter'); await k.type('正文'); }, /^:::spoiler[ \n]题\n正文\n:::$/],
    ['居中里选中一行按回车再粘贴', async () => { await k.type('一'); await press('Shift+Enter', 'Shift+Enter'); await k.type('二'); await page.evaluate(() => document.querySelector('#body')._ve.cmd('center')); await press('Shift+ArrowUp', 'Enter'); await k.type('三'); await paste('<div>四</div><div>五</div>', '四五'); }, /^:::center\n一\n(:::\n\n:::center\n|\n)?三四\n五\n:::$/],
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
      const got = expect.soft.poll(text, { message: name, timeout: 2000 });
      await (want instanceof RegExp ? got.toMatch(want) : got.toBe(want));
      continue;
    }
    // 切到预览，看到的和打的一样
    await page.click('[data-ed-tab="preview"]');
    await expect.soft(page.locator('.ed-preview'), name).toHaveText('2*3*4 和 _下划线_');
  }
  // 已经写好的 Markdown 放进来、改一下别处：原来的样子不能变
  const keeps = [
    ['空开的列表里有换行', '1. 第一步\n   点这里\n\n2. 第二步\n   点那里'],
    ['项目里放代码', '- 第一步\n  ```\n  go build\n  ```\n- 第二步\n  > 说明\n- 第三步'],
    ['网址最后的下划线', '- <https://a.com/_me_>\n- <https://a.com/{id}>'],
    ['光看字认不出的链接', '<http://localhost:8080/> 和 <http://10.0.0.1/a_b>，<https://a.com/x?>，<https://a.com/x>2，<a@b.com>c'],
    ['链接的标题', '[https://a.com/x](https://a.com/x "题目")'],
  ];
  for (const [name, md] of keeps) {
    const got = await page.evaluate(
      m =>
        new Promise(done => {
          const v = document.querySelector('#body')._ve;
          v.load(m, (ok, why) => done(ok ? v.clean : why));
        }),
      md,
    );
    expect.soft(got, name).toBe(md);
  }
  // 粘贴来的网页里带着样式，浏览器解析时会说一句"不让用"。样式本来就不要，说的不是我们的页面
  const mine = problems.filter(x => !/inline style|apply a stylesheet/.test(x));
  problems.splice(0, problems.length, ...mine);
});
