// 论坛里天天做的事，真的点一遍：登录、注册、发帖、回帖、评论、草稿、实时推送、私信、看大图。
const path = require('node:path');
const { test, expect, login, BOSS, DOG, OWL, PASSWORD } = require('./site.js');

const phone = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true };
const picture = name => path.join(__dirname, '..', 'internal', 'web', 'static', name);

const submitReply = page => page.click('.reply-form button[type=submit]');
const lastFloor = page => page.locator('.posts > .post').last();

// 挑"闲聊灌水"：谁都能发，也没有求助、匿名那些特别的规矩
async function pickBoard(page) {
  const value = await page.locator('#board option', { hasText: '闲聊' }).first().getAttribute('value');
  await page.selectOption('#board', value);
}

// newThread 用编辑器发一个主题，停在帖子页
async function newThread(page, title, body) {
  await page.goto('/new');
  await pickBoard(page);
  const similar = page.waitForResponse(/\/similar\?/); // 写标题时会去问有没有相似的，问完再走：没问完就走，Safari 会报请求断了
  await page.fill('#title', title);
  await page.click('#body-ve');
  await page.keyboard.type(body);
  await similar;
  await page.click('form[action="/new"] button[type=submit]');
  await page.waitForURL(/\/t\/\d+/);
  return new URL(page.url()).pathname;
}

test('密码不对说清楚，对了能登录，也能退出', async ({ open, problems }) => {
  const page = await open('');
  await page.goto('/login');
  await page.fill('input[name=login]', OWL);
  await page.fill('input[name=password]', '不是这个密码');
  await page.press('input[name=password]', 'Enter');
  await expect(page.locator('main')).toContainText('密码不正确');
  await page.waitForLoadState();
  problems.length = 0; // 密码不对时回的是 4xx，本来就该这样

  await login(page, OWL);
  await expect(page.locator('body')).toHaveAttribute('data-uid', /^\d+$/);
  await page.goto('/u/' + encodeURIComponent('夜猫子'));
  await page.locator('main form[action="/logout"] button').click();
  await expect(page.locator('body')).not.toHaveAttribute('data-uid', /^\d+$/);
});

test('新人注册完就能发帖', async ({ open }) => {
  // 图形验证码机器认不出来，先让站长在后台关掉，顺便看看开关管不管用
  const boss = await open(BOSS);
  await boss.goto('/admin/captcha');
  await boss.uncheck('input[name=place][value=register]');
  await boss.locator('main form').filter({ has: boss.locator('input[name=place]') }).locator('button[type=submit]').click();
  await expect(boss.locator('main .callout-ok')).toBeVisible();

  const page = await open('', phone);
  await page.goto('/register');
  await page.fill('#username', '浏览器新人');
  await page.fill('#email', 'newcomer@example.com');
  await page.fill('#password', PASSWORD);
  await page.click('form[action*="register"] button[type=submit]');
  await page.waitForURL(u => u.pathname !== '/register');
  await expect(page.locator('body')).toHaveAttribute('data-uid', /^\d+$/);
});

// 网慢的时候等不及，又点了一下：只能交一次。
const slowPosts = async (page, sent) => {
  await page.route(u => u.origin === new URL(page.url()).origin, async r => {
    if (r.request().method() !== 'POST') return r.fallback();
    sent.push(new URL(r.request().url()).pathname);
    await new Promise(ok => setTimeout(ok, 400));
    await r.continue();
  });
};

// 两下隔一会儿：挨得太近，浏览器自己会把前一次作废，看不出毛病。
const twice = async (page, button) => {
  const b = await button.boundingBox();
  await page.mouse.click(b.x + b.width / 2, b.y + b.height / 2);
  await page.waitForTimeout(90);
  await page.mouse.click(b.x + b.width / 2, b.y + b.height / 2);
};

