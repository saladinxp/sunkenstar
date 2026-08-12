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
- **多种风格**：外观分三层，访客在页头随意组合，站长可以设默认值：
  - 风格：**缪斯**（博客 HUD：扫描线、状态栏、跑马灯、大日期）、**纳米**（探针：数字卡片和主题卡片阵列）、**简约**（左边版块、右边列表）
  - 配色：玫瑰金、冰蓝、素白、星云、青碧
  - 每套配色都有白天和黑夜两个版本，也可以跟随系统
- **中英文界面**，按浏览器语言自动选择，页脚可以切换。
- **安全默认值**：argon2id 密码哈希、严格的 CSP（没有内联脚本和样式）、跨站请求防护、按 IP 限流、只信任配置里的反向代理。
- **为迁移做好准备**：每次数据变更都记录在变更日志表里，为以后的备份包、换数据库和不停机同步转移打基础（见[技术方案](docs/design.md)）。

## 快速试用

有 Docker 的话，一条命令就能跑起来（SQLite，数据在 `sunkenstar-data` 卷里）：

```bash
docker build -t sunkenstar .
```

```bash
docker run -d --name sunkenstar -p 127.0.0.1:8080:8080 -v sunkenstar-data:/data sunkenstar
```

打开 http://127.0.0.1:8080 ，**第一个注册的用户自动成为管理员**。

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
- **不用 Docker**：从 Releases 下载对应架构的程序文件，在"网站 → Go 项目"里添加项目：执行文件选 `sunkenstar`，启动参数填 `serve`，端口填 `8080`，环境变量参照 [`.env.example`](.env.example)。数据库可以用面板装的 PostgreSQL，也可以直接用 SQLite。

### 纯 VPS（systemd）

从 Releases 下载并解压（压缩包里有程序文件、`.env.example` 和 `deploy/`），然后：

```bash
sudo sh deploy/install.sh ./sunkenstar
```

脚本会创建系统用户 `sunkenstar`、生成 `/etc/sunkenstar/sunkenstar.env`、注册并启动服务，数据放在 `/var/lib/sunkenstar`。再次运行就是升级（换程序文件并重启，不覆盖配置）。反向代理用 [`deploy/Caddyfile.example`](deploy/Caddyfile.example)（自动 HTTPS）或 [`deploy/nginx.conf.example`](deploy/nginx.conf.example)。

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

## 备份和升级

- **PostgreSQL**：用面板的定时数据库备份，或 `pg_dump`。
- **SQLite**：备份数据目录（`data/`、Docker 的 `/data` 卷或 `/var/lib/sunkenstar`）。
- **升级**：Docker 拉取或构建新镜像后重新创建容器；systemd 再运行一次 `install.sh`；宝塔 Go 项目替换程序文件后重启。新版本启动时会自动迁移数据库。

后台一键升级、和数据库无关的备份包、换数据库和换服务器向导都在路线图里，见[技术方案](docs/design.md)。

**每隔一段时间实际恢复一次，确认备份能用。**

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
cmd/sunkenstar/      入口程序：serve、migrate、seed、healthcheck、version
internal/config/     配置（环境变量和命令行参数）
internal/db/         数据库连接、迁移、变更日志
internal/ent/        数据模型（schema/ 是源文件，其余是生成的代码）
internal/forum/      论坛业务：用户、版块、主题、楼层、表情回应、热度
internal/web/        路由、中间件、静态文件；views/ 是 templ 模板
internal/theme/      风格和配色的列表
deploy/              systemd、安装脚本、Nginx 和 Caddy 示例
docs/design.md       技术方案
```

## 技术栈

Go · 标准库 `net/http` · Ent · PostgreSQL / SQLite（pgx、modernc） · templ + HTMX 2 · 手写 CSS · goldmark · argon2id · GoReleaser
