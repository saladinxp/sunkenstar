# 沉星 SunkenStar

> **Sunken, not lost.** 每颗沉星，终会被看见。

沉星是一个轻量、自托管的社区论坛：盖楼、吃瓜、闲聊。名字的意思是沉在海底的星星——蛰伏着，等待一鸣惊人。站标里的星会跟着版本慢慢"醒来"：0.0.x 时沉在海平线下（蛰伏），0.x 浮出水面透出微光，1.0 以后完全升起（闪耀）。

| 缪斯 · 玫瑰金 · 白天 | 纳米 · 星云 · 黑夜 | 简约 · 青碧 · 白天 |
|---|---|---|
| ![缪斯风格](docs/screenshots/muse.jpg) | ![纳米风格](docs/screenshots/nano.jpg) | ![简约风格](docs/screenshots/clean.jpg) |

## 特点

- **单个程序文件**：Go 编译，空闲内存几十 MB，1 核 1G 就能跑；不需要 Redis、Node 或 Python。
- **两种数据库**：PostgreSQL（推荐）或 SQLite（零配置，适合小站和试用）。同一套测试在两种数据库上都跑。
- **楼层文化**：楼主、沙发、板凳、地板；表情回应 👍 😂 🍉 🔥 😮；热门、最新回复、新帖三种排序。
- **版务**：作者能编辑、删除自己的帖子；版主和管理员能置顶、锁定、移动、删除和恢复，删掉的楼层保留楼层号。用户可以举报楼层，版主在举报队列里删除或忽略；捣乱的人可以禁言或封禁（限时或永久），封禁时可以顺手删掉对方最近 24 小时的帖子。版主和管理员对别人内容的操作都记进管理日志。
- **通知**：有人回复你的主题、回复你的楼层、或者写 @你的用户名 时，页头的铃铛上会出现数字；打开那一楼就算读过。中文名字后面直接接着字也能认出来（"@阿猫你看"）。
- **多种风格**：外观分三层，访客在页头随意组合，站长可以设默认值：
  - 风格：**缪斯**（博客 HUD：扫描线、状态栏、跑马灯、大日期）、**纳米**（探针：数字卡片和主题卡片阵列）、**简约**（左边版块、右边列表）
  - 配色：玫瑰金、冰蓝、素白、星云、青碧
  - 每套配色都有白天和黑夜两个版本，也可以跟随系统
- **后台在线升级**：有新版本时后台提示，点一下就升级。更新包有签名，升级前自动备份数据库，原地重启只中断一两秒，新版本起不来会自动换回旧版本。
- **备份和迁移**：每天自动备份，后台可以立即备份和下载。备份包和数据库无关，PostgreSQL 导出的能恢复到 SQLite，反过来也行，恢复后逐表核对。换数据库一条命令；换服务器时在旧站后台生成迁移令牌，新服务器一条命令把数据拉过去。
- **中英文界面**，按浏览器语言自动选择，页脚可以切换。
- **安全默认值**：argon2id 密码哈希、严格的 CSP（没有内联脚本和样式）、跨站请求防护、按 IP 限流、只信任配置里的反向代理。
- **为同步转移做好准备**：每次数据变更都记录在变更日志表里，为以后不停机的同步转移打基础（见[技术方案](docs/design.md)）。

## 快速试用

有 Docker 的话，一条命令就能跑起来（SQLite，数据在 `sunkenstar-data` 卷里）：

```bash
docker build -t sunkenstar .
```

```bash
docker run -d --name sunkenstar -p 127.0.0.1:8080:8080 -v sunkenstar-data:/data sunkenstar
```

打开 http://127.0.0.1:8080 ，**第一个注册的用户自动成为管理员**。要找人帮忙管理，在对方的个人主页上把身份改成"版主"。

想先看看效果，可以在空库上写入演示数据（所有演示账号的密码都是 `demo-password`）：

```bash
docker exec sunkenstar sunkenstar seed
```