test('注册、改密码连点两下，只交一次', async ({ open }) => {
  const boss = await open(BOSS);
  await boss.goto('/admin/captcha');
  if (await boss.isChecked('input[name=place][value=register]')) {
    await boss.uncheck('input[name=place][value=register]');
    await boss.locator('main form').filter({ has: boss.locator('input[name=place]') }).locator('button[type=submit]').click();
    await expect(boss.locator('main .callout-ok')).toBeVisible();
  }

  const page = await open('');
  const sent = [];
  await page.goto('/register');
  await slowPosts(page, sent);
  await page.fill('#username', '手快的人');
  await page.fill('#email', 'twice@example.com');
  await page.fill('#password', PASSWORD);
  await twice(page, page.locator('form[action*="register"] button[type=submit]'));
  await page.waitForURL(u => u.pathname !== '/register');
  await expect(page.locator('body')).toHaveAttribute('data-uid', /^\d+$/);
  expect(sent.filter(p => p === '/register')).toHaveLength(1);

  await page.goto('/settings/login');
  const form = page.locator('form[action="/settings/password"]');
  await form.evaluate(f => { const d = f.closest('details'); if (d) d.open = true; });
  for (const i of await form.locator('input[type=password]').all()) await i.fill((await i.getAttribute('autocomplete')) === 'current-password' ? PASSWORD : 'another-password-9');
  await form.locator('button[type=submit]').scrollIntoViewIfNeeded();
  await twice(page, form.locator('button[type=submit]'));
  await expect(page.locator('main .callout-ok, main [role=status]').first()).toBeVisible();
  await expect(page.locator('body')).toHaveAttribute('data-uid', /^\d+$/); // 第二次交的旧密码已经不对了，会被退出去
  expect(sent.filter(p => p === '/settings/password')).toHaveLength(1);
});

test('发主题：加粗、列表、传图，发出去和写的一样', async ({ open }) => {
  const page = await open(DOG);
  await page.goto('/new');
  await pickBoard(page);
  await page.fill('#title', '浏览器发的主题');
  await page.click('#body-ve');
  await page.keyboard.type('普通的');
  await page.click('[data-ed="bold"]');
  await page.keyboard.type('粗的');
  await page.click('[data-ed="bold"]');
  await page.keyboard.press('Enter');
  await page.click('[data-ed="list"]');
  await page.keyboard.type('第一样');
  await page.keyboard.press('Enter');
  await page.keyboard.type('第二样');
  const [chooser] = await Promise.all([page.waitForEvent('filechooser'), page.click('form[action="/new"] .upload-btn')]);
  await chooser.setFiles(picture('clean-sky.webp'));
  await expect(page.locator('#body-ve img')).toBeVisible();
  await page.click('form[action="/new"] button[type=submit]');
  await page.waitForURL(/\/t\/\d+/);

  const body = page.locator('.post-body').first();
  await expect(page.locator('h1')).toHaveText('浏览器发的主题');
  await expect(body.locator('strong')).toHaveText('粗的');
  await expect(body.locator('li')).toHaveText(['第一样', '第二样']);
  const img = body.locator('img').first();
  await img.scrollIntoViewIfNeeded();
  await expect.poll(() => img.evaluate(e => e.complete && e.naturalWidth)).toBeGreaterThan(100);

  // 点开看大图，按 Esc 关上
  await img.click();
  await expect(page.locator('#lightbox [data-lb-stage] img')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.locator('#lightbox')).toBeHidden();
});

test('站长看别人的楼层：时间跟在名字后面，移上来才出现的按钮不占地方也不出界', async ({ open }) => {
  const page = await open(DOG);
  await newThread(page, '楼层头部的主题', '一楼');
  await page.click('#reply-body-ve');
  await page.keyboard.type('二楼');
  await submitReply(page);
  await expect(lastFloor(page)).toContainText('二楼');

  const boss = await open(BOSS);
  for (const width of [900, 1440]) {
    await boss.setViewportSize({ width, height: 800 });
    await boss.goto(new URL(page.url()).pathname);
    const at = () => lastFloor(boss).evaluate(e => {
      const r = s => e.querySelector(s).getBoundingClientRect(), [name, time, head, rest, reply] = ['.post-author', '.post-time', '.post-head', '.act-rest', '.act-reply'].map(r);
      return { drop: Math.round(time.top - name.top), left: rest.left >= head.left - 1, right: rest.right <= reply.left, row: Math.abs(rest.top - head.top) < 12, at: [time.top - e.getBoundingClientRect().top, head.height].map(Math.round) };
    });
    const before = await at();
    expect(before.drop, `${width} 宽，时间没掉到下一行`).toBeLessThan(10);
    expect(before).toMatchObject({ left: true, right: true, row: true });
    await lastFloor(boss).locator('.post-body').hover();
    await expect(lastFloor(boss).locator('.act-move')).toHaveCSS('opacity', '1');
    expect((await at()).at, '移上来那一行不跳').toEqual(before.at); // 和这层楼的顶上比：移过去时页面也许会滚一下
  }
});

