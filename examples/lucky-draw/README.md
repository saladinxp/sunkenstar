# 幸运转盘

[English](#lucky-wheel)

一个外接应用的例子：花 5 星砂转一次，中了发星砂，中大奖在论坛里通知他。在论坛首页的卡片上点一下就能转，也能用论坛账号登录到它自己的网页上转。一个 Python 文件（`lucky.py`）加一张图，只用标准库，照着改就能做自己的。

外接应用在自己的服务器上跑，用一把密钥和论坛说话，**不装进论坛**：它坏了、停了，论坛照常。

## 跑起来

1. 后台“插件 → 外接应用”接一个：
   - 它的网址：`http://127.0.0.1:9100`
   - 登录后跳回的地址：`http://127.0.0.1:9100/back`
   - 能做的事：勾“查会员”“加减星砂”“给会员发通知”
   - 每天最多加多少星砂：比如 500。密钥万一丢了，一天最多多出来这么多
2. 记下 `client_id` 和 `ssapp_` 开头的密钥（只显示一次），然后：

   ```bash
   export FORUM_URL=https://你的论坛
   export CLIENT_ID=后台写着的
   export CLIENT_SECRET=ssapp_开头的
   python3 lucky.py
   ```

3. 打开 `http://127.0.0.1:9100`。
4. 想让它在论坛里露面：回到后台点开它，“在论坛里露面”里打开首页（帖子里、个人主页随你），“按钮按下去问哪里”填 `http://127.0.0.1:9100/forum`，点“存好”。它一小时看一次能放在哪，等不及就重新运行一次 `lucky.py`。

放到公网上：前面放一个 Caddy 或 Nginx 做 https，`SELF_URL` 设成它的网址，后台登记的几个地址也改成一样的。换端口用 `PORT`，记录放在哪用 `DB`。

## 照着改的时候看这几处

- **登录**（`/login`、`/back`）：标准的 OAuth 2.0 授权码，用现成的库也行。`state` 要核对，不然别人能让会员登成另一个号。认人用 `sub`（会员编号），名字会改。
- **扣星砂、发奖**（`spin`）：每一笔带一个自己起的 `key`。先把这一把记下来再扣，没收到回应就用同一个 `key` 原样再发，不会扣两次；发不出奖就用 refund 退回去。
- **卡片**（`card`、`show`）：只发字、数和图，样子由论坛画。内容变了再发一次；转的人多时攒着发（这里最多三秒一次），接口有次数限制，留给扣星砂用。
- **收按钮**（`forum`、`pressed`）：先验签。论坛给每次点击一个编号（`id`），拿它当扣星砂的 `key`：他没等到结果点了“再试一次”，来的还是同一个，还他上次的结果就行。8 秒里要回话。
- **密钥**只放在服务器上，别写进网页、手机应用和公开的仓库。丢了就在后台换一把。
- **名字**（`AGENT`）：请求头 `User-Agent` 写上你自己程序的名字。论坛放在 Cloudflare 后面时，Python 自带的那个名字默认会被它拦下，登录时就报 403。
- 会员随时能在账号设置里取消同意，之后扣星砂和发通知会返回 403，请他重新登录一次就好。
- 如果你的论坛里星砂能用钱买到，别开这种碰运气的玩法，很多地方当赌博管。

全部能做的事看论坛的 `/api/v1`。论坛里有人发帖、签到、打赏时想马上知道，用 [Webhook](../../docs/develop.md#webhook)。

---

# Lucky wheel

A sample connected app: members spend 5 stardust per spin, win stardust, and get a forum notification for a big win. They can spin right from a card on the forum's front page, or sign in to its own page with their forum account. One Python file and a picture, standard library only. Copy it and build your own.

A connected app runs on its own server and talks to the forum with a secret key. Nothing is installed into the forum, so if the app breaks, the forum keeps running.

1. In the forum, go to Admin → Plugins → Connected apps and add one. Website `http://127.0.0.1:9100`, redirect address `http://127.0.0.1:9100/back`, and allow looking up members, changing stardust and sending notifications. Set a daily stardust limit such as 500: if the key ever leaks, that is the most it can hand out in a day.
2. Copy the `client_id` and the key that starts with `ssapp_` (shown once), then run:

   ```bash
   export FORUM_URL=https://your-forum
   export CLIENT_ID=...
   export CLIENT_SECRET=ssapp_...
   python3 lucky.py
   ```

3. Open `http://127.0.0.1:9100`.
4. To have it show up on the forum, open it in the admin panel again, switch on the front page (and threads or profiles if you like) under “Show up on the forum”, set “Where buttons ask” to `http://127.0.0.1:9100/forum` and save. It checks once an hour where it may appear; restart `lucky.py` if you don't want to wait.

To put it online, run it behind Caddy or Nginx with https, set `SELF_URL` to its address, and register the same addresses in the forum. `PORT` and `DB` change the port and the database file.

Set `AGENT` to your own app's name. It is sent as the `User-Agent`; if the forum is behind Cloudflare, Python's default one is blocked with a 403 before it reaches the forum.

Things to keep when you adapt it:

- Check `state` when the member comes back, and recognise people by `sub`, since names can change.
- Give every stardust change its own `key`, and write it down before you call. If no answer comes back, send the same request again: the same key only counts once.
- Cards (`card`, `show`) are text, numbers and pictures; the forum draws them. Send one again only when something changes, and batch the updates when it gets busy (at most one every three seconds here): the API is rate limited, and stardust needs that room.
- Buttons arrive at `/forum` (`pressed`). Check the signature first. Every press has an `id`: use it as the stardust `key`, so “Try again” never charges twice. Answer within 8 seconds.
- Keep the key on your server, never in a web page or a mobile app.
- If stardust can be bought with real money on your forum, don't run games of chance with it. Many places treat that as gambling.

See `/api/v1` on your forum for everything an app can do.