## 安装

论坛默认只监听本机的 8080 端口，HTTPS 交给面板或反向代理。无论哪种装法，都要把 `SUNKENSTAR_BASE_URL` 设成对外访问地址，例如 `https://forum.example.com`。

### Docker Compose（论坛 + PostgreSQL）

```bash
cp .env.example .env
```

编辑 `.env`，至少填 `POSTGRES_PASSWORD` 和 `SUNKENSTAR_BASE_URL`，然后：

```bash
docker compose up -d
```

再用 Nginx 或 Caddy 把域名反向代理到 `127.0.0.1:8080`，示例在 [`deploy/`](deploy/)。

### 1Panel

1. "容器 → 编排 → 创建编排"，粘贴 [`docker-compose.yml`](docker-compose.yml) 的内容，环境变量里填 `POSTGRES_PASSWORD` 和 `SUNKENSTAR_BASE_URL`。
2. "网站 → 创建网站 → 反向代理"，代理地址填 `http://127.0.0.1:8080`，再申请证书。

面板里没有源码可以构建，所以要用已经构建好的镜像：打 tag 发版时 CI 会把镜像推到 GitLab 的容器镜像仓库，把环境变量 `SUNKENSTAR_IMAGE` 设成那个镜像地址即可；也可以先在服务器上执行 `docker build -t sunkenstar .`。

### 宝塔 / aaPanel

- **用 Docker**：在 Docker 管理器的编排里粘贴 `docker-compose.yml`，其余同 1Panel。
- **不用 Docker**：从 Releases 下载对应架构的程序文件，在"网站 → Go 项目"里添加项目：执行文件选 `sunkenstar`，启动参数填 `serve`，端口填 `8080`，环境变量参照 [`.env.example`](.env.example)。数据库可以用面板装的 PostgreSQL，也可以直接用 SQLite。以后在论坛后台就能在线升级。

### 纯 VPS（systemd）

从 Releases 下载并解压（压缩包里有程序文件、`.env.example` 和 `deploy/`），然后：

```bash
sudo sh deploy/install.sh ./sunkenstar
```

脚本会创建系统用户 `sunkenstar`，把程序装到 `/opt/sunkenstar`（`/usr/local/bin/sunkenstar` 是指向它的链接），生成 `/etc/sunkenstar/sunkenstar.env`，注册并启动服务，数据放在 `/var/lib/sunkenstar`。以后在论坛后台在线升级；再次运行脚本就是手动升级（换程序文件并重启，不覆盖配置）。反向代理用 [`deploy/Caddyfile.example`](deploy/Caddyfile.example)（自动 HTTPS）或 [`deploy/nginx.conf.example`](deploy/nginx.conf.example)。反向代理用 [`deploy/Caddyfile.example`](deploy/Caddyfile.example)（自动 HTTPS）或 [`deploy/nginx.conf.example`](deploy/nginx.conf.example)。

### Coolify / Dokploy / Easypanel

用这个仓库的 Dockerfile 部署，或者填构建好的镜像地址；数据卷挂到 `/data`，数据库用面板一键装的 PostgreSQL。

## 配置