test('回帖、点表情、评论不刷新整页，改了和删了都对', async ({ open }) => {
  const page = await open(DOG);
  await newThread(page, '回帖的主题', '一楼');
  await page.evaluate(() => (window.stay = true)); // 整页刷新过就没了

  await page.click('#reply-body-ve');
  await page.keyboard.type('二楼来了');
  await submitReply(page);
  await expect(lastFloor(page)).toContainText('二楼来了');
  await expect(page.locator('#reply-body')).toHaveValue('');

  const id = (await lastFloor(page).locator('.cm').getAttribute('id')).slice(2);
  await page.locator(`[data-cm-open="${id}"]`).first().click();
  await page.fill(`#cf${id} .cm-input`, '楼中楼');
  await page.press(`#cf${id} .cm-input`, 'Enter');
  await expect(page.locator(`#cm${id} .cm-body`)).toHaveText('楼中楼');

  await lastFloor(page).locator('.rx-add > summary').click();
  await lastFloor(page).locator('.rx-pick').first().click();
  await expect(page.locator(`#r${id} .rx`)).toHaveText(/1$/);
  expect(await page.evaluate(() => window.stay), '没有整页刷新').toBe(true);

  await lastFloor(page).locator('a[href$="/edit"]').click();
  await page.waitForURL(/\/p\/\d+\/edit/);
  await page.locator('.ve:visible').click();
  await page.keyboard.press('ControlOrMeta+End');
  await page.keyboard.type('，改过了');
  await page.locator('main form').filter({ has: page.locator('.ve') }).locator('button[type=submit]').last().click();
  await page.waitForURL(/\/t\/\d+/);
  await expect(lastFloor(page)).toContainText('二楼来了，改过了');

  await lastFloor(page).locator('.act-rest > .act-menu > summary', { hasText: '删除' }).click();
  await lastFloor(page).getByRole('button', { name: '确认删除' }).click();
  await expect(page.locator('main')).not.toContainText('二楼来了');
});

test('打赏以后，同一页上别的楼层和竞猜里的余额、能点的数额跟着变', async ({ open }) => {
  const page = await open(DOG);
  await page.goto('/');
  // 找一个竞猜帖：自己能押，也能给两层楼打赏
  let found = false;
  for (let id = 1; id <= 40 && !found; id++) {
    const res = await page.request.get(`/t/${id}`);
    const html = res.ok() ? await res.text() : '';
    if (!/class="wager-form"/.test(html) || (html.match(/act-tip/g) || []).length < 2) continue;
    found = true;
    await page.goto(`/t/${id}`);
  }
  expect(found, '演示数据里有竞猜帖').toBe(true);
  const boxes = page.locator('details.act-tip');
  const num = async (of, kind) => +(await of.locator(`[data-sand="${kind}"]`).first().textContent());
  const have = await num(boxes.nth(1), 'have'), left = await num(boxes.nth(1), 'left');
  expect(have).toBeGreaterThan(5);

  await boxes.first().locator('summary').click();
  await boxes.first().locator('.tip-amt[value="5"]').click();
  await expect(boxes.first().locator('.tip-note')).toContainText('5');
  for (const b of [boxes.first(), boxes.nth(1)]) {
    await expect(b.locator('[data-sand="have"]')).toHaveText(String(have - 5));
    await expect(b.locator('[data-sand="left"]')).toHaveText(String(left - 5));
    for (const amt of await b.locator('.tip-amt').all()) {
      const n = +(await amt.getAttribute('value'));
      expect(await amt.isDisabled(), `还能不能点 ${n}`).toBe(n > have - 5 || n > left - 5);
    }
  }
  await expect(page.locator('#wager [data-sand="have"]')).toHaveText(String(have - 5));

  // 反过来，押注以后打赏框里的也变；今天还能打赏多少不变
  await page.locator('#wager input[type=radio]:enabled').first().check({ force: true });
  const bet = +(await page.inputValue('#wager input[name=amount]'));
  await page.click('#wager .wager-go');
  await expect(boxes.nth(1).locator('[data-sand="have"]')).toHaveText(String(have - 5 - bet));
  await expect(boxes.nth(1).locator('[data-sand="left"]')).toHaveText(String(left - 5));

  // 花得只剩 3 粒、一粒不剩：填着的跟着降，没有可押的时候按钮点不了
  const now = (n) => page.evaluate((n) => {
    const b = document.createElement('div');
    b.setAttribute('data-have', n);
    document.body.append(b);
    htmx.trigger(b, 'htmx:load', { elt: b });
    b.remove();
  }, n);
  await page.fill('#wager input[name=amount]', '10');
  await now(3);
  await expect(page.locator('#wager input[name=amount]')).toHaveValue('3');
  await expect(page.locator('#wager .wager-go')).toBeEnabled();
  await now(0);
  await expect(page.locator('#wager .wager-go')).toBeDisabled();
  await now(50);
  await expect(page.locator('#wager .wager-go')).toBeEnabled();
});

