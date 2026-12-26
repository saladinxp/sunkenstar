# 二次开发

想改沉星、给它加东西、把它和别的程序接起来，看这一篇。为什么这样设计写在 [design.md](design.md) 里，这里只说怎么动手。

先看要不要改代码。很多事不用：

| 想做的事 | 办法 |
|---|---|
| 换颜色、logo、字体大小、藏掉某一块 | 后台“站名和外观”，里面的“自定义样式”能写 CSS |
| 有新帖、有举报时通知群里或者别的程序 | [群通知和 Webhook](#webhook) |
| 用脚本或者 AI 发帖、建版块、处理帖子 | [接口和 MCP](#接口和-mcp) |
| 改页面上写的字、加页面、加功能 | 改代码，往下看 |

## 跑起来

要 Go 1.26 以上，别的都不用装：数据库默认是 SQLite，页面不用 Node 打包。

```bash
make seed
```

```bash
make run
```

`make seed` 写进一批演示数据（只能写进空的库），写完会说密码是什么，管理员是 `demo1@example.com`。`make run` 编译并启动，打开 `http://127.0.0.1:8080`。数据都在 `./data`，删掉这个目录就从头来。

改了 `*.templ` 或者 `internal/ent/schema/` 里的文件，先重新生成代码再编译：

```bash
make generate
```

## 代码怎么分

一个请求从上往下走：

1. `internal/web/handlers.go` 开头是全部路由，一行一个，写着谁能进：`s.requireUser`（登录的人）、`s.requireAnyMod`（版主）、`s.requireAdmin`（管理员）。
2. 处理函数在 `internal/web/`，读参数、调业务、出页面，不直接改数据库。
3. 业务在 `internal/forum/`，都是 `forum.Service` 的方法。权限、积分、通知、敏感词在这里管，网页、接口、MCP 调的是同一个函数。
4. 数据库用 [Ent](https://entgo.io)，表定义在 `internal/ent/schema/`，那个目录外面的都是生成的，不要手改。
5. 页面是 [templ](https://templ.guide) 模板，在 `internal/web/views/`。`*_templ.go` 是生成的，不要手改。
6. 样式在 `internal/web/static/app.css`，四种风格各有一个 `skin-*.css`。脚本是 `app.js` 和 `editor.js`，页面局部刷新用 [HTMX](https://htmx.org)。

别的目录做什么，见 README 的“开发”一节。

## 加一个小功能

首页的“随便逛逛”是最小的例子，三处就够：

- `internal/forum/random.go`：`RandomThread` 挑一个这个人看得到的主题；
- `internal/web/random.go`：处理函数，算出去哪、跳过去；
- `internal/web/handlers.go`：一行路由 `mux.HandleFunc("GET /random", s.random)`。

要出页面的话，再加一个 `views/xxx.templ`：

```go
templ HelloPage(p Page, name string) {
	@Layout(p) {
		<h1 class="form-title">{ i18n.T(ctx, "hello.title", name) }</h1>
	}
}
```

处理函数里：

```go
func (s *Server) hello(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := "游客"
	if u := currentUser(ctx); u != nil {
		name = u.Username
	}
	s.render(w, r, http.StatusOK, views.HelloPage(s.page(r, i18n.T(ctx, "hello.title", name)), name))
}
```

**自己的代码放在自己的文件里**，路由那几行单独放一段。以后[跟上游合并](#跟着上游更新)时冲突会少很多。

几条要守的：

- **先想谁能看。** 按编号取帖子用 `s.svc.ThreadFor(ctx, id, currentUser(ctx))`、`PostFor`，不该他看的会返回错误，交给 `s.handleErr(w, r, err)` 就行。直接用 `s.svc.DB()` 查的，要自己管版块权限、删掉的帖子和匿名主题。显示作者用 `views.AuthorName`，匿名主题里会写成代号。
- **不能有内联的脚本和样式。** 安全策略（CSP）只认本站的文件，`onclick="…"`、`style="…"`、`<script>…</script>` 都不会生效。脚本写进 `app.js`，样式写进 `app.css`。
- **没有脚本也要能用。** 表单就是普通的 POST，做完跳转；HTMX 只是让它不整页刷新。
- **跨站请求不用另外防**，全站的中间件管着；但是改数据的一定要用 POST，不要用 GET。

## 加文案

所有字都在 `internal/i18n/messages.go`，中文一张表、英文一张表，键要一样，少一个测试会报错。模板里写 `i18n.T(ctx, "键", 参数…)`。只改几个词也在这里改。

命令行、日志和报错不走这张表：代码里直接写中文，用 `say.Errorf`、`say.Printf` 这些（和 `fmt` 里的同名函数一样用，日志照常 `log.Info`），再到 `internal/say/english.go` 里加一行英文。漏了，或者 `%s` 对不上，测试会指出来是哪一句。

繁体不用写，从简体生成。改了中文以后跑一下（`make generate` 也会跑），忘了的话测试会提醒：

```bash
go run ./tools/zhtw
```

转得不对的词写进 `tools/zhtw/words.go` 再跑一遍，不要直接改 `messages_tw.go`，下次生成会盖掉。

## 加字段、加表

1. 改 `internal/ent/schema/` 里的文件。老数据没有这个字段，所以新字段要给默认值，或者 `Optional()`。
2. `make generate`。
3. 启动时自动改表，**只加不删**：删掉、改名的字段在数据库里还留着，要自己处理。
4. 加的是新表时，在 `internal/backup/sync.go` 的 `entityTables` 加一行，不停机换服务器才会带上它；备份包自动就有。漏了测试会报错。

写数据放在事务里：

```go
err := s.tx(ctx, func(tx *ent.Tx) error {
	// 用 tx，不要用 s.db
	return tx.Thread.UpdateOneID(id).SetTitle(title).Exec(ctx)
})
```

只是几个开关的话不用建表，存成一条设置：`s.loadJSON(ctx, "myplugin", &v)` 读，`s.saveJSON(ctx, 管理员, "myplugin", v, false)` 写。有缓存，每次请求都读也不要紧；跟着备份走。

## 加后台页面

1. `handlers.go` 加路由，套上 `s.requireAdmin`；
2. `views/side.go` 的 `adminGroups` 加一行，一类最多 5 页；
3. `messages.go` 加 `find.<Key>`，一句话说这页能做什么，“找设置”搜的就是它；
4. `pages_test.go` 里的页数跟着改。

页面照着 `views/webhooks.templ`（一项一张卡、最下面加新的）写最省事。下载备份、改别人身份这类要紧的操作，路由上再套一层 `s.confirm(…)`，会先让他输密码。

## 有事发生时做点什么

发帖、回帖、注册、举报这些事做成以后（数据库事务提交了），会发一个 `forum.Event`。种类列在 `internal/forum/forum.go`。

网页层在 `internal/web/live.go` 的 `onEvent` 里收。想接自己的，在它最后加一行调你的函数。**它不能等**：发帖的人在等着这个函数返回，慢的事要放到后台去做，写法看 `internal/web/webhooks.go`。

不想改代码，用 Webhook。

## Webhook

后台“站点 → 群通知”里加一个地址，勾上要哪些事。飞书、钉钉、企业微信、Discord、Slack 的群机器人地址会认出来，发一段文字；**别的地址收到的是 JSON**：

```
POST /你的路径
Content-Type: application/json; charset=utf-8
User-Agent: SunkenStar/0.9.2
X-SunkenStar-Event: thread.created
X-SunkenStar-Delivery: 5f0c1e0f5d2b4a5e9a7c3d21
X-SunkenStar-Signature: sha256=…
```

```json
{
  "event": "thread.created",
  "id": "5f0c1e0f5d2b4a5e9a7c3d21",
  "time": "2026-12-23T08:00:00Z",
  "site": {"name": "沉星", "url": "https://forum.example.com"},
  "data": {
    "thread": {
      "id": 12, "title": "周末去哪玩", "url": "https://forum.example.com/t/12",
      "board": {"slug": "chat", "name": "闲聊灌水"},
      "author": "阿猫", "anonymous": false, "created_at": "2026-12-23T08:00:00Z"
    },
    "post": {
      "id": 34, "floor": 1, "url": "https://forum.example.com/t/12#f1",
      "author": "阿猫", "excerpt": "正文开头，最多 500 个字", "created_at": "2026-12-23T08:00:00Z"
    }
  }
}
```

| 事件 | 什么时候 | `data` 里有 |
|---|---|---|
| `thread.created` | 有新主题；先审后发的，通过以后才算 | `thread`、`post`（1 楼） |
| `post.created` | 有新回帖，楼中楼不算 | `thread`、`post` |
| `comment.created` | 有新的楼中楼；先审后发的，通过以后才算 | `thread`、`post`（它挂在哪层楼下面）、`comment`：`id`、`url`、`author`、`author_id`、`reply_to_author`（回复的是谁，直接评论那层楼时没有）、`excerpt`、`created_at` |
| `comment.deleted` | 删了一条楼中楼，禁言时一起清掉的也算 | `deleted`：`thread_id`、`post_id`、`floor`、`comment_id`。不带内容。整层楼、整个主题删掉时，下面的楼中楼不再一条条说 |
| `user.registered` | 有人注册 | `user`：`id`、`name`、`url`、`created_at` |
| `report.created` | 有人举报，或者敏感词、AI 自动举报 | `report`：`id`、`reason`（`spam` `abuse` `illegal` `other` `words` `ai`）、`note`、`url`，帖子已经先藏起来、等版主看的还有 `hidden: true`；帖子是谁都能看的，还有 `thread`、`post` |
| `post.updated` | 改了帖子（1 楼也算）；只换标签不算 | `thread`、`post`、`by`：谁改的 |
| `post.deleted` | 删了，或者先藏起来了 | `deleted`：`thread_id`，删的是一层楼时还有 `post_id`、`floor`。不带内容 |
| `post.reacted` | 有人点表情，取消不算 | `thread`、`post`、`by`、`reaction`：哪个表情 |
| `post.tipped` | 有人打赏 | `thread`、`post`、`by`、`amount` |
| `thread.featured` | 加了精华 | `thread`、`post`、`by` |
| `post.accepted` | 求助帖采纳了一层 | `thread`、`post`（采纳的那一层）、`by` |
| `user.checkin` | 有人签到 | `user`、`streak`：连续几天 |
| `user.level` | 有人升级 | `user`、`level` |
| `shop.ordered` | 有人在商城换东西 | `user`、`order`：`id`、`name`、`kind`（`badge` `code` `manual` `vip`）、`price`、`status`（`wait` 是等管理员处理）、`url`。不带兑换码和用户填的话 |
| `held.created` | 有帖子等审核 | `held`：`id`、`kind`（`thread` `reply` `comment`）、`url`；是回帖时还有 `thread` |
| `ping` | 点了“发一条试试” | `ping`：一句话 |

`thread`、`post`、`comment` 里的 `author_id` 是用户编号，和[外接应用](#外接应用)登录时拿到的 `sub`、接口里的 `author_id` 是同一个，匿名主题里没有，注销了的人也没有。拿它能[查这个人发过什么](#接口和-mcp)。`by` 和 `user` 一样，匿名主题里也不写。

以后只加字段，不改、不删已经有的；碰到不认识的字段和事件，跳过就行。

- **只有游客看得到的内容。** 要登录或者版主才能看的版块不发，匿名主题写代号，剧透和回复可见的内容换成方块。等审核的只说有，不带内容。
- **回 2xx 就算收到**，10 秒以内要回。连不上、回 5xx 或者 429，过 10 秒、再过 1 分钟各试一次；还不行就放弃这一条。回别的 4xx 不再试。跳转不跟。
- **同一条重发时 `id` 不变**，可能收到两次，用它去重。
- **你的程序自己发的也会推给你。** 收到就自动回一句的，先看 `author_id` 是不是自己（`GET /api/v1/me` 里的 `posts_as_id`），不然会一直自己回自己。匿名主题里认不出来，别在那里自动回。
- **不保证一条不漏。** 排着的消息只在内存里，论坛重启时没发出去的就没了；一个地址最多攒 200 条。一条都不能漏的，隔一会儿用[接口](#接口和-mcp)的 `GET /api/v1/threads` 对一遍。

核对签名：用后台那页写着的“签名密钥”，对**收到的原始正文**（不要先解析再转回去）算 HMAC-SHA256，和 `X-SunkenStar-Signature` 比。Python 的例子：

```python
import hashlib, hmac, json
from http.server import BaseHTTPRequestHandler, HTTPServer

SECRET = b"后台那页的签名密钥"

class Hook(BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        want = "sha256=" + hmac.new(SECRET, body, hashlib.sha256).hexdigest()
        if not hmac.compare_digest(want, self.headers.get("X-SunkenStar-Signature", "")):
            self.send_error(401)
            return
        self.send_response(204)
        self.end_headers()
        m = json.loads(body)
        if m["event"] == "thread.created":
            print("新主题：", m["data"]["thread"]["title"], m["data"]["thread"]["url"])

HTTPServer(("127.0.0.1", 9000), Hook).serve_forever()
```

和论坛在同一台机器上时，地址填 `http://127.0.0.1:9000/`；论坛跑在 Docker 里的话，`127.0.0.1` 是容器自己，要填那个程序的容器名或者内网地址。公网上的必须是 https。

## 接口和 MCP

`GET /api/v1` 是接口说明，直接打开就能看；MCP 在 `/api/mcp`。令牌在后台“API 令牌”里生成，现在只有管理员能生成，能做的是看帖子、查一个人发过什么、发帖、传图片、发楼中楼、点表情、建版块、处理帖子。用法见 README 的“API 令牌”一节。

楼中楼和点表情这样调（外接应用勾了“发帖、回帖”也能用，请求头换成它的密钥）：

```bash
# 看 34 号楼层下面的楼中楼，回复其中 56 号那条
curl https://你的论坛/api/v1/posts/34/comments -H "Authorization: Bearer 令牌"
curl https://你的论坛/api/v1/posts/34/comments -H "Authorization: Bearer 令牌" -d '{"body":"说得对","reply_to_comment":56}'

# 点一个 👍，再取消
curl https://你的论坛/api/v1/posts/34/reactions -H "Authorization: Bearer 令牌" -d '{"emoji":"like"}'
curl -X DELETE https://你的论坛/api/v1/posts/34/reactions/like -H "Authorization: Bearer 令牌"
```

`34` 是楼层编号（`GET /threads/{id}` 返回的 `posts` 里的 `id`），不是第几楼。点表情重发一遍还是点着，不会变成取消；楼中楼重发一遍就是两条，没收到回应时先看一眼有没有发出去。

传图片发的是文件，不是 JSON，放在表单的 `file` 里，或者请求体直接就是图片：

```bash
curl https://你的论坛/api/v1/images -H "Authorization: Bearer 令牌" -F "file=@photo.jpg"
# {"url":"https://你的论坛/uploads/2026/12/….jpg","markdown":"![](/uploads/2026/12/….jpg)","width":1920,"height":2560}
```

写进正文用 `markdown` 那一段，方括号里可以填图片的说明；`url` 给别处用。最大多少 MB 看 `GET /me` 里的 `image_max_mb`，0 是站长关了上传。每个令牌、每个应用 24 小时最多 200 张（满了回 `429 daily_limit`），平均 5 秒一张，能连着传 10 张。同一张图传几遍都是一个地址，没收到回应就再传一遍。

查一个人发过什么，API 令牌和外接应用都行，不用勾权限：

```bash
# 12 号用户发过的主题和回帖，新的在前；写名字也行，只要主题就加 only=threads
curl "https://你的论坛/api/v1/members/12/posts?page=1" -H "Authorization: Bearer 令牌"
curl "https://你的论坛/api/v1/members/bob/posts?only=threads" -H "Authorization: Bearer 令牌"
```

返回的 `total` 是一共几条，`pages` 是几页。编号就是别处的 `author_id`；中文名字放在地址里要转码，名字全是数字的前面加 `@`。匿名发的不在里面，也不算进总数。

想加一个接口，在 `internal/web/api_ops.go` 的 `apiOps` 加一项：名字、方法和路径、要什么权限、参数、怎么做。REST 接口、说明和 MCP 工具都从这一项生成。收文件的加上 `file: true`，照 `internal/web/api_images.go` 写：MCP 的工具收不了文件，要另外给个办法。

## 外接应用

想让用户用论坛账号登录你的程序，或者加减星砂、给会员天数、发勋章、发通知，不用改论坛的代码，也不用装进来：管理员在后台“插件 → 外接应用”接上，拿到 `client_id` 和 `ssapp_` 开头的密钥，程序在自己的服务器上跑。

**先看能跑的例子**：[`examples/lucky-draw`](../examples/lucky-draw)，一个 Python 文件，登录、扣星砂、发奖、退款、发通知都有，断在半路也不会多扣多发。

**用论坛账号登录**是标准的 OAuth 2.0 授权码方式，大多数语言有现成的库，填上这几个：

| | |
|---|---|
| 授权地址 | `https://你的论坛/oauth/authorize` |
| 换令牌 | `https://你的论坛/oauth/token`（密钥放 Basic 认证或者表单里都行） |
| 用户信息 | `https://你的论坛/oauth/userinfo` |
| 用户编号在哪 | `sub`。名字会改，别用名字认人 |

- 跳回的地址要和后台登记的一个字都不差，不然不跳。`state` 要自己核对；支持 PKCE（S256）。
- `scope` 不用写，能做什么是后台勾的。用户同意了几样，看 `userinfo` 里的 `allowed`。
- 访问令牌只能问“来的是谁”，一小时过期，没有刷新令牌。别的事都用应用自己的密钥去做，用户同意过就行，他不在线也可以。

**别的事**是普通的 HTTP 接口，密钥放在请求头 `Authorization: Bearer ssapp_…`。比如扣 5 星砂：

```bash
curl https://你的论坛/api/v1/members/12/coins -H "Authorization: Bearer ssapp_…" \
  -d '{"amount":-5,"key":"order-1001","reason":"买贴纸"}'
```

- **`key` 是你给这一笔起的编号**，同一个只算一次。没收到回应、收到 5xx 或者 429，用同一个 `key` 原样再发，不会扣两次。先把编号记下来再发，断电了也接得上。
- 扣错了、东西发不出去，用 `POST /members/{id}/refund` 退，不算在每天加星砂的上限里。
- 常见的回应：`409 not_enough` 星砂不够，一点没扣；`403 not_allowed` 用户没同意过或者取消了，请他重新登录一次；`403 coin_cap` 今天加的到上限了。

卖月卡的小店，收了钱给用户开通 30 天会员（没到期的往后加，不用用户先同意）：

```bash
curl https://你的论坛/api/v1/members/12/vip -H "Authorization: Bearer ssapp_…" \
  -d '{"days":30,"key":"order-1002"}'
```

- `key` 和上面一样用，回应里的 `until` 是会员到什么时候。
- 用户退单，用 `POST /members/{id}/vip/refund` 带上同一个 `key`，收回这一笔里还没用完的天数，别处来的不动。回应里的 `days` 是负数，收回了几天；已经用完了就是 0，按你自己的规矩决定退不退钱。
- 常见的回应：`403 vip_cap` 今天给的到上限了，上限是站长填的，默认是 0；`403 vip_off` 站长没打开会员插件；`409 vip_full` 他的会员已经一直有效了。收到这几个就是一天也没开通，别留着他的钱，退给他或者找站长。

两样都要知道的：

- 平均每秒 10 次，能攒 120 次。全部接口看论坛的 `/api/v1`。
- 请求头 `User-Agent` 写上你自己程序的名字，比如 `my-app/1.0`。论坛放在 Cloudflare 后面时，不写名字的 Python 程序（`Python-urllib`）默认会被它拦下，回 403，正文是 `error code: 1010`。
- 想马上知道论坛里发生了什么，用 [Webhook](#webhook)，不用一直来问。

## 官方插件

论坛自带、默认关着、站长按需打开的功能。自己加功能时，不想每个站都看到，也可以这么做：

1. 在 `internal/forum/plugins.go` 的 `Plugins` 里登记一个代号，比如 `quiz`；文案加 `plugin.quiz` 和 `plugin.quiz_hint`，中英文都要。后台“官方插件”页就会多一张卡和一个开关，不用写页面。
2. 大家看的页面开头问一句 `s.svc.PluginOn(ctx, forum.PluginQuiz)`，没开就 404；菜单入口也看它。可以照着 `internal/web/shop.go`、`internal/web/vip.go` 写。
3. 要设置的，后台页放在 `/admin/plugins/<代号>`，并且不看开关：站长要能先设好再打开。
4. 关掉不删数据。

它和论坛是同一个程序，权限、事务、加表、注销和导出这些规矩都和[别的功能](#加一个小功能)一样。

## 改外观

- **只改自己的站**：后台“站名和外观”里有“自定义样式”，直接写 CSS，不用改代码，升级也不会丢。
- **做一个能给别人用的外观**：写成风格包，一个 CSS 文件，不用改代码，见下面。
- **颜色**用变量，不要写死，白天黑夜和几套配色才都对：`--bg` `--card` `--soft` `--line` `--ink` `--ink-2` `--ink-3` `--accent` `--on-accent`，要红色用 `--p-red`。定义在 `app.css` 开头。
- **加一套配色**：`internal/theme/theme.go` 的 `Names` 加名字，`app.css` 照着别的写一组 `--l-*`（白天）和 `--d-*`（黑夜），`messages.go` 加名字。
- **加一种风格**：`theme.go` 的 `Skins` 加名字，新建 `static/skin-<名字>.css`。风格能换布局：首页、列表这些模板里按 `p.Skin` 分开写，先照着 `skin-clean.css` 改一份看看。

- **加一个版块图标**：`internal/forum/boardicon.go` 的 `BoardIcons` 加名字，想让它自动配上就在 `iconWords` 里加几个词；`internal/web/views/boardicon.go` 的 `iconPaths` 写 24×24 的描边路径，`messages.go` 加 `icon.<名字>`。

### 风格包

风格包是盖在自带风格上面的一层样式：一个 `.css` 文件，站长在后台“站名和外观 → 风格包”传上去，访客就能在外观菜单里选，也能设成默认。先在那一页点“下载样板”，那个文件能直接装，照着改就行（源文件是 `internal/theme/sample-pack.css`）。

文件最前面要有一段注释，写着它是谁：

```css
/*
名字: 纸页
基于: clean
作者: 沉星
版本: 1.0
说明: 米黄的纸、朱红的印、宋体标题，适合读长文章
网址: https://example.com
*/
```

- **名字**和**基于**一定要写，别的可以不写。英文写成 `Name`、`Base`、`Author`、`Version`、`About`、`URL` 也认。
- **基于**是盖在哪种自带的风格上面：`muse`、`nano`、`clean`、`tide`。页面结构跟它一样，风格包只管样子；要换布局，得改代码加一种风格。
- 名字一样的再传一次就是更新，访客不用重新选。
- 最大 400 KB，一个站最多装 8 个。文件要存成 UTF-8。
- **不能引用别的网站**：图片、字体、`@import` 都不行，注释里写了网址也会被拦下来（最前面那段除外）。小图写成 `data:`，大图先传到论坛，用 `/uploads/` 开头的地址；论坛装在子路径下的，前面加上那个子路径。字体用访客电脑上有的，`data:` 的字体浏览器不会加载。
- 白天、黑夜、手机宽度都要看一遍。颜色尽量只改 `--l-*` 和 `--d-*` 那两组变量，别处会跟着变。
- 窗口宽 2000 像素以上时整页会放大（1.1 到 1.5 倍，倍数在 `--z` 里）。用 `vh`、`vw` 的地方要除以它，比如 `calc(100vh / var(--z))`，不然会比屏幕高。

论坛升级时页面里的类名可能会变，变量名尽量不动，所以多用变量、少写选择器的包不容易坏。装的包写坏了也能救：“站名和外观”和“风格包”两页不加载它，删掉就行；实在进不去后台，启动时加 `SUNKENSTAR_SKIN=muse`，默认的就不用它了。

## 提交之前

```bash
make generate vet test
```

测试默认用 SQLite。改了数据库查询的，在 PostgreSQL 上也跑一遍（那个库会被清空，要用专门的）：

```bash
SUNKENSTAR_TEST_PG_DSN='postgres://user:pass@127.0.0.1:5432/sunkenstar_test?sslmode=disable' make test-pg
```

- 业务的测试用 `forEachDB(t, func(t *testing.T, s *forum.Service) {…})`，两种数据库都会跑。
- 网页的测试用 `e := newEnv(t)` 起一个临时的站，`e.do(客户端, "POST", "/new", 表单, nil)` 像浏览器那样提交。照着 `internal/web/webhooks_test.go` 写就行。
- 升级了依赖，跑一下 `make notices`，更新许可证清单。

## 跟着上游更新

把改动放在自己的分支上，上游发了新版就合并那个 tag：

```bash
git remote add upstream https://github.com/saladinxp/sunkenstar.git
```

```bash
git fetch upstream --tags
```

```bash
git merge v0.9.2
```

生成的文件（`*_templ.go`、`internal/ent/` 里 `schema/` 以外的、`internal/i18n/messages_tw.go`）冲突了不用一行行看，随便留一边，解决完别的，`make generate` 重新生成。

**自己编译的程序不会检查更新**，后台的一键升级用不了，免得把你改过的换成官方的。升级就是合并、编译、换掉程序文件、重启；换之前先在后台点一次备份。

想让自己的几个站也能一键升级，要有自己的签名密钥和更新源：`make keygen` 生成一对密钥，编译时设 `SUNKENSTAR_UPDATE_PUBKEY` 和 `SUNKENSTAR_UPDATE_FEED`，流程见 README 的“发版”一节。

## 许可证

沉星是 [GPL-3.0](../LICENSE)。

- **改了自己开站**：随便改，不用公开。
- **把改过的程序发给别人**（卖、送、放出来给人下载都算）：要连源码一起给，也用 GPL-3.0。这时把 `internal/version/version.go` 里的 `Repo` 换成你自己的仓库，页脚的源码链接才对得上。
- 自己写的程序通过 Webhook 或者接口和论坛打交道，不算改沉星，用什么许可证你自己定。
