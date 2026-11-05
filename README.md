# 沉星 SunkenStar

> **Sunken, not lost.** 每颗沉星，终会被看见。

沉星是一个轻量、自托管的社区论坛：盖楼、吃瓜、闲聊。名字的意思是沉在海底的星星——蛰伏着，等待一鸣惊人。站标里的星会跟着版本慢慢"醒来"：0.0.x 时沉在海平线下（蛰伏），0.x 浮出水面透出微光，1.0 以后完全升起（闪耀）。

| 缪斯 · 玫瑰金 · 白天 | 纳米 · 星云 · 黑夜 |
|---|---|
| ![缪斯风格](docs/screenshots/muse.jpg) | ![纳米风格](docs/screenshots/nano.jpg) |
| **简约 · 青碧 · 白天** | **潮汐 · 冰蓝 · 白天** |
| ![简约风格](docs/screenshots/clean.jpg) | ![潮汐风格](docs/screenshots/tide.jpg) |

## 特点

- **单个程序文件**：Go 编译，空闲内存几十 MB，1 核 1G 就能跑；不需要 Redis、Node 或 Python。
- **网页安装**：第一次打开网站就是安装向导，一页填完：选数据库（SQLite 或 PostgreSQL，可以先测试连接）、站名、默认外观、管理员账号。换服务器时也在向导里搬：填上旧站地址和迁移令牌，或者上传备份包，页面上看着一张张表导进来。要填启动日志里的安装码，别人没法抢在你前面装。设置写在数据目录的 `config.env` 里，以后直接改这个文件。
- **两种数据库**：PostgreSQL（推荐）或 SQLite（零配置，适合小站和试用）。同一套测试在两种数据库上都跑。
- **楼层文化**：楼主、沙发、板凳、地板；表情回应 👍 😂 🍉 🔥 😮；热门、最新回复、新帖三种排序。点某一楼的"引用"，回复框里就放进一段带作者和楼层号的摘要，对方会收到"回复了你"的通知。每层楼下面还能发楼中楼（一行短评论，能回复其中的某个人），先显示 3 条，多了点开看。
- **签到和等级**：页头的日历按钮每天签到一次，连续签到得的经验更多；发主题、回帖、楼中楼也加经验（每天有上限，帖子被删会扣回）。经验攒够了升级，从"沉星"一路升到"苍穹"共 12 级，名字旁边显示等级；到 6 级能给自己设一个头衔，管理员也能给人设头衔。个人主页的"等级"标签列出全部 12 级和怎么攒经验。
- **搜索**：页头的放大镜。在标题和内容里找，中文不用分词，多个关键词用空格分开；可以限定版块、只搜标题。同一个帖子命中的楼层归在一张卡片里，关键词高亮，点进去跳到那一楼。
- **版务**：作者能编辑、删除自己的帖子；版主和管理员能置顶、锁定、移动、删除和恢复，删掉的楼层保留楼层号。用户可以举报楼层，版主在举报队列里删除或忽略；捣乱的人可以禁言或封禁（限时或永久），封禁时可以顺手删掉对方最近 24 小时的帖子。版主和管理员对别人内容的操作都记进管理日志。
- **版块版主**：除了管所有版块的全站版主，站长还可以请人只管某几个版块（在后台修改版块的页面里按用户名添加）。版块版主在自己的版块里编辑、删除、恢复帖子，置顶、锁定、移走主题，处理这几个版块的举报；禁言、封禁和管理日志还是只归全站版主和管理员。版块页顶上列出版主，帖子页上标"本版版主"。见[版块版主](#版块版主)。
- **精华帖**：版主（全站的或者这个版块的）在帖子页的"版务"菜单里把好帖子加入精华。列表和帖子页上标着"精华"，首页和每个版块多一个"精华"标签，按加精的时间排；楼主收到通知，第一次被加精时得 30 星砂和金勋章"妙笔"。见[精华帖](#精华帖)。
- **通知**：有人回复你的主题、回复你的楼层、在楼中楼里评论或回复你、或者写 @你的用户名 时，页头的铃铛上会出现数字；打开那一楼就算读过。同一层楼的楼中楼再热闹，通知页上也只有一条最新的。通知页可以只看未读的。中文名字后面直接接着字也能认出来（"@阿猫你看"）。
- **实时提醒**：看着帖子的时候有人回帖，页面底部浮出"有 N 条新回复"，点一下就地加载，不用刷新，也不会打断正在写的回复；有新通知时页头的铃铛马上变。断线、服务器重启、标签页在后台时漏掉的新回复，重新连上以后照样提示。
- **草稿自动保存**：发新帖、回帖、编辑、写私信时，写到一半的东西随手存在这台设备的浏览器里。不小心关了页面、刷新、断网发不出去，下次打开同一个输入框会自动填回去，旁边写着"已恢复上次没发出去的内容"，不想要就点"丢弃草稿"。发出去以后自动删掉，退出登录时也清掉。见[草稿](#草稿)。
- **私信**：在别人的个人主页点"发私信"，或者在私信页输入用户名，就能一对一聊天。对方的消息实时出现在对话里，页头的信封上写着有几个对话没看；正文和帖子一样能用 Markdown、表情、图片和 `/roll`。不想被陌生人打扰的人可以在账号设置里关掉，只让版主和管理员找他。见[私信](#私信)。
- **关注和屏蔽**：帖子页 1 楼下面的小铃铛关注一个帖子，有新回复时提醒；个人主页上关注一个人，他发新主题时提醒，首页的"关注"标签里放着关注的人的主题和关注的帖子。不想看到某个人，在他的主页"···"里屏蔽：他的主题不再出现在列表里，楼层折起来，回复、@ 和私信都到不了你，对方不会知道。见[关注和屏蔽](#关注和屏蔽)。
- **验证邮箱和找回密码**：配好 SMTP 以后，新注册的人要点一下验证邮件里的链接才能发帖，挡掉随手填的假邮箱；忘了密码的人在登录页点"忘记密码？"，收到一封带一次性链接的邮件，设置新密码。没配邮件的站不要求验证，管理员可以在对方的个人主页上生成重置链接私下发过去，或者用命令行生成。
- **Passkey 登录**：在"账号设置"里添加 Passkey 以后，登录页点「用 Passkey 登录」，按一下指纹、看一眼摄像头或者输设备的解锁密码就进来了，不用输用户名和密码。网站只存公钥，被拖库也拿它没办法；Passkey 绑定在本站的域名上，钓鱼网站骗不走。
- **第三方账号登录**：站长配好以后，登录页有 GitHub、Google、Discord 的按钮，第一次用时起个用户名就注册好了。已有的账号可以在账号设置里绑定、解绑；用第三方账号注册的人也可以设一个密码。
- **视频**：帖子里直接贴视频网站的链接，单独占一行就会变成播放器：哔哩哔哩、YouTube、优酷、腾讯视频、西瓜视频、抖音、AcFun、Vimeo、Dailymotion、niconico、TikTok，还有 `.mp4`、`.webm` 这类直链。分享参数会自动去掉。播放器点了才加载，打开帖子时不会连视频网站。1 楼放了视频就是视频帖：帖子页标题下面放一个大播放器（竖屏视频居中放在深色底上），列表里标出是哪个网站的视频。想只放个链接不要播放器时，写成 `[文字](地址)`。
- **视频封面**：视频帖发出去以后，服务器在后台去视频网站拿封面（哔哩哔哩、YouTube、AcFun、Vimeo、Dailymotion、niconico、TikTok），缩小以后和上传的图片存在一起。顺便记下视频标题和 UP 主。列表里标题右边显示封面小图和时长，帖子页的大播放器铺着封面，下面一条信息栏写着视频标题、UP 主、时长，旁边是去原网站看的按钮。读者看列表时不连视频网站。优酷、腾讯视频、西瓜视频、抖音没有公开接口，不抓封面。不想让服务器连视频网站就设 `SUNKENSTAR_VIDEO_COVERS=false`。
- **投票帖**：发帖时可以加一个投票：一行写一个选项，单选或者最多选几项，可以设几天后结束。默认投了才能看结果（楼主和版主一直能看，结束以后谁都能看），投过还能改投，楼主和版主可以提前结束。列表里标出哪些是投票帖。
- **掷骰子和抽楼层**：帖子里单独一行写 `/roll`、`/roll 2d6+3`，发出去时由服务器掷骰子，编辑也改不了点数（发帖框里有个"骰子"按钮）。楼主和版主可以从回复里随机抽几层（每人只算一次、不算楼主、截止到几楼），结果公开显示在 1 楼下面，抽了不能撤销，被抽中的人会收到通知。
- **勋章**：元老、沙发、整百楼、连续签到、欧皇、掷出天然 20 的"大成功"、帖子被加精的"妙笔"……一共 17 枚，做到了自动发，分铜银金三种成色，有几枚是隐藏的。个人主页有勋章墙（没拿到的写着条件和进度），楼层头部挂着银和金的小勋章，新拿到的算进铃铛。
- **排行榜和每日话题**：今日、本周、本月三个时间段的热帖榜、达人榜和最佳楼层，到点清零。管理员在后台写一串话题，每天轮到一个，首页顶上的"今日看点"放着今天的话题（点"聊两句"去发帖，发出去算话题帖）和最近 24 小时的最佳楼层。
- **收藏和今日沉星**：帖子页一颗星收藏，收藏的帖子只有自己在个人主页看得到。好帖子沉下去以后，每天按表态和收藏从 7 天没人回的帖子里捞一个上首页（"沉了 158 天"），楼主收到通知、拿到"重见天日"勋章，排行榜页列着往日沉星。
- **星砂、打赏和头像框**：站内的虚拟币"星砂"，签到、升级、帖子被捞成今日沉星或者被加精都能得，不能充值也不能提现。看到好楼层可以打赏 1 / 5 / 10 / 50 星砂（每天最多打赏出去 200），楼主收到通知；钱包页看余额和流水，买 9 种会动的头像框（浪花、潮汐、灯塔、彗星、星云……），有的要到一定等级，"沉星"框只有帖子被捞起来过的人能领。
- **竞猜帖**：发帖时可以加一个竞猜，大家用星砂押选项，押中的人按押的多少分掉整个彩池，选项旁边写着现在的赔率。楼主到点开奖（也可以提前封盘或者作废退回），押过的人不能自己开奖，封盘 14 天没人开奖会自动作废、星砂全部退回。
- **自定义表情和贴纸包**：自带一套 16 个"小星"表情，站长可以在后台建自己的表情包（小表情或贴纸），一次拖进几十张图批量上传，文件名就是代码。发帖时点"表情"挑，或者直接打 `:happy:`；一段里只有表情时自动放大，贴纸单独占一块，常用的会出现在"最近用过"里。
- **匿名版块**：站长可以把版块设成匿名（比如树洞），里面每个帖子里每人一个海洋生物代号（"匿名海獭"），楼主是第一个。别人看不到是谁，个人主页、勋章、星砂流水也不会露出来；版主和管理员看得到，处理违规不耽误。
- **图片**：发帖框里点"图片"、直接粘贴截图或者把图片拖进输入框就能上传。上传时自动去掉照片里的位置等信息、按拍摄方向转正、把太大的图缩小。图片可以存在本地、S3 兼容的对象存储（R2、S3、B2、MinIO……），也可以传到外部图床（兰空图床、Chevereto、SM.MS、Imgur、Cloudinary……）；帖子里直接贴外链图片也行。
- **多种风格**：外观分三层，访客在页头随意组合，站长可以设默认值：
  - 风格：**缪斯**（博客 HUD：扫描线、状态栏、跑马灯、大日期）、**纳米**（探针：数字卡片和主题卡片阵列）、**简约**（左边版块、右边列表）、**潮汐**（通用的论坛布局：页头搜索框、左边列表；右栏是签到卡、版块、本周热议和社区概况，手机上签到卡收成一条放在列表上面（页头不再放签到按钮）、本周热议在列表下面；帖子多久没人回就"沉"多深，沉了一个多月的帖子回复框上面会提示"回复会把它捞上来"，帖子页右栏有一把楼层深度尺；外观菜单里还能把列表切成紧凑的）
  - 配色：玫瑰金、冰蓝、素白、星云、青碧
  - 每套配色都有白天和黑夜两个版本，也可以跟随系统
  - 管理员可以在后台给首页首屏放一张插画：人物立绘放在右边、往左融进背景，风景可以铺满，改了马上生效
- **后台在线升级**：有新版本时后台提示，点一下就升级。更新包有签名，升级前自动备份数据库，原地重启只中断一两秒，新版本起不来会自动换回旧版本。
- **备份和迁移**：每天自动备份，后台可以立即备份和下载；设置好对象存储，每份备份再自动传一份到 R2、S3 这类地方，服务器整个没了也能恢复。备份包和数据库无关，PostgreSQL 导出的能恢复到 SQLite，反过来也行，恢复后逐表核对。换数据库一条命令；换服务器时在旧站后台生成迁移令牌，填进新服务器的安装向导就把数据拉过去（也可以用命令）。
- **中英文界面**，按浏览器语言自动选择，页脚可以切换。
- **安全默认值**：argon2id 密码哈希、严格的 CSP（没有内联脚本和样式）、跨站请求防护、按 IP 限流、只信任配置里的反向代理。
- **不停机换服务器**：新服务器上运行 `sunkenstar sync`，先复制一份，再跟着旧站的新内容同步，旧站照常用；切换时旧站只读几秒、逐表核对到完全一致，之后旧站把访问跳转到新站，大家不用重新登录。见[不停机换服务器](#不停机换服务器)。
- **从 Discuz、phpBB、Flarum 搬过来**：`sunkenstar import` 直接读旧论坛的 MySQL 数据库，用户、版块、帖子、表态一起导进来。BBCode 转成 Markdown，引用、@提及、楼层链接都对得上；大家用原来的密码就能登录（第一次登录时换成更安全的哈希）；旧帖子链接、版块链接、个人主页链接都 301 跳到新地址，搜索引擎收录不丢。见[从其他论坛导入](#从其他论坛导入)。
- **搜索引擎和订阅**：自动生成站点地图和 robots.txt，每页有规范地址、描述和分享卡片（发到聊天软件里带标题、摘要和配图），帖子页带论坛帖子的结构化数据。全站、每个版块、每个主题的回复都能用 RSS 阅读器订阅（Atom），页脚有订阅链接。见[搜索引擎和订阅](#搜索引擎和订阅)。

## 快速试用

有 Docker 的话，一条命令就能跑起来（SQLite，数据在 `sunkenstar-data` 卷里）：

```bash
docker build -t sunkenstar .
```

```bash
docker run -d --name sunkenstar -p 127.0.0.1:8080:8080 -v sunkenstar-data:/data sunkenstar
```

打开 http://127.0.0.1:8080 ，按[安装向导](#安装向导)填完就能用。安装码在启动日志里：

```bash
docker logs sunkenstar
```

装好以后你就是管理员。要找人帮忙管理，在对方的个人主页上把身份改成"版主"（管所有版块）；只想让他管某几个版块，在后台修改版块的页面里把他加成[版块版主](#版块版主)。

想先看看效果，也可以不走安装向导，直接写入演示数据（所有演示账号的密码都是 `demo-password`，第一个演示账号是管理员），再重启一下：

```bash
docker exec sunkenstar sunkenstar seed
```

```bash
docker restart sunkenstar
```

## 安装

论坛默认只监听本机的 8080 端口，HTTPS 交给面板或反向代理。不管哪种装法，装好以后第一次打开网站都会进入[安装向导](#安装向导)；对外访问地址（`SUNKENSTAR_BASE_URL`，例如 `https://forum.example.com`）可以在向导里填，也可以事先用环境变量设好。

实时提醒用的是一条长连接（`/live`，SSE）。程序会在响应里带上 `X-Accel-Buffering: no`，1Panel、宝塔这些面板的反向代理一般不用改；手写 Nginx 配置时照[示例](deploy/nginx.conf.example)关掉 `proxy_buffering`，`proxy_read_timeout` 不能小于 30 秒（程序每 25 秒发一次心跳）。反向代理最好开 HTTP/2：HTTP/1.1 下浏览器对一个站最多开 6 条连接，推送要占一条（标签页切到后台一分钟后会自动断开）。反向代理没配好时论坛照常能用，只是新回复要刷新才看得到，铃铛两分钟刷新一次。

### Docker Compose（论坛 + PostgreSQL）

```bash
cp .env.example .env
```

编辑 `.env`，至少填 `POSTGRES_PASSWORD`，然后：

```bash
docker compose up -d
```

再用 Nginx 或 Caddy 把域名反向代理到 `127.0.0.1:8080`，示例在 [`deploy/`](deploy/)。打开网站进入安装向导，安装码用下面的命令看。数据库已经由 `docker-compose.yml` 指定成 PostgreSQL，向导里不用再选：

```bash
docker compose logs sunkenstar
```

### 1Panel

1. "容器 → 编排 → 创建编排"，粘贴 [`docker-compose.yml`](docker-compose.yml) 的内容，环境变量里填 `POSTGRES_PASSWORD`。
2. "网站 → 创建网站 → 反向代理"，代理地址填 `http://127.0.0.1:8080`，再申请证书。
3. 打开网站进入安装向导。安装码在 sunkenstar 容器的日志里。

面板里没有源码可以构建，所以要用已经构建好的镜像：打 tag 发版时 CI 会把镜像推到 GitLab 的容器镜像仓库，把环境变量 `SUNKENSTAR_IMAGE` 设成那个镜像地址即可；也可以先在服务器上执行 `docker build -t sunkenstar .`。

### 宝塔 / aaPanel

- **用 Docker**：在 Docker 管理器的编排里粘贴 `docker-compose.yml`，其余同 1Panel。
- **不用 Docker**：从 Releases 下载对应架构的程序文件，在"网站 → Go 项目"里添加项目：执行文件选 `sunkenstar`，启动参数填 `serve`，端口填 `8080`，环境变量不用填。启动后打开网站进入安装向导，安装码在项目日志里，也在运行目录的 `data/setup-code.txt` 里。数据库在向导里选：用面板装的 PostgreSQL（先在面板里建好数据库和用户），或者直接用 SQLite。以后在论坛后台就能在线升级。

### 纯 VPS（systemd）

从 Releases 下载并解压（压缩包里有程序文件、`.env.example` 和 `deploy/`），然后：

```bash
sudo sh deploy/install.sh ./sunkenstar
```

脚本会创建系统用户 `sunkenstar`，把程序装到 `/opt/sunkenstar`（`/usr/local/bin/sunkenstar` 是指向它的链接），生成 `/etc/sunkenstar/sunkenstar.env`，注册并启动服务，数据放在 `/var/lib/sunkenstar`。以后在论坛后台在线升级；再次运行脚本就是手动升级（换程序文件并重启，不覆盖配置）。反向代理用 [`deploy/Caddyfile.example`](deploy/Caddyfile.example)（自动 HTTPS）或 [`deploy/nginx.conf.example`](deploy/nginx.conf.example)。配好以后打开网站进入安装向导，安装码用 `journalctl -u sunkenstar` 查看。

### Coolify / Dokploy / Easypanel

用这个仓库的 Dockerfile 部署，或者填构建好的镜像地址；数据卷挂到 `/data`，数据库用面板一键装的 PostgreSQL（在向导里填连接信息，或者用环境变量 `SUNKENSTAR_DB_DRIVER=postgres` 和 `SUNKENSTAR_DB_DSN` 指定）。

### 安装向导

论坛里还没有任何用户时，打开网站的任何页面都会跳到 `/setup`。一页填完四样东西：

1. **安装码**：论坛启动时写在日志里（一段醒目的提示，带着可以直接点的链接），也写在数据目录的 `setup-code.txt` 里。谁先打开网站谁就能装、成为管理员，所以要靠它证明你是服务器的主人。猜安装码有限流；重启以后安装码不变，装好以后删掉。
2. **数据库**：SQLite（不用另装，适合小站和试用）或 PostgreSQL（填地址、端口、数据库名、用户名、密码，可以先点"测试连接"）。数据库已经用环境变量、命令行参数或配置文件指定过时，这一步只显示用的是哪个。PostgreSQL 要先建好一个空数据库和能建表的用户。
3. **站点**：站名、简介、对外网址（按你现在访问的地址预填）、默认语言、默认风格和配色。
4. **管理员账号**：用户名、邮箱、密码。

点"完成安装"以后，设置写进数据目录的 `config.env`，建好管理员和默认版块，你会自动登录并跳到后台；论坛在同一个端口上接着运行，不用重启。已经用环境变量或命令行参数设置的项在向导里是只读的（写进配置文件也不起作用），页面上会说明是哪个环境变量或命令行参数。

向导顶上可以换成另外两种方式，第 4 步换成数据来源，不建管理员，装好以后用旧站的账号登录：

- **从旧站搬过来**：填旧站地址和旧站后台生成的迁移令牌，新服务器直接从旧站拉数据，见[换服务器](#换服务器)。
- **从备份恢复**：上传一个备份包（旧站后台"备份"里下载的 `.tar.zst`）。服务器先收安装码再收文件，安装码不对就不收，文件边收边存进数据目录，恢复完删掉。备份包很大或者网速慢的话，用 `scp` 传上去再用命令[恢复](#恢复)更稳。

提交以后页面换成进度：连接旧站、已经收到多少、导入完的每张表和行数，每秒刷新一次。关掉页面也没关系，服务器会接着做完；别人这时打开网站只看到"正在恢复数据"。整个恢复在一个事务里，写完逐表核对，全部对上才算完成，然后页面自动跳到登录页。出错时数据库原样不动，页面回到表单说明原因（比如令牌不对或者过期了），填过的内容还在，改好再提交一次就行。

旧站的邮件密码、第三方登录的密钥写在旧站的配置文件里，不在数据里，不会跟着搬过来，装好以后照着旧站的配置文件填上。站名、对外网址这些在向导里重新填。

## 配置

配置有三个来源，优先级从高到低：命令行参数（`sunkenstar serve -h`）、环境变量、数据目录里的配置文件 `config.env`，都没有时用默认值。`config.env` 由安装向导生成，写法和环境变量一样（`SUNKENSTAR_SITE_NAME=沉星`），完整说明见 [`.env.example`](.env.example)；可以手动改，改完重启生效。`SUNKENSTAR_DATA_DIR`、`SUNKENSTAR_CONFIG` 和 `SUNKENSTAR_LOG_LEVEL` 只能用环境变量或命令行参数设置。

密钥（数据库密码、对象存储的密钥、邮件密码等）不能写在命令行参数里（会出现在进程列表中），可以用环境变量，也可以写在 `config.env` 里（文件权限是 0600）。

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `SUNKENSTAR_ADDR` | `:8080` | 监听地址 |
| `SUNKENSTAR_BASE_URL` | | 对外访问地址，邮件里的链接、[Passkey](#passkey)、站点地图和订阅都按它 |
| `SUNKENSTAR_DATA_DIR` | `./data` | 数据目录 |
| `SUNKENSTAR_CONFIG` | 数据目录里的 `config.env` | 配置文件的位置 |
| `SUNKENSTAR_DB_DRIVER` | `sqlite` | `sqlite` 或 `postgres` |
| `SUNKENSTAR_DB_DSN` | | PostgreSQL 连接串 |
| `SUNKENSTAR_SITE_NAME` / `SUNKENSTAR_SITE_DESC` | | 站名和简介，留空按语言显示默认值 |
| `SUNKENSTAR_LANG` | `zh-CN` | 默认语言：`zh-CN` 或 `en` |
| `SUNKENSTAR_TIMEZONE` | 服务器的时区 | 站点时区，比如 `Asia/Shanghai`；签到和"每天的经验上限"按它换日（Docker Compose 里默认 `Asia/Shanghai`） |
| `SUNKENSTAR_SKIN` | `muse` | 默认风格：`muse`、`nano`、`clean`、`tide` |
| `SUNKENSTAR_THEME` | `rose` | 默认配色：`rose`、`ice`、`white`、`nebula`、`teal` |
| `SUNKENSTAR_TRUSTED_PROXIES` | `127.0.0.1/8,::1/128` | 信任的反向代理地址段 |
| `SUNKENSTAR_LOG_LEVEL` | | 填 `debug` 输出更多日志 |
| `SUNKENSTAR_UPDATE` | `manual` | 在线升级：`manual`、`auto`、`notify`、`off`（Docker 镜像里默认 `notify`） |
| `SUNKENSTAR_UPDATE_URL` | 发版时写入 | 更新源（`latest.json` 的地址），一般不用改 |
| `SUNKENSTAR_UPDATE_TOKEN` | | 更新源在私有仓库里时的访问令牌 |
| `SUNKENSTAR_BACKUP_KEEP` | `7` | 自动备份保留几份，`0` 表示不自动备份 |
| `SUNKENSTAR_BACKUP_S3_BUCKET` | 空 | 每份备份再传一份到这个桶，见[异地备份](#异地备份) |
| `SUNKENSTAR_UPLOAD_MAX_MB` | `10` | 单张图片最大几 MB，`0` 表示关闭上传 |
| `SUNKENSTAR_UPLOAD_STORAGE` | `local` | 图片存在哪：`local`、`s3`、`imghost`，见下面的[图片](#图片) |
| `SUNKENSTAR_VIDEO_COVERS` | `true` | 去视频网站抓视频帖的封面，和上传的图片存在一起；`false` 时服务器不连视频网站，列表里不显示封面 |
| `SUNKENSTAR_SMTP_HOST` 等 | | 发邮件（验证邮箱、找回密码），见下面的[邮件](#邮件) |
| `SUNKENSTAR_OAUTH_GITHUB_ID` 等 | | 用 GitHub、Google、Discord 账号登录，见下面的[第三方登录](#第三方登录) |

## 图片

发帖、回帖和编辑时，输入框下面有"图片"按钮；也可以直接往输入框里粘贴截图，或者把图片拖进去。可以一次选好几张，每张先在光标处放一行"上传中"，传好了换成 `![](图片地址)`。图片还没传完时按发送，会提示稍等，不会把"上传中"发出去。

上传的图片会先处理一遍，不管存到哪里：

- 只收 JPG、PNG、GIF、WebP，按文件内容判断，改扩展名没用；SVG 不收（里面能藏脚本）。
- 去掉 JPG 里的 EXIF（拍摄地点、相机型号等）、XMP 和注释，PNG 只留显示要用的块，WebP 去掉 EXIF 和 XMP；颜色配置（ICC）保留。
- 手机竖着拍的照片按 EXIF 里的方向转正。
- 长边超过 2560 像素的 JPG 和 PNG 缩小到 2560；不用缩小也不用转的 JPG 不重新压缩，画质不变。GIF 原样保存（保留动画）。
- 文件名是内容的哈希，同一张图片传几次都只存一份；浏览器和 CDN 可以一直缓存。
- 帖子里的图片缩到版面宽度，点开看原图。

限制：单张最大 `SUNKENSTAR_UPLOAD_MAX_MB`（默认 10 MB），最多 5000 万像素；普通成员 24 小时内最多传 50 张，版主和管理员不限；同一个 IP 平均 5 秒一张，最多连着传 10 张。被禁言的人不能上传。前面有 Nginx 时，`client_max_body_size` 要比上传上限大一点（[示例配置](deploy/nginx.conf.example)里是 `12m`），宝塔、1Panel 的反向代理设置里一般也有这一项。

不想开放上传就把 `SUNKENSTAR_UPLOAD_MAX_MB` 设成 `0`，帖子里照样可以用 `![](https://…)` 贴外链图片。页面只允许显示 https 的外链图片。

### 存在本地（默认）

图片放在数据目录的 `uploads/` 里（systemd 部署是 `/var/lib/sunkenstar/uploads`，Docker 是 `/data/uploads`），由论坛自己提供。不用任何配置。

### 存到对象存储

设置 `SUNKENSTAR_UPLOAD_STORAGE=s3`，图片传到 S3 兼容的对象存储，访客的浏览器直接从对象存储（或者它前面的 CDN）拿图片，不占论坛服务器的流量。帖子里的地址还是 `/uploads/…`，论坛把它跳转到 `SUNKENSTAR_S3_PUBLIC_URL`，所以以后换 CDN 域名只要改这一项。

| 环境变量 | 说明 |
|---|---|
| `SUNKENSTAR_S3_ENDPOINT` | 接口地址；留空表示 AWS S3 |
| `SUNKENSTAR_S3_REGION` | 区域，默认 `auto`；用 AWS S3 时必须填桶所在的区域 |
| `SUNKENSTAR_S3_BUCKET` | 桶名 |
| `SUNKENSTAR_S3_ACCESS_KEY_ID` / `SUNKENSTAR_S3_SECRET_ACCESS_KEY` | 访问密钥，用环境变量或配置文件设置 |
| `SUNKENSTAR_S3_PUBLIC_URL` | 访客看图片用的地址：桶的公开地址或者 CDN 域名，必须是 https |
| `SUNKENSTAR_S3_VIRTUAL_HOST` | 用 `桶名.接口域名` 的地址访问，只支持这种写法的服务要设成 `true` |

桶要允许公开读（或者前面有能读它的 CDN），密钥只要有写入这个桶的权限就够了。几个常见的例子（具体以各家的文档为准）：

```bash
# Cloudflare R2：在 R2 里给桶打开公开访问（r2.dev 子域名或者绑定自己的域名）
SUNKENSTAR_UPLOAD_STORAGE=s3
SUNKENSTAR_S3_ENDPOINT=https://<账号 ID>.r2.cloudflarestorage.com
SUNKENSTAR_S3_BUCKET=forum-images
SUNKENSTAR_S3_ACCESS_KEY_ID=…
SUNKENSTAR_S3_SECRET_ACCESS_KEY=…
SUNKENSTAR_S3_PUBLIC_URL=https://img.example.com
```

```bash
# AWS S3：不填接口地址，填区域
SUNKENSTAR_UPLOAD_STORAGE=s3
SUNKENSTAR_S3_REGION=us-east-1
SUNKENSTAR_S3_BUCKET=forum-images
SUNKENSTAR_S3_ACCESS_KEY_ID=…
SUNKENSTAR_S3_SECRET_ACCESS_KEY=…
SUNKENSTAR_S3_PUBLIC_URL=https://forum-images.s3.us-east-1.amazonaws.com
```

Backblaze B2 的接口地址是 `https://s3.<区域>.backblazeb2.com`，区域填 `us-west-004` 这样的写法；自己搭的 MinIO 填它的地址，区域一般是 `us-east-1`。

从本地换到对象存储时，已经传过的图片可以留在 `uploads/` 里：论坛先找本地文件，找不到才跳转到对象存储。想全部搬过去，把 `uploads/` 里的内容原样（保留 `年/月/` 目录）复制到桶里就行，比如用 `rclone copy`。

### 传到外部图床

设置 `SUNKENSTAR_UPLOAD_STORAGE=imghost`，论坛把处理好的图片传到图床的上传接口，帖子里直接用图床返回的地址。大部分图床的接口都差不多：POST 一个表单，返回一段 JSON，图片地址在里面某个位置。不同的只是接口地址、文件字段名、令牌放在哪、地址在 JSON 的哪个位置，所以都可以配置：

| 环境变量 | 说明 |
|---|---|
| `SUNKENSTAR_IMGHOST_URL` | 上传接口 |
| `SUNKENSTAR_IMGHOST_FIELD` | 文件的字段名，默认 `file` |
| `SUNKENSTAR_IMGHOST_FORM` | 一起发过去的其他字段，写成 `a=1&b=2` |
| `SUNKENSTAR_IMGHOST_HEADER` | 一个请求头，一般是令牌，比如 `Authorization: Bearer 令牌`；用环境变量或配置文件设置 |
| `SUNKENSTAR_IMGHOST_RESULT` | 返回的 JSON 里图片地址的位置，用点分隔，数字是数组下标，比如 `data.links.url` |

常见图床的写法（接口会变，以各家最新的文档为准）：

| 图床 | `URL` | `FIELD` | `HEADER` | `FORM` | `RESULT` |
|---|---|---|---|---|---|
| 兰空图床 Lsky Pro | `https://图床域名/api/v1/upload` | `file` | `Authorization: Bearer 令牌` | 可选 `strategy_id=1` | `data.links.url` |
| Chevereto | `https://图床域名/api/1/upload` | `source` | `X-API-Key: 密钥` | `format=json` | `image.url` |
| SM.MS | `https://sm.ms/api/v2/upload` | `smfile` | `Authorization: 令牌` | `format=json` | `data.url` |
| Imgur | `https://api.imgur.com/3/image` | `image` | `Authorization: Client-ID 应用 ID` | | `data.link` |
| Cloudinary | `https://api.cloudinary.com/v1_1/云名称/image/upload` | `file` | | `upload_preset=不签名的预设` | `secure_url` |

例如兰空图床：

```bash
SUNKENSTAR_UPLOAD_STORAGE=imghost
SUNKENSTAR_IMGHOST_URL=https://img.example.com/api/v1/upload
SUNKENSTAR_IMGHOST_HEADER="Authorization: Bearer 1|xxxxxxxx"
SUNKENSTAR_IMGHOST_RESULT=data.links.url
```

- 图床返回的地址必须是 https，不然页面显示不出来，上传会报错。
- 同一张图片在论坛上传过，就直接用上次的地址，不再传给图床。有的图床（比如 SM.MS）收到已经有的图片会返回"重复"而不是地址，这种情况会上传失败。
- 上传失败时用户看到"上传失败了，稍后再试试"，具体原因（图床返回的状态码和内容）记在论坛的日志里。

后台管理页的"系统"里能看到图片现在存在哪。

### 图片和备份

- 存在本地的图片：后台"立即备份"默认勾上"包括图片"，命令行 `sunkenstar backup` 默认也带图片（`--no-uploads` 只备份数据库）；换服务器时总是带上。恢复时图片写回数据目录的 `uploads/`，每张都核对内容和文件名里的哈希。
- 每天的自动备份、在线升级前的备份、换数据库前的备份**不带图片**：图片只增不改，原图就在旁边，每天打包一遍太占地方。图片多的站，建议用面板或者 `rsync`、`rclone` 定期把 `uploads/` 同步到别处。
- 存在对象存储和外部图床的图片不在备份里，由那边负责保存。

### 首屏插画

后台管理页的"首屏插画"里可以给首页顶部放一张图，缪斯和纳米风格显示，简约和潮汐风格没有首屏。保存后马上生效，不用重启。

- **图片**：可以直接在这里传（和发帖传图一样处理：去掉位置信息、转正、缩小太大的，也记在上传记录里），也可以填论坛里已有图片的地址（`/uploads/…`）或者 https 开头的外链。选了文件就用传的这张。没开上传时只能填地址。
- **布局**：右侧渐隐——图放在首屏右边，往左融进背景，适合人物立绘；铺满——图铺满整个首屏，左边压暗让文字看得清，适合风景。手机上都是铺满，压暗放在文字后面。
- **裁切时保留**：首屏比大多数图都扁，图会被裁掉一部分，可以选保留靠上、居中还是靠下。人物立绘一般选靠上（脸在上面）。
- **署名**：画师署名和链接可以不填，填了显示在首屏右下角（纳米风格在品牌卡右下角）。
- 电脑上首屏大约 1150×420，右侧渐隐时图占右边六成；图的宽度有 1200 像素以上就足够清楚。
- 清空图片地址再保存，或者点"去掉插画"，首屏回到默认的星和刻度。
- 设置存在数据库里，备份、换数据库、换服务器时一起带走；在这里传的图片和发帖的图片一样，按上面[图片和备份](#图片和备份)里说的规则备份。

## 签到、经验和等级

登录的人每天可以签到一次：点页头的日历按钮（没签到时右上角有个小点），或者在自己的主页上点"签到"；潮汐风格首页和版块页的右栏还有一张签到卡，带着经验进度。经验值决定等级，名字旁边显示 `Lv几`，悬停能看到等级名和经验。个人主页的"等级"标签（`/u/名字?tab=levels`）列出 12 级各从多少经验起，框出现在这一级。

| 怎么得经验 | 经验 |
|---|---|
| 签到 | 5，连续签到每天多 1，最多 10（连续第 6 天起） |
| 发主题 | 5 |
| 回帖 | 2 |
| 发楼中楼 | 1 |

- 发主题、回帖、楼中楼加起来每天最多得 50，免得刷帖升级；签到不算在里面。
- 帖子被删（自己删、版主删、处罚时顺便清理）会扣回那一楼得的经验，恢复时还回来。删主题只扣发主题的那 5 点，里面别人的回帖不扣。
- 禁言期间不能签到。
- "每天"按 `SUNKENSTAR_TIMEZONE` 换日，没填时用服务器的时区（Docker 容器里一般是 UTC，所以 `docker-compose.yml` 里默认填了 `Asia/Shanghai`）。

| 等级 | 名字 | 经验 | 等级 | 名字 | 经验 |
|---|---|---|---|---|---|
| Lv1 | 沉星 | 0 | Lv7 | 彗星 | 800 |
| Lv2 | 浮光 | 20 | Lv8 | 晨星 | 1200 |
| Lv3 | 萤火 | 60 | Lv9 | 恒星 | 1800 |
| Lv4 | 渔火 | 150 | Lv10 | 星云 | 2600 |
| Lv5 | 灯塔 | 300 | Lv11 | 星河 | 3600 |
| Lv6 | 流星 | 500 | Lv12 | 苍穹 | 5000 |

每天签到加发帖最多得 60，天天来大概三个月满级。

**头衔**显示在等级后面（虚线框里的字）。到 Lv6 的人可以在自己的主页上点"设置头衔"，最多 10 个汉字或 20 个字母，留空就不显示。管理员在别人主页的版务卡里也能设，管理员设的头衔本人改不了（写进管理日志），管理员清空以后本人又能自己设。

从没有经验值的旧版本升级上来时，第一次启动会按以前发的帖一次补上经验（主题 5、回帖 2、楼中楼 1，只算没删的，不受每天上限限制），只补一次。

## 邮件

论坛用邮件做三件事：验证新注册的人的邮箱，找回密码，以及密码改了以后提醒本人。只支持 SMTP，常见的发信服务（Resend、Amazon SES、Postmark、Mailgun、Brevo）和邮箱（Gmail、QQ 邮箱、163 邮箱）都提供。

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `SUNKENSTAR_SMTP_HOST` | | SMTP 服务器，留空表示不发邮件 |
| `SUNKENSTAR_SMTP_PORT` | `587` | 端口 |
| `SUNKENSTAR_SMTP_SECURITY` | 看端口 | `starttls`（587 端口）、`tls`（465 端口）、`none`（只能连本机的邮件中转）。不填时 465 端口用 `tls`，其他用 `starttls` |
| `SUNKENSTAR_SMTP_USER` | | 用户名，留空表示不登录 |
| `SUNKENSTAR_SMTP_PASSWORD` | | 密码或者发信服务的密钥，用环境变量或配置文件设置 |
| `SUNKENSTAR_MAIL_FROM` | | 发件人，写 `noreply@example.com` 或 `沉星 <noreply@example.com>`；不写名字时用站名 |
| `SUNKENSTAR_VERIFY_EMAIL` | `true` | 新注册的人要先验证邮箱才能发帖。填 `false` 时邮件只用来找回密码；没配邮件时这一项不起作用 |

还必须设置 `SUNKENSTAR_BASE_URL`（安装向导里填的"对外网址"就是它）：邮件里的链接只按它生成，不按访问时的域名推断，免得有人伪造请求，让用户收到指向别的网站的链接。缺了哪一项，论坛启动时会直接说缺什么。

常见服务的写法（以对方的文档为准）：

| 服务 | 服务器 | 端口 | 用户名 | 密码 |
|---|---|---|---|---|
| Resend | `smtp.resend.com` | 465 或 587 | `resend` | API 密钥 |
| Amazon SES | `email-smtp.区域.amazonaws.com` | 587 | SES 控制台生成的 SMTP 凭证 | 同左 |
| Postmark | `smtp.postmarkapp.com` | 587 | Server API Token | 同一个 Token |
| Mailgun | `smtp.mailgun.org`（欧洲区是 `smtp.eu.mailgun.org`） | 587 | `postmaster@你的域名` | 域名的 SMTP 密码 |
| Brevo | `smtp-relay.brevo.com` | 587 | 后台显示的 SMTP 登录名 | SMTP 密钥 |
| Gmail | `smtp.gmail.com` | 465 或 587 | 完整邮箱地址 | 应用专用密码（要先开两步验证） |
| QQ 邮箱 | `smtp.qq.com` | 465 | 完整邮箱地址 | 授权码（在邮箱设置里开启 SMTP 后生成） |
| 163 邮箱 | `smtp.163.com` | 465 | 完整邮箱地址 | 授权码 |

比如用 Resend：

```bash
SUNKENSTAR_BASE_URL=https://forum.example.com
SUNKENSTAR_SMTP_HOST=smtp.resend.com
SUNKENSTAR_SMTP_PORT=465
SUNKENSTAR_SMTP_USER=resend
SUNKENSTAR_SMTP_PASSWORD=re_xxxxxxxx
SUNKENSTAR_MAIL_FROM="沉星 <noreply@forum.example.com>"
```

- 发信服务一般要求发件人的域名先在他们那里验证过（加几条 DNS 记录）；用邮箱发信时，发件人要和登录的邮箱一致。
- 配好以后重启论坛，在后台管理页的"邮件"区块点"发测试邮件"，信会发到你自己的邮箱，失败时当场显示邮件服务器返回的原因。
- 个人邮箱每天能发的数量有限，适合小站。人多了建议用发信服务，并按对方的说明给域名配好 SPF 和 DKIM，不容易进垃圾邮件箱。

### 找回密码怎么工作

- 登录页的"忘记密码？"打开找回页，填用户名或注册邮箱。不管账号存不存在，页面都显示一样的话，不让人用它试出谁注册过。
- 邮件里的链接 1 小时内有效，只能用一次。同一个账号一小时内最多发 3 封；被封禁的账号不发。
- 设置新密码以后，这个账号所有的找回链接作废，所有设备上的登录退出，当前这台设备直接登录；同时给本人发一封"密码已经改了"的提醒，万一不是本人操作，本人能马上知道。
- 数据库里只存链接里令牌的哈希，日志里令牌显示成 `/reset/…`。

### 验证邮箱怎么工作

- 配好邮件以后注册的人，注册完照样直接登录，同时收到一封验证邮件。点信里的链接、再点页面上的"确认验证"就验证好了；不用登录，在手机上打开也行。要多点一下按钮，是因为有的邮箱会自动打开信里的链接做安全检查，光打开不能算本人确认过。
- 没验证之前能登录、看帖、收通知，不能发帖、回复、编辑、表态、举报和传图。页头下面有一条提示，点"没收到信？"打开验证页：能看到信发到了哪个地址，能重发（同一个账号一小时内最多 3 封），注册时邮箱填错了还能输入密码改成新邮箱，旧邮箱上的链接随之作废。
- 链接 48 小时内有效，只能用一次；发了新的或者改了邮箱，旧链接也作废。数据库里只存令牌的哈希，日志里显示成 `/verify/…`。
- **不影响老用户**：第一个注册的人（站长），没配邮件或者 `SUNKENSTAR_VERIFY_EMAIL=false` 时注册的人，以及有这个功能之前就注册了的人，都不用验证。所以站开了一段时间才配好邮件，老用户也不会突然发不了帖。反过来，去掉邮件设置以后，还没验证的人也不再受限制，不会被一直卡住。
- 有人确实收不到信（比如公司邮箱拦截了），管理员可以打开对方的个人主页，展开"版务"，点"标记为已验证"（记进管理日志）。版主也能在这里看到谁还没验证。

### 没配邮件时

新注册的人不用验证邮箱。找回页会提示联系管理员。管理员打开对方的个人主页，展开"版务"，在"重置密码"里点"生成链接"，把链接私下发给对方（这个操作会记进管理日志）。

管理员自己忘了密码，或者打不开后台时，在服务器上用命令行生成链接（systemd 和 Docker 的写法同[命令行备份](#命令行备份)，把 `backup` 换成 `reset-password 用户名`）：

```bash
sunkenstar reset-password 阿猫
```

```bash
docker compose run --rm sunkenstar reset-password 阿猫
```

## Passkey

Passkey 是浏览器自带的一种登录方式：钥匙存在用户的手机、电脑或者密码管理器里（iCloud 钥匙串、Google 密码管理器、1Password……），登录时用指纹、面容或者设备的解锁密码确认一下，不用记密码。论坛只存公钥，数据库泄露了别人也没法拿它登录。

用法：登录以后点自己主页上的"账号设置"，填个名字（比如"我的手机"），输一遍当前密码，点"添加 Passkey"，在弹出的窗口里确认。之后在登录页点「用 Passkey 登录」，选一个 Passkey 就进来了，不用先填用户名。每人最多添加 20 个，可以随时删掉；删掉的那个就不能再用来登录了。账号被封禁时用 Passkey 也登不进来。

站长要注意的几点：

- **要用域名，通过 HTTPS 打开。** 这是浏览器的规定：用 IP 地址或者普通的 http 打开时，浏览器根本不提供 Passkey，论坛也就不显示这个按钮，账号设置页会说明原因。在本机试用时，用 `http://localhost:8080` 打开也可以。
- **Passkey 绑定在域名上。** 论坛按 `SUNKENSTAR_BASE_URL` 里的域名登记 Passkey（没填时按访问时的域名）。以后换了域名，用户以前添加的 Passkey 在新域名上用不了，要用密码登录，再重新添加；`forum.example.com` 上添加的，在 `www.forum.example.com` 上也用不了。所以最好先定好域名，填进 `SUNKENSTAR_BASE_URL`，再让大家添加 Passkey。
- 从对外网址以外的地址（比如另一个域名）打开时，点按钮会提示"现在打开的网址和站点设置的对外网址不一样"。
- 不用另外配置什么，也不依赖外部服务。Passkey 跟着备份走，换服务器、换数据库以后照样能用（只要域名不变）。
- Passkey 登录和密码登录共用一个按 IP 的限流。

## 第三方登录

可以用 GitHub、Google、Discord 的账号登录。每个网站单独开：在对方网站上建一个 OAuth 应用，把 ID 和密钥写进配置，重启以后登录页、注册页就多出对应的按钮。哪个都不配也没关系，按钮就不显示。

先要设置 `SUNKENSTAR_BASE_URL`（安装向导里的"对外网址"）：对方网站登录完跳回来的地址（回调地址）按它生成，比如 `https://forum.example.com/oauth/github/callback`。后台的"第三方登录"区块里列着三个网站的回调地址，照着填就行。

**GitHub**：打开 [github.com/settings/developers](https://github.com/settings/developers)，点 "New OAuth App"。Homepage URL 填论坛地址，Authorization callback URL 填 `https://你的域名/oauth/github/callback`。建好以后点 "Generate a new client secret"。

**Google**：在 [Google Cloud 控制台](https://console.cloud.google.com/apis/credentials) 里先配置"OAuth 同意屏幕"（用户类型选"外部"，填应用名和邮箱；只用到 `openid`、`email`、`profile` 这几项，一般不用提交审核），然后"创建凭据 → OAuth 客户端 ID"，应用类型选"Web 应用"，"已获授权的重定向 URI"填 `https://你的域名/oauth/google/callback`。同意屏幕处于"测试"状态时只有测试用户能登录，要让所有人都能用，点"发布应用"。

**Discord**：在 [Discord 开发者门户](https://discord.com/developers/applications) 里新建一个应用，打开 OAuth2 页面，在 Redirects 里添加 `https://你的域名/oauth/discord/callback`，复制 Client ID，点 "Reset Secret" 拿到密钥。

然后写进数据目录的 `config.env`（或者环境变量），ID 和密钥要成对：

```bash
SUNKENSTAR_BASE_URL=https://forum.example.com
SUNKENSTAR_OAUTH_GITHUB_ID=Ov23li...
SUNKENSTAR_OAUTH_GITHUB_SECRET=...
SUNKENSTAR_OAUTH_GOOGLE_ID=1234-abc.apps.googleusercontent.com
SUNKENSTAR_OAUTH_GOOGLE_SECRET=...
SUNKENSTAR_OAUTH_DISCORD_ID=1234567890
SUNKENSTAR_OAUTH_DISCORD_SECRET=...
```

用户看到的是这样：

- **第一次用**：点"GitHub"，在 GitHub 上同意，回来起个用户名（默认填的是对方网站上的名字）就注册好了。对方确认过的邮箱直接用，算验证过；对方没给验证过的邮箱时（比如 Discord 账号没验证邮箱）要自己填一个，和普通注册一样要验证。
- **以后**：点一下就登录。被封禁的人用第三方账号也登不进来。
- **已经有本站账号的人**：先用原来的方式登录，在"账号设置"里点"绑定"。如果第三方账号的邮箱已经注册过本站，用它登录时会提示先登录再绑定，不会自动合并到那个账号：自动合并等于把账号的安全交给了对方网站。
- 一个第三方账号只能绑一个用户，每个网站每人只能绑一个。账号设置里能看到绑了哪个账号、上次什么时候用的，可以解绑；但至少要留一种登录方式（密码、Passkey 或另一个第三方账号），最后一种解绑不了。
- 用第三方账号注册的人没有密码，可以在账号设置的"密码"一节设一个，之后也能用用户名加密码登录。有邮箱的话，"忘记密码？"也能用来设密码。

站长要注意的几点：

- 论坛只要读取用户 ID、名字和邮箱的权限（GitHub 是 `read:user`、`user:email`，Google 是 `openid email profile`，Discord 是 `identify email`），不会替用户发东西。授权码换令牌用了 PKCE，`state` 绑定在浏览器的 Cookie 上，别人没法把自己的授权码塞给你，让你登录成他的账号。
- 服务器要能连上对方网站的接口（`github.com`、`api.github.com`、`oauth2.googleapis.com`、`openidconnect.googleapis.com`、`discord.com`）。连不上时用户会看到"第三方登录没有成功"，日志里有原因。服务器访问不了这些网站时，可以给程序设置 `HTTPS_PROXY` 环境变量走代理。
- 换了域名要到对方网站上把回调地址也改掉。绑定关系存在数据库里，跟着备份走，换服务器以后照样能用。

## 私信

页头的信封打开私信页（`/messages`），对话按最近一条消息排，有没看过的消息的对话带底色和小圆点；信封上的数字是这样的对话有几个。开新对话：在对方的个人主页点"发私信"，或者在私信页顶上输入用户名。

- **对话页**：新消息在下面，往上翻点"更早的消息"；按天分开，同一个人五分钟内连着发的挤在一起。`Ctrl+Enter`（Mac 上 `⌘+Enter`）发送。对方发来的消息实时出现，不用刷新；自己在别的标签页或者手机上发的也会同步过来。打开对话就算读过。
- **能写什么**：和发帖一样的 Markdown、表情、图片；`/roll` 发的时候就掷好。一条最多 2000 字。@ 照样变成链接，但不给被提到的人发通知。
- **谁能发**：能发帖的人才能发私信，没验证邮箱的、被禁言的不行。被禁言的人可以在已有的对话里回版主和管理员（申诉用）。
- **关掉接收**：账号设置最下面的"私信"里选"只有版主和管理员"，别人就开不了新对话，打开和你的对话页时会看到"没有开启私信"。已经有的对话里，自己说过话的，对方还能回。
- **防骚扰**：每人 5 分钟最多发 20 条，一天最多开 10 个新对话；版主和管理员不限。
- **发出去就不能改、不能撤回。**"删除对话"只清掉自己这边，对方那边还在；对方再发消息时对话重新出现，只显示新的。
- **不是端到端加密**：私信和帖子一样存在数据库里，能进服务器、拿到数据库或备份的人看得到（论坛的页面上，管理员也看不到别人的私信）。备份、换数据库、换服务器、同步转移时一起带走。

## 关注和屏蔽

- **关注帖子**：帖子页 1 楼下面、收藏旁边的小铃铛。关注以后有新回复时铃铛上来一条"在你关注的帖子里回复了"，点进去是第一条没看的回复；看之前再有回复也只有这一条，后面写着"共 N 条新回复"。自己发的帖子不用关注，本来就收到每条回复。只有自己知道关注了哪些帖子。
- **关注人**：在别人的个人主页点"关注"，他发新主题时提醒你（匿名版块里的不算）。资料卡上写着他关注了几个人、有几个粉丝，点进去是名单，名单是公开的。
- **首页"关注"标签**：登录以后首页和版块页的排序里多一个"关注"，放着关注的人发的主题和自己关注的帖子，按最新回复排。
- **屏蔽**：在他的个人主页点"···"，看清楚会怎样再点"屏蔽"。屏蔽以后：
  - 你们互相不能发私信，互相的关注都取消，他也不能再关注你；
  - 他回复你、@ 你、在楼中楼里回你、打赏你都不再提醒你，以前的这些通知也删掉；
  - 首页和版块里不显示他发的主题，帖子里他的楼层和楼中楼折起来，想看可以点开；
  - 对方不会收到任何通知，私信页上只写"现在不能给对方发私信"。
- **不能屏蔽的**：全站版主和管理员（处理事情的消息要收得到）；版块版主可以屏蔽。最多屏蔽 500 人。匿名版块里大家都是代号，屏蔽在那里不起作用，不然从哪层楼被折起来就能猜出代号背后是谁。
- **取消屏蔽**：在他的主页上点"取消屏蔽"，或者在账号设置的"屏蔽"一节里点。删掉的通知不会回来。

## 版块版主

全站版主管所有版块。人多了以后，可以请熟悉某个版块的人只管那一块。

- **怎么加**：后台"版块"列表里点"修改"，页面下面的"版块版主"里输入用户名，点"添加版主"；名单里每人后面有"撤掉"。一个人可以管几个版块，一个版块最多 20 个版块版主。后台的版块列表里有一栏写着每个版块的版主。加和撤都记进管理日志。
- **全站版主和管理员不用加**，本来就管所有版块。把一个版块版主的身份改成全站版主或管理员，原来记着的版块就清掉了，以后降回成员也不会悄悄变回版块版主。
- **能做什么**：只在自己的版块里：编辑、删除、恢复楼层和主题，删楼中楼，置顶、锁定，把主题移到别的版块（移走以后就不归他管了），在锁了的主题里照样回复，替楼主抽楼、结束投票、管竞猜，在匿名版块里看得到代号背后是谁。页头有"版务"入口，举报队列里只有自己版块的举报。
- **不能做什么**：禁言、封禁、改身份、看管理日志和处罚名单，这些全站的事还是只归全站版主和管理员。私信和上传也没有版主的特权，别人也能屏蔽他。
- **在哪里看得到**：版块页顶上列出这个版块的版主；帖子页上他的楼层标"本版版主"（在别的版块里和普通成员一样）；个人主页的资料卡上写着他管哪些版块。
- 演示数据里第三个演示账号（吃瓜群众）管吃瓜和影视两个版块，第四个管树洞。用 `demo3@example.com` 登录就能看到版块版主的样子。

## 精华帖

- **谁能加**：全站版主、管理员，和这个版块的[版块版主](#版块版主)。在帖子页右上角的"版务"菜单里点"加入精华"，加过的变成"取消精华"。加和取消都记进管理日志。删掉的主题不能加精。
- **在哪里看**：列表里标题下面一个橙色的"精华"（鼠标放上去写着什么时候加的），帖子页标题前面也有。首页和每个版块的排序里多一个"精华"，只列精华帖，最近加精的在前（置顶不往前排）。
- **楼主得到什么**：一条通知"把你的主题加入了精华"；主题第一次被加精时再得 30 星砂和金勋章"妙笔"。取消精华不收回，再加一次也不再发，所以来回加精刷不出星砂。版主加精自己的主题不发奖励，也不通知。匿名版块里的主题加精照样给星砂（流水只有自己看得到），不发勋章（勋章的日期和加精时间一对就知道是谁）。
- **从别的论坛搬过来**：Discuz 的精华帖（精华 1、2、3 都算）导进来还是精华，加精时间当作发帖时间；升级后第一次启动时给这些楼主补发"妙笔"。
- 演示数据里表态和收藏最多的几个主题被站长加了精，用 `demo2@example.com` 登录能看到加精的通知和勋章。

## 草稿

不用设置。发新帖、回帖、编辑帖子、写私信时，停手半秒就存一次草稿，关页面、切到别的应用之前也会再存一次。

- **存在哪**：只存在这台设备的这个浏览器里（`localStorage`），不传到服务器。所以换一台电脑、换个浏览器、用无痕窗口都看不到；清浏览器数据也会清掉。
- **怎么恢复**：回到同一个地方（同一个帖子的回复框、同一个人的私信、同一层楼的编辑页、发帖页）就自动填回去，版块、标题、投票选项这些也一起回来，输入框下面写着"已恢复上次没发出去的内容"。点"丢弃草稿"回到页面原来的样子（编辑页回到帖子原来的内容）。
- **什么时候删**：发出去以后马上删；发的时候出错了（比如标题没填、发得太快）草稿留着。七天没动过的草稿自动删掉。
- **按账号分开**：几个人用同一个浏览器，各自看到自己的草稿。退出登录时清掉这个账号在这个浏览器里的所有草稿，在网吧、公用电脑上用完记得退出。
- 楼中楼（一行短评论）不存草稿。

## 搜索引擎和订阅

不用设置，装好就有：

- **站点地图**：`https://你的域名/sitemap.xml`，列出首页、排行榜、所有版块和没删的主题。`robots.txt` 里已经写了它的地址，搜索引擎会自己找到；也可以在 Google Search Console、Bing 站长工具里手动提交。
- **订阅**：`/feed.xml` 是全站的新帖，`/b/版块/feed.xml` 是一个版块的新帖，`/t/帖子编号/feed.xml` 是一个帖子的新回复。页脚有订阅链接，RSS 阅读器打开网页也能自己找到。匿名版块里只显示代号。
- **分享卡片**：帖子链接发到聊天软件、社交网站时带标题、1 楼开头和配图（视频封面或 1 楼第一张图）。

**记得设置 `SUNKENSTAR_BASE_URL`**（安装向导里的"对外网址"）。站点地图、订阅和分享卡片里的地址都是完整地址，没设置时按访问时的域名生成，用 IP 或者别的域名访问时就会写成那个地址。

## 升级

### 在线升级

正式版本会定时检查更新（启动几分钟后一次，之后每 12 小时一次）。有新版本时，管理员会在导航栏"管理"旁边看到一个小红点；在"管理 → 系统"里能看到更新日志，也可以随时点"检查更新"。

点"升级到 vX"之后：

1. 下载对应架构的安装包，核对签名和校验值。更新清单用 ed25519 签名，公钥编译在程序里。
2. 先运行一次新程序，确认它能在这台机器上跑。
3. 备份数据库到数据目录的 `backups/`，保留最近 3 份：SQLite 直接复制一份 `.db`，PostgreSQL 导出一份备份包（`.tar.zst`）。
4. 替换程序文件，原地重启。进程号不变，systemd 和面板都察觉不到，网站中断一两秒。
5. 新版本启动时自动迁移数据库。如果启动失败（迁移出错、崩溃），会自动换回旧版本，后台会显示原因。

| 部署方式 | 在线升级 |
|---|---|
| 纯 VPS（`install.sh`） | 支持 |
| 宝塔"Go 项目"等直接运行程序文件的方式 | 支持，只要程序所在的目录对运行用户可写 |
| Docker、1Panel、Coolify 等容器 | 只提示新版本。升级时拉取新镜像：`docker compose pull && docker compose up -d`，或者在面板里更新镜像 |

`SUNKENSTAR_UPDATE` 可以改成 `auto`：每天凌晨 4–6 点（服务器时间）自动安装同一主版本内的新版本。某个版本自动升级失败过一次，就不会再自动装它。

### 命令行升级

习惯 SSH 的话，也可以在服务器上升级，装好后重启服务生效：

```bash
sudo systemd-run --pipe --wait -p User=sunkenstar -p EnvironmentFile=/etc/sunkenstar/sunkenstar.env /opt/sunkenstar/sunkenstar upgrade --yes
```

```bash
sudo systemctl restart sunkenstar
```

`sunkenstar upgrade --check` 只检查不安装。其他部署方式用运行论坛的用户、带上和启动时一样的配置执行 `sunkenstar upgrade`。

### 手动升级

- **Docker**：拉取或构建新镜像后重新创建容器。
- **systemd**：再运行一次 `install.sh`。
- **宝塔 Go 项目**：替换程序文件后重启。

新版本启动时同样会自动迁移数据库。

### 手动回滚

旧程序留在程序文件旁边（`sunkenstar.old`），升级前的数据库备份在 `backups/`：

```bash
sudo systemctl stop sunkenstar
```

```bash
sudo mv /opt/sunkenstar/sunkenstar.old /opt/sunkenstar/sunkenstar
```

```bash
sudo systemctl start sunkenstar
```

数据库迁移只加不删，旧版本一般能直接用升级后的数据库。不行的话，用升级前的备份恢复：SQLite 用 `backups/pre-upgrade-….db` 替换 `sunkenstar.db`；PostgreSQL 换回旧程序以后运行 `sunkenstar restore backups/pre-upgrade-….tar.zst --force`（命令的运行方式见下面的[备份](#备份)）。

## 备份

### 自动备份和后台

论坛每天凌晨 3 点（服务器时间）自动做一份备份包，放在数据目录的 `backups/` 里（systemd 部署是 `/var/lib/sunkenstar/backups`，Docker 是 `/data/backups`），保留最近 7 份。份数用 `SUNKENSTAR_BACKUP_KEEP` 调整，设成 `0` 就不自动备份。

管理页面的"备份"区块里可以立即备份、下载和删除备份。

- 备份包是一个 `.tar.zst` 文件，里面是每张表的数据和校验值，和数据库无关：PostgreSQL 导出的能恢复到 SQLite，反过来也行。
- 备份包里有用户的邮箱和密码哈希，下载以后请妥善保管。
- `backups/` 和数据库在同一台服务器上，硬盘坏了会一起丢。请打开[异地备份](#异地备份)，或者定期下载一份。
- 自动备份不带上传的图片，"立即备份"可以勾选带上，见[图片和备份](#图片和备份)。

### 异地备份

设置一个 S3 兼容的对象存储（Cloudflare R2、AWS S3、Backblaze B2、MinIO……），每次备份完（每天的自动备份、后台的"立即备份"、命令行 `sunkenstar backup`）就把备份包传一份上去，远端保留最近 30 份。服务器整个丢了，在新服务器上配好同样的设置，一条命令就能恢复。

| 环境变量 | 说明 |
|---|---|
| `SUNKENSTAR_BACKUP_S3_BUCKET` | 备份放在哪个桶；留空表示不上传。**要用不公开的桶** |
| `SUNKENSTAR_BACKUP_S3_ENDPOINT` | 接口地址，R2 是 `https://<账号 ID>.r2.cloudflarestorage.com`；留空沿用 `SUNKENSTAR_S3_ENDPOINT` |
| `SUNKENSTAR_BACKUP_S3_REGION` | 区域；留空沿用 `SUNKENSTAR_S3_REGION`（默认 `auto`）。用 AWS S3 时填桶所在的区域 |
| `SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID` / `SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY` | 访问密钥，用环境变量或配置文件设置；留空沿用图片那组密钥 |
| `SUNKENSTAR_BACKUP_S3_PREFIX` | 桶里的目录，默认 `backups/`。几个站共用一个桶时各用各的目录 |
| `SUNKENSTAR_BACKUP_S3_KEEP` | 远端保留最近几份，默认 `30`；`0` 表示从不删除 |
| `SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST` | 用 `桶名.接口域名` 的地址；留空沿用 `SUNKENSTAR_S3_VIRTUAL_HOST` |

Cloudflare R2 的例子：在 R2 里新建一个桶（不要打开公开访问），再创建一个 API 令牌，权限选"对象读和写"，只给这个桶。

```bash
SUNKENSTAR_BACKUP_S3_ENDPOINT=https://<账号 ID>.r2.cloudflarestorage.com
SUNKENSTAR_BACKUP_S3_BUCKET=forum-backups
SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID=…
SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY=…
```

图片已经存在同一个 R2 账号里的话，只要多填一行 `SUNKENSTAR_BACKUP_S3_BUCKET`，接口地址和密钥都沿用图片的设置（那组密钥要能写这个桶）。

- 管理页面"备份"区块里的"异地备份"一栏显示传到哪、远端有几份，本地已经传上去的备份标着"已上传"。
- 上传失败不影响本地的备份。后台会显示原因（比如密钥不对时是 `HTTP 403 SignatureDoesNotMatch`），日志里也有记录；改好以后点"立即上传"，或者等下次备份完自动补传。命令行 `sunkenstar backup` 上传失败时退出码不是 0，可以接到定时任务的告警里。
- 传的是 `backups/` 里的备份包（每天的自动备份和手动备份），在线升级前的备份不传。第一次打开时，本地已有的备份也会补传上去。远端保留的是本地和远端合起来最新的那几份，多出来的旧备份在上传成功以后删掉；只动 `sunkenstar-backup-*.tar.zst`，桶里别的文件不碰。
- 备份包里有用户的邮箱和密码哈希，所以**不能放在公开的桶里**：备份的桶和图片的桶（`SUNKENSTAR_UPLOAD_STORAGE=s3` 时）是同一个的话，论坛会拒绝启动。
- 论坛的密钥能删远端的备份。担心服务器被人攻破、连远端的备份一起删掉的话，在对象存储那边给桶加保留规则（R2 的 Bucket Lock、S3 的 Object Lock），把 `SUNKENSTAR_BACKUP_S3_KEEP` 设成 `0`，旧备份交给对象存储的生命周期规则清理。
- 单个备份包最大 5 GB（不分片上传的上限），只备份数据库的话一般远小于这个大小。

### 命令行备份

命令要用和论坛一样的配置运行。systemd 部署：

```bash
sudo systemd-run --pipe --wait -p User=sunkenstar -p EnvironmentFile=/etc/sunkenstar/sunkenstar.env /opt/sunkenstar/sunkenstar backup
```

Docker（论坛不用停）：

```bash
docker compose run --rm sunkenstar backup
```

`backup` 默认放到 `backups/`，和自动备份一起清理；`--out 文件` 写到指定位置，`--out -` 写到标准输出。默认带上本地存的图片，`--no-uploads` 只备份数据库（见[图片和备份](#图片和备份)）。

### 恢复

先停掉论坛，再从备份包恢复，然后启动论坛：

```bash
sunkenstar restore /var/lib/sunkenstar/backups/sunkenstar-backup-20261219-030000.tar.zst --force
```

systemd 部署照上面的方式运行，把命令最后的 `backup` 换成 `restore 文件 --force`。Docker：

```bash
docker compose stop sunkenstar
```

```bash
docker compose run --rm sunkenstar restore /data/backups/sunkenstar-backup-20261219-030000.tar.zst --force
```

```bash
docker compose start sunkenstar
```

- 数据库里已经有用户时必须加 `--force`。恢复前会显示备份的版本、时间和要恢复到哪个数据库，确认以后才清空现有数据；`--yes` 跳过确认。
- 整个恢复在一个事务里，写完逐表核对，中途出错数据库保持原样。
- 新版本能恢复旧版本的备份，新加的字段用默认值；旧版本恢复不了新版本的备份，会提示先升级。
- 从异地备份恢复：`sunkenstar restore remote:latest --force` 下载远端最新的一份恢复，`remote:sunkenstar-backup-20261219-030000.tar.zst` 指定某一份（文件名在后台的"异地备份"里能看到）。新服务器上只要配好同样的 `SUNKENSTAR_BACKUP_S3_*` 设置就能用。
- 备份包不在服务器上时，可以从标准输入读：`sunkenstar restore - --force --yes < 备份文件`（Docker 用 `docker compose run --rm -T sunkenstar restore - --force --yes < 备份文件`）。

**每隔一段时间实际恢复一次，确认备份能用。** 恢复到一个临时的 SQLite 文件最简单，不会碰到正在用的数据库：

```bash
sunkenstar restore 备份文件 --db-driver sqlite --db-dsn /tmp/restore-test.db
```

## 换数据库

SQLite 和 PostgreSQL 可以互换。先停掉论坛，然后运行：

```bash
sunkenstar switch-db --to "postgres://sunkenstar:密码@127.0.0.1:5432/sunkenstar?sslmode=disable"
```

换回 SQLite 时 `--to` 写数据库文件的路径，例如 `--to /var/lib/sunkenstar/sunkenstar.db`。

`switch-db` 先在 `backups/` 里备份现在的数据库，再写入新数据库并逐表核对，旧数据库原样保留。完成后按提示把 `SUNKENSTAR_DB_DRIVER` 和 `SUNKENSTAR_DB_DSN` 改成新数据库，重启论坛就换过去了。新数据库里已经有数据时会拒绝写入，确定要覆盖再加 `--force`。

## 换服务器

最省事的是在新服务器的安装向导里搬：

1. 在新服务器上装好沉星（任意一种安装方式），打开网站进入安装向导，选顶上的"从旧站搬过来"。
2. 在旧站管理页面的"备份 → 迁移到新服务器"里生成迁移令牌。页面上列着向导里要填的"旧站地址"和"迁移令牌"。
3. 回到新服务器的向导，填上安装码、数据库、站点设置、旧站地址和令牌，点"开始搬家"。看着进度走完，页面跳到登录页，用旧站的账号登录。
4. 确认一切正常以后，把域名解析到新服务器。

也可以用命令：新服务器装好以后**不用注册账号**，在旧站生成令牌，然后在新服务器上运行页面显示的命令，例如：

```bash
sunkenstar restore https://旧站域名 --token 迁移令牌
```

Docker 部署在 `docker-compose.yml` 所在的目录运行 `docker compose run --rm sunkenstar restore https://旧站域名 --token 迁移令牌`。运行完重启新站。

- 数据通过 HTTPS 直接从旧站拉到新站，写完逐表核对。旧站必须能用 HTTPS 访问，令牌不会明文传输。
- 令牌 30 分钟内有效，完整拉取一次就作废；中途断了可以用同一个令牌重试。
- 拉取的是那一刻的数据，之后旧站上的新内容不会带过去，所以挑人少的时候做；不想停的话用下面的[不停机换服务器](#不停机换服务器)。
- 旧站存在本地的图片一起拉过来，写到新站数据目录的 `uploads/`。图片存在对象存储或图床的，新站照样配好同样的设置就行。
- 旧服务器已经打不开了：配了[异地备份](#异地备份)的话，新服务器装好以后配上同样的 `SUNKENSTAR_BACKUP_S3_*` 设置，运行 `sunkenstar restore remote:latest`。
- 旧站不能用 HTTPS 的话，在旧站后台下载一份备份包（勾上"包括图片"），在新服务器的安装向导里选"从备份恢复"上传，或者 `scp` 到新服务器上用 `restore` 恢复，效果一样。

### 不停机换服务器

人多、不想停的时候，让新服务器先跟着旧站同步，准备好了再切过去，旧站只读几秒钟：

1. 新服务器装好沉星，先别启动论坛（也不用注册账号）。
2. 在旧站管理页面的"备份 → 迁移到新服务器"里生成迁移令牌，复制页面上 `sunkenstar sync` 开头的那条命令，在新服务器上运行，例如：

   ```bash
   sunkenstar sync https://旧站域名 --token 迁移令牌
   ```

   先复制一份旧站，然后一直跟着旧站的新内容同步，屏幕上显示落后多少条；旧站后台也能看到"新服务器正在同步"。Ctrl+C 可以先停下，再运行 `sunkenstar sync` 接着同步。
3. 准备好了按回车切换：旧站停止写入，新服务器拉完最后的变化、逐表核对、补齐图片，然后告诉旧站切换完成。整个过程旧站只读几秒到几十秒，页面上提示"论坛正在切换到新服务器"，大家照样能看帖子。
4. 马上启动新站（`systemctl start sunkenstar`、`docker compose up -d` 或者 `sunkenstar serve`），把域名解析到新服务器。旧站先别关，等解析生效、大家都到了新站再关。

- 新站换了地址的话加上 `--new-url https://新地址`：切换以后旧站把所有访问永久跳转过去，链接都不会失效。不加的话旧站一直只读，提示论坛已经搬走。
- 不在终端前面（比如用 `nohup` 跑）的话加上 `--switch`，追上旧站以后自动切换。
- 切换时最多冻结 10 分钟（`--freeze` 可以改，最长 1 小时）：到时间还没切完，或者中途出了错，旧站自动恢复写入，再运行一次接着来。
- 新服务器上同步还没切完时 `serve` 不会启动，免得两边同时写。要放弃这次搬家：删掉新服务器数据目录里的 `sync-from.json`，到旧站后台点"停止同步"。
- 切换以后想让旧站重新可写（比如搬错了），在旧站运行 `sunkenstar sync --reset`，然后重启旧站。
- 两边的数据库可以不一样（SQLite 搬到 PostgreSQL 也行），但程序版本要一样，不一样时会提示先升级。
- systemd 部署用论坛的用户和配置运行（`--pty` 才能按回车）：`sudo systemd-run --pty -p User=sunkenstar -p EnvironmentFile=/etc/sunkenstar/sunkenstar.env /opt/sunkenstar/sunkenstar sync https://旧站域名 --token 迁移令牌`。Docker 部署在 `docker-compose.yml` 所在的目录运行 `docker compose run --rm sunkenstar sync https://旧站域名 --token 迁移令牌`。

## 从其他论坛导入

能从 Discuz! X3.x、phpBB 3.0–3.3 和 Flarum 1.x 搬过来。导入只读旧论坛的数据库，不会改它，可以一边让旧站照常开着一边试。

1. 装好沉星（任意一种安装方式），**先别走安装向导**，也不要注册账号：导入只往空的论坛里写。导入写进配置里的数据库：没配过就是数据目录里的 SQLite，Docker Compose 是自带的 PostgreSQL；想用别的先按[配置](#配置)设好 `SUNKENSTAR_DB_DRIVER` 和 `SUNKENSTAR_DB_DSN`。
2. 确认新服务器能连上旧论坛的 MySQL 或 MariaDB（同一台机器最简单；不在同一台时，给旧库开一个只读账号，或者先把旧库导出来在新服务器上导入一份）。
3. 运行（Discuz 换成 `phpbb` 或 `flarum`）：

   ```bash
   sunkenstar import discuz --from "mysql://用户:密码@127.0.0.1:3306/旧库名" --old-url https://bbs.example.com
   ```

   屏幕上显示读到了多少用户、多少楼层，最后列出导进来的数量和需要注意的地方（改了名的用户、没有密码的用户等）。
4. 启动论坛（已经启动、停在安装向导的话重启一下），用旧站管理员的账号和密码登录，在后台改站名、外观这些设置。
5. 把旧域名解析到新服务器（或者在旧服务器的 Nginx 上把旧论坛的地址转到新站）。旧链接会自动跳到新地址。

常用参数：

- `--old-url`：旧站的地址。帖子里指向旧站的链接改成新地址；附件留在旧站，图片和下载链接指向那里，所以**旧站的附件目录要继续能访问**（只留个静态文件服务就行）。不给的话附件写成"[附件：文件名]"。
- `--prefix`：表名前缀，一般不用写，会自己找（Discuz 通常是 `pre_`，phpBB 是 `phpbb_`）。
- `--db-charset latin1`：导进来的中文变成"ç»¼åˆ"这样的乱码时加上。老站常见：表声明的是 latin1，里面存的其实是 UTF-8。
- `--uc`、`--uc-prefix`：Discuz 的 UCenter 装在另一个库时，它的地址和表名前缀。
- `--all-boards`：默认不导入不公开的版块（隐藏的、有密码的、只许部分用户看的），免得内部讨论被公开。确定要导就加上。
- `--out 文件`：只生成一个备份包，不写数据库。以后用 `sunkenstar restore 文件` 导入，也可以拿到别的服务器上导。
- `--force`：论坛里已经有用户和帖子时也导入，**现有的数据会被清空**；加 `--yes` 不用确认。

Docker 部署在 `docker-compose.yml` 所在的目录运行 `docker compose run --rm sunkenstar import discuz --from "mysql://…"`（旧库在宿主机上时，主机名写宿主机在 Docker 网络里的地址，不是 `127.0.0.1`）。systemd 部署用论坛的用户和配置运行：`sudo systemd-run --pty -p User=sunkenstar -p EnvironmentFile=/etc/sunkenstar/sunkenstar.env /opt/sunkenstar/sunkenstar import discuz --from "mysql://…"`。

导进来什么、怎么对应：

- **用户**：用户名、邮箱、注册时间、管理员和版主、封禁和禁言。用户名重复（大小写不同也算）的在后面加 `-旧ID`；邮箱重复或者没有邮箱的换成一个占位邮箱，这些人要找管理员改邮箱才能用找回密码。
- **密码**：原来的密码照样能用（Discuz 的 UCenter、phpBB 的 bcrypt 和 phpass、Flarum 的 bcrypt），第一次登录成功后自动换成 argon2id。少数认不出的旧密码导进来是空的，那些人用"忘记密码？"设一个。
- **帖子**：版块、主题、每一层楼，置顶、锁定、删除的状态都保留（Discuz 的精华帖也还是精华），楼层号按原来的顺序重新排。BBCode 转成 Markdown，引用带着作者和楼层链接，单独一行的视频链接变成播放器。表态都算 👍（Discuz 的推荐和点评支持、Flarum 的赞）。
- **不导入**：私信、积分、勋章、投票、草稿、不公开的版块。游客和匿名发的帖子归到一个叫"游客"的占位用户（不能登录）。
- **旧链接**：`forum.php?mod=viewthread&tid=1`、`thread-1-2-1.html`、`viewtopic.php?t=1`、`/d/12-标题/5` 这类地址会 301 跳到对应的主题、楼层、版块或个人主页。

整个导入在一个事务里，写完逐表核对，中途出错新论坛的数据库原样不动，改好再运行一次就行。

## 开发

需要 Go 1.26 以上（`go.mod` 会自动拉取指定的工具链）。

```bash
make run
```

第一次运行会进入安装向导。想直接用演示数据，先运行下面的命令再 `make run`：

```bash
make seed
```

改了 `*.templ` 模板或 `internal/ent/schema` 之后重新生成代码：

```bash
make generate
```

测试默认用 SQLite；设置 `SUNKENSTAR_TEST_PG_DSN` 后也会在 PostgreSQL 上跑（测试库会被清空，请用专门的库）：

```bash
make test
```

```bash
SUNKENSTAR_TEST_PG_DSN='postgres://user:pass@127.0.0.1:5432/sunkenstar_test?sslmode=disable' make test-pg
```

导入器的测试要一个 MySQL 或 MariaDB（账号要能建库、删库，测试建的库名以 `sstest_` 开头，跑完删掉）：

```bash
SUNKENSTAR_TEST_MYSQL_DSN='user:pass@tcp(127.0.0.1:3306)/' go test ./internal/importer/
```

目录结构：

```
cmd/sunkenstar/      入口程序：serve、migrate、upgrade、backup、restore、sync、switch-db、import、reset-password、seed、healthcheck、version
internal/config/     配置（命令行参数、环境变量、config.env）
internal/db/         数据库连接、迁移、变更日志、同步转移时的写入闸门
internal/ent/        数据模型（schema/ 是源文件，其余是生成的代码）
internal/forum/      论坛业务：用户、版块、主题、楼层、表情回应、热度、通知、上传记录、找回密码、验证邮箱
internal/web/        路由、中间件、静态文件、安装向导；views/ 是 templ 模板
internal/theme/      风格和配色的列表
internal/update/     在线升级：检查、验签、下载、备份、替换、回滚
internal/backup/     备份包：导出、恢复、核对，定时备份和迁移令牌，不停机同步转移
internal/importer/   从 Discuz、phpBB、Flarum 导入：读旧库、BBCode 和 s9e 转 Markdown、旧链接跳转
internal/upload/     图片：检查格式、去掉元数据、转正和缩小，本地、对象存储和图床三种存储
internal/mail/       用 SMTP 发邮件；mailtest/ 是测试用的假邮件服务器
tools/release/       发版工具：生成签名密钥、生成并签名更新清单
deploy/              systemd、安装脚本、Nginx 和 Caddy 示例
docs/design.md       技术方案
```

## 发版

在线升级需要一对签名密钥，只需要生成一次：

```bash
make keygen
```

在 GitLab 项目的 Settings → CI/CD → Variables 里设置：

| 变量 | 内容 |
|---|---|
| `GITLAB_TOKEN` | 有 `api` 权限的令牌，GoReleaser 用它创建 Release |
| `SUNKENSTAR_UPDATE_PUBKEY` | 公钥，编译时写进程序，可以公开 |
| `SUNKENSTAR_SIGNING_KEY` | 私钥，勾选 Protected 和 Masked，不要提交到仓库 |

再在 Settings → Repository → Protected tags 里把 `v*` 设成受保护的 tag（受保护的变量只在受保护的 tag 上可用），然后打 tag 推送。tag 的说明就是更新日志，会显示在论坛后台：

```bash
git tag -a v0.1.0 -m "这一版的更新日志（Markdown）"
```

```bash
git push origin v0.1.0
```

版本号慢慢涨：第一个正式版本是 `v0.1.0`；修 bug 和小改动只加第三位（`v0.1.0` → `v0.1.1` → `v0.1.2`），攒够一批明显的新功能才加第二位（`v0.2.0`）；正式对外发布、稳定下来之前一直停在 `v0.x`。还没打过 tag 的提交编译出来都是 `dev`，不会检查更新，也不占版本号。

CI 会编译、发 Release、推 Docker 镜像，再把签好名的更新清单和安装包传到项目的软件包仓库（`packages/generic/sunkenstar/latest/latest.json`），各个论坛就能检查到这个版本。项目是私有的话，论坛要设置 `SUNKENSTAR_UPDATE_TOKEN`（有 `read_api` 权限的令牌）才能下载。

私钥丢了可以重新生成，但已经发出去的版本只认旧公钥，换钥匙以后要手动升级一次。

## 技术栈

Go · 标准库 `net/http` · Ent · PostgreSQL / SQLite（pgx、modernc） · go-sql-driver/mysql（导入旧论坛） · templ + HTMX 2 · SSE · 手写 CSS · goldmark · argon2id · WebAuthn（go-webauthn） · GoReleaser