test('别人回了帖，开着的那页会说有新的', async ({ open }) => {
  const dog = await open(DOG);
  const live = dog.waitForResponse(/\/live\?/); // 推送的连接接上了
  const thread = await newThread(dog, '两个人看的主题', '一楼');
  await live;
  const owl = await open(OWL, phone);
  await owl.goto(thread);
  await owl.click('#reply-body-ve');
  await owl.keyboard.type('手机上回的');
  await submitReply(owl);
  await expect(lastFloor(owl)).toContainText('手机上回的');

  await dog.click('#live-pill');
  await expect(lastFloor(dog)).toContainText('手机上回的');
  await expect(dog.locator('#live-pill')).toBeHidden();
  // 右边的楼层尺、参与的人跟着变
  await expect(dog.locator('#side-depth .rl-bot')).toHaveText(/2 楼/);
  await expect(dog.locator('#side-count')).toHaveText('2 人');
  await expect(dog.locator('#side-who .av')).toHaveCount(2);

  await dog.click('#reply-body-ve');
  await dog.keyboard.type('楼主也回一句');
  await submitReply(dog);
  await expect(dog.locator('#side-depth .rl-bot')).toHaveText(/3 楼/);
  await expect(dog.locator('#side-depth .rl-op')).toHaveCount(2);
});

test('没写完的留着：刷新还在，换一台设备也在，发出去就没了', async ({ open }) => {
  const page = await open(DOG);
  const thread = await newThread(page, '草稿的主题', '一楼');
  await page.click('#reply-body-ve');
  await page.keyboard.type('写了一半');
  const note = page.locator('form[data-draft-sync] [data-draft-note]');
  await expect(note).toHaveAttribute('data-state', 'synced');
  await page.reload();
  await expect(page.locator('#reply-body-ve')).toHaveText('写了一半');

  const other = await open(DOG, phone);
  await other.goto(thread);
  await expect(other.locator('#reply-body-ve')).toHaveText('写了一半');
  await submitReply(other);
  await expect(lastFloor(other)).toContainText('写了一半');
  await page.reload();
  await expect(page.locator('#reply-body')).toHaveValue('');
});

test('断网时回帖，写的字还在，会说没发出去', async ({ open, problems }) => {
  const page = await open(DOG);
  await newThread(page, '断网的主题', '一楼');
  await page.route('**/t/*/reply', r => r.abort());
  await page.click('#reply-body-ve');
  await page.keyboard.type('断网时写的');
  await submitReply(page);
  await expect(page.locator('#req-err')).toBeVisible();
  await expect(page.locator('#reply-body')).toHaveValue('断网时写的');
  problems.length = 0; // 断网时 htmx 会在控制台记一笔
});