所有配置都可以用环境变量或命令行参数（`sunkenstar serve -h`）提供，完整说明见 [`.env.example`](.env.example)。

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `SUNKENSTAR_ADDR` | `:8080` | 监听地址 |
| `SUNKENSTAR_BASE_URL` | | 对外访问地址 |
| `SUNKENSTAR_DATA_DIR` | `./data` | 数据目录 |
| `SUNKENSTAR_DB_DRIVER` | `sqlite` | `sqlite` 或 `postgres` |
| `SUNKENSTAR_DB_DSN` | | PostgreSQL 连接串 |
| `SUNKENSTAR_SITE_NAME` / `SUNKENSTAR_SITE_DESC` | | 站名和简介，留空按语言显示默认值 |
| `SUNKENSTAR_LANG` | `zh-CN` | 默认语言：`zh-CN` 或 `en` |
| `SUNKENSTAR_SKIN` | `muse` | 默认风格：`muse`、`nano`、`clean` |
| `SUNKENSTAR_THEME` | `rose` | 默认配色：`rose`、`ice`、`white`、`nebula`、`teal` |
| `SUNKENSTAR_TRUSTED_PROXIES` | `127.0.0.1/8,::1/128` | 信任的反向代理地址段 |
| `SUNKENSTAR_LOG_LEVEL` | | 填 `debug` 输出更多日志 |
| `SUNKENSTAR_UPDATE` | `manual` | 在线升级：`manual`、`auto`、`notify`、`off`（Docker 镜像里默认 `notify`） |
| `SUNKENSTAR_UPDATE_URL` | 发版时写入 | 更新源（`latest.json` 的地址），一般不用改 |
| `SUNKENSTAR_UPDATE_TOKEN` | | 更新源在私有仓库里时的访问令牌 |
| `SUNKENSTAR_BACKUP_KEEP` | `7` | 自动备份保留几份，`0` 表示不自动备份 |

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
- `backups/` 和数据库在同一台服务器上，硬盘坏了会一起丢。重要的站请定期下载一份，或者用面板把这个目录同步到别处。

### 命令行备份

命令要用和论坛一样的配置运行。systemd 部署：

```bash
sudo systemd-run --pipe --wait -p User=sunkenstar -p EnvironmentFile=/etc/sunkenstar/sunkenstar.env /opt/sunkenstar/sunkenstar backup
```

Docker（论坛不用停）：

```bash
docker compose run --rm sunkenstar backup
```

`backup` 默认放到 `backups/`，和自动备份一起清理；`--out 文件` 写到指定位置，`--out -` 写到标准输出。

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

1. 在新服务器上装好沉星（任意一种安装方式），**不用注册账号**。
2. 在旧站管理页面的"备份 → 迁移到新服务器"里生成迁移令牌。
3. 在新服务器上运行页面显示的命令，例如：

   ```bash
   sunkenstar restore https://旧站域名 --token 迁移令牌
   ```

   Docker 部署在 `docker-compose.yml` 所在的目录运行 `docker compose run --rm sunkenstar restore https://旧站域名 --token 迁移令牌`。

4. 重启新站，确认一切正常以后，把域名解析到新服务器。

- 数据通过 HTTPS 直接从旧站拉到新站，写完逐表核对。旧站必须能用 HTTPS 访问，令牌不会明文传输。
- 令牌 30 分钟内有效，完整拉取一次就作废；中途断了可以用同一个令牌重试。
- 拉取的是那一刻的数据，之后旧站上的新内容不会带过去，所以挑人少的时候做。
- 旧站不能用 HTTPS 的话，在旧站后台下载一份备份包，`scp` 到新服务器上用 `restore` 恢复，效果一样。

## 开发

需要 Go 1.26 以上（`go.mod` 会自动拉取指定的工具链）。

```bash
make run
```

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

目录结构：

```
cmd/sunkenstar/      入口程序：serve、migrate、upgrade、backup、restore、switch-db、seed、healthcheck、version
internal/config/     配置（环境变量和命令行参数）
internal/db/         数据库连接、迁移、变更日志
internal/ent/        数据模型（schema/ 是源文件，其余是生成的代码）
internal/forum/      论坛业务：用户、版块、主题、楼层、表情回应、热度
internal/web/        路由、中间件、静态文件；views/ 是 templ 模板
internal/theme/      风格和配色的列表
internal/update/     在线升级：检查、验签、下载、备份、替换、回滚
internal/backup/     备份包：导出、恢复、核对，定时备份和迁移令牌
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

Go · 标准库 `net/http` · Ent · PostgreSQL / SQLite（pgx、modernc） · templ + HTMX 2 · 手写 CSS · goldmark · argon2id · GoReleaser