test('私信发得到，对方铃铛旁边有数', async ({ open }) => {
  const dog = await open(DOG);
  const owl = await open(OWL);
  await owl.goto('/messages/' + encodeURIComponent('小狗子'));
  await owl.fill('#dm-body', '在吗，问你个事');
  await owl.click('.dm-compose button[type=submit]');
  await expect(owl.locator('.dm-mine').last()).toContainText('在吗，问你个事');
  await dog.goto('/messages');
  await expect(dog.locator('.dm-convs')).toContainText('在吗，问你个事');
});

test('没开脚本也能登录、发帖、回帖', async ({ open }) => {
  const page = await open('', { javaScriptEnabled: false });
  await login(page, OWL);
  await page.goto('/new');
  await pickBoard(page);
  await page.fill('#title', '没开脚本发的');
  await page.fill('#body', '**一样**能发');
  await page.click('form[action="/new"] button[type=submit]');
  await page.waitForURL(/\/t\/\d+/);
  await expect(page.locator('.post-body strong')).toHaveText('一样');
  await page.fill('#reply-body', '回帖也行');
  await submitReply(page);
  await expect(lastFloor(page)).toContainText('回帖也行');
});

test('换外观、深浅、语言，下一页还是这样', async ({ open }) => {
  const page = await open('');
  await page.goto('/');
  for (const skin of ['clean', 'muse', 'nano', 'tide']) {
    await page.goto(`/skin/${skin}?next=/`);
    await expect(page.locator('html')).toHaveAttribute('data-skin', skin);
  }
  await page.goto('/mode/dark?next=/');
  const dark = await page.evaluate(() => getComputedStyle(document.body).colorScheme + getComputedStyle(document.documentElement).colorScheme);
  expect(dark).toContain('dark');
  await page.goto('/lang/en?next=/search');
  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  await page.goto('/');
  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
});

test('搜得到，搜索词不会变成代码', async ({ open }) => {
  const page = await open('');
  await page.goto('/search?q=' + encodeURIComponent('亲戚'));
  await expect(page.locator('main a[href^="/t/"]').first()).toBeVisible();
  await page.goto('/search?q=' + encodeURIComponent('<img src=x onerror=alert(1)>'));
  await expect(page.locator('main img[src=x]')).toHaveCount(0);
});

test('星图：发了照片就在，点开看大图，后退关上还在星图', async ({ open }) => {
  const owl = await open(OWL);
  await owl.goto('/new');
  await pickBoard(owl);
  await owl.fill('#title', '带照片的主题');
  const [chooser] = await Promise.all([owl.waitForEvent('filechooser'), owl.click('form[action="/new"] .upload-btn')]);
  await chooser.setFiles(picture('tide-whale.webp'));
  await expect(owl.locator('#body-ve img')).toBeVisible();
  await owl.click('form[action="/new"] button[type=submit]');
  await owl.waitForURL(/\/t\/\d+/);

  const page = await open('', phone);
  await page.goto('/pics');
  await page.locator('.pic-a').first().click();
  await expect(page.locator('#lightbox [data-lb-stage] img')).toBeVisible();
  await expect(page.locator('#lightbox')).toContainText('带照片的主题');
  await page.goBack();
  await expect(page.locator('#lightbox')).toBeHidden();
  await expect(page).toHaveURL(/\/pics$/);

  // 四种风格各有各的样子：图和标题都看得见；简约的标题在图下面，别的压在图上
  for (const skin of ['tide', 'muse', 'nano', 'clean']) {
    const p = await open('', { skin });
    await p.goto('/pics');
    const tile = p.locator('.pic.big').first();
    await expect(tile.locator('.pic-img')).toBeVisible();
    await expect(tile.locator('.pic-cap')).toHaveCSS('opacity', '1');
    await expect(tile).toHaveCSS('transform', 'none'); // 等它升上来停住
    const [img, cap] = [await tile.locator('.pic-img').boundingBox(), await tile.locator('.pic-cap').boundingBox()];
    expect(cap.y >= img.y + img.height - 1, skin).toBe(skin === 'clean');
  }
});
