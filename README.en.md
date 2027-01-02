# SunkenStar

[简体中文](README.md) | **English**

> **Sunken, not lost.**

SunkenStar is a lightweight, self-hosted community forum. It is one Go binary with SQLite or PostgreSQL behind it. There is no Redis, Node or Python to run, it idles at a few tens of MB of memory, and a 1-core, 1 GB server is enough to start with. A first visit to the home page downloads about 190 KB.

The name means a star resting on the sea floor. Good threads sink too, so every day the forum picks one that has gone quiet and brings it back to the home page.

It ships with four styles, and each visitor can switch between them from the header:

**Tide** (default): follow the latest replies. Every row shows who replied last and how long ago.

![Tide style in the Ice palette](docs/screenshots/en/tide.webp)

**Muse**: artwork and atmosphere. A starship outside a porthole, with room for your own character art.

![Muse style in the Rose gold palette](docs/screenshots/en/muse.webp)

**Nano**: browse pictures and videos. Two cards per row, with covers for video and photo threads.

![Nano style in the dark Nebula palette](docs/screenshots/en/nano.webp)

**Clean**: read in peace. Boards on the left, one column of titles, larger text inside threads.

![Clean style in the Teal palette](docs/screenshots/en/clean.webp)

There are five palettes (Rose gold, Ice, White, Nebula, Teal), each with a light and a dark version. You can also pick any color of your own, add custom CSS, or upload a style pack ([making one](docs/themes.en.md) takes one CSS file). The layout fits phones and desktops alike, and scales up on 2K and 4K screens, where the home page becomes three columns.

> [!NOTE]
> SunkenStar is at version 0.9.x and developed mainly in Chinese. The whole web interface, including the setup wizard and the admin panel, is available in English, and so are the install script, the command line and the server log once the language is set to `en`. The [Chinese README](README.md) is longer than this page; [`.env.example.en`](.env.example.en) lists every setting in English.

## Contents

- [Features](#features)
- [Try it in a minute](#try-it-in-a-minute)
- [Install](#install)
- [Configuration](#configuration)
- [Large forums](#large-forums)
- [Upgrades](#upgrades)
- [Backups](#backups)
- [Moving to another database or server](#moving-to-another-database-or-server)
- [Importing from Discuz, phpBB or Flarum](#importing-from-discuz-phpbb-or-flarum)
- [API, connected apps, MCP and webhooks](#api-connected-apps-mcp-and-webhooks)
- [Development](#development)
- [License](#license)

## Features

**Reading and posting**

- Numbered replies, short comments under each reply, quotes, @mentions (type @ and it suggests people from the thread, people you follow, then everyone) and emoji reactions.
- New replies appear live without a refresh, and the notification bell updates right away.
- Push notifications to phones and computers, even with the site closed, and the forum can be installed as an icon on the home screen or desktop. No app to build and nothing to configure; the site only needs https. On iPhone and iPad, add the forum to the Home Screen first (iOS 16.4 or later).
- A web address on its own line becomes a card with the page's title, description and picture. New sites have this on. Your server connects to the addresses members post, so turn it off (Images and files in the admin panel) if you hide the server's IP behind a CDN.
- A gallery page puts the pictures from every thread together on one page that looks different in each style (a star chart, a ship's viewport, planets over a night sea, or a plain album), grouped by day, large and small tiles packed edge to edge. Click a picture to see it large and keep flipping, with the post beside it; filter by board; each member's profile has a tab with just their own pictures on a timeline, which they can hide. It leaves out anonymous threads, restricted boards, spoilers and reply-to-see threads, and members can keep their own pictures out. New sites have this on; sites upgraded from an older version start with it off (Images and files in the admin panel).
- The forum remembers how far you read in each thread and takes you back there on any device.
- A visual editor by default, with a Markdown tab beside it. Switching between them loses nothing. Drafts are saved as you type and follow your account, so you can start a post on your phone and finish it on a computer.
- Polls, wagers with a virtual currency, dice rolls (`/roll 2d6+3`), random draws among replies, help threads with accepted answers and bounties, spoilers, reply-to-see blocks and anonymous boards.
- Paste a link from YouTube, Vimeo, Bilibili, TikTok and others to embed the video. The player only loads when someone clicks it.
- Site-wide search with no database extension to install. It handles Chinese text too.
- Private messages, following, blocking, bookmarks that can remind you to come back at a set time, and RSS (Atom) feeds for the site, each board and each thread.

**Keeping people around**

- Daily check-ins, 20 levels, 17 built-in badges plus your own, avatar frames, leaderboards and a topic of the day. The currency, stardust, is earned on the site and can never be cashed out. Turn on the optional shop and members can spend it on badges, redeem codes or things you hand out yourself, bump their own threads to the top (once a day per thread, twice a day per person), or color a thread title for a few days. By default it can't be bought either; if you want to sell it, turn on top-up codes: generate a batch, sell them wherever you like, and members enter a code in their wallet. The forum takes no payments, and wagers stop while top-ups are on, since betting with bought currency is gambling in many places.
- Optional premium membership, off by default. Give it any name you like. Members get it for stardust in the shop or from you directly, for as many days as you set, and it ends by itself with a reminder three days before. Premium boards show their titles to everyone, but posts and pictures open only for premium members: every picture is checked each time it's opened, so passing its address around doesn't work (pictures kept on an external image host are the exception).

**Running it**

- A one-page setup wizard in the browser, and an admin panel with a search box for settings.
- Moderators for the whole site or for single boards, a report queue, splitting threads, slow mode and timed locks for heated threads, optional auto-hiding of posts several people have reported, pre-moderation, word filters, posting hours, IP bans, a recycle bin to restore deleted posts, and permanent deletion for the ones that must not be kept.
- A searchable log of what moderators did and which settings were changed, from what to what. Passwords and keys are only marked as replaced, and only admins see the settings part.
- Send a notification to everyone, premium members, moderators, recent visitors or certain people. See how many have read it, and recall it from those who haven't.
- An optional welcome message, off by default: newcomers get a private message from you when they sign up or verify their email, and replies land in your inbox.
- Delete a board by moving its threads to another one. Thread addresses stay the same and the old board address redirects.
- Optional cleanup of images nobody uses, off by default. Unused uploads wait 7 days, are set aside for 30 more, and only then are deleted.
- Per-board rules for who can read, start threads and reply.
- An optional AI spam check with OpenAI, Claude, DeepSeek, any OpenAI-compatible API or a local Ollama. It hides suspicious posts for a moderator to decide on and never deletes anything.
- An optional image check with OpenAI (free), Tencent Cloud or Alibaba Cloud. It looks for sexual content in new images and avatars. When it isn't sure, only the image is blurred and the post stays; nothing is deleted until a moderator decides.
- Built-in statistics that store counts only, without cookies or outside services.
- Members can change their username (once every 90 days by default; you can change how often or turn it off). The old name stays reserved for them, and old links and mentions still work.
- Members can download their data or delete their account. Default privacy policy and terms pages are included.

**Signing in**

- Passwords (argon2id), passkeys, two-step verification, email sign-in links, and GitHub, Google, Discord, QQ and WeChat accounts.
- Single sign-on with your company's or school's own accounts over OpenID Connect: Keycloak, Authentik, Casdoor, Zitadel, Microsoft Entra ID and others. Enter the address, ID and secret in the admin panel, and the connection is checked before it's saved. You can let these people in while sign-ups are closed to everyone else.
- SMS sign-in works with mainland China phone numbers only.
- A built-in image captcha, or Cloudflare Turnstile if you prefer.
- Open, invite-only or closed registration.

**Images and files**

- Uploads are stripped of location data, rotated and resized, then kept on disk, in S3-compatible storage (R2, S3, B2, MinIO) or on an image host.
- File attachments (ZIP, PDF and so on) are off by default.

**Languages**: English, Simplified Chinese and Traditional Chinese, chosen from the browser language.

![The admin panel](docs/screenshots/en/admin.webp)

## Try it in a minute

With Docker, using SQLite and a volume named `sunkenstar-data`:

```bash
docker run -d --name sunkenstar --restart unless-stopped -e SUNKENSTAR_LANG=en -p 127.0.0.1:8080:8080 -v sunkenstar-data:/data ghcr.io/saladinxp/sunkenstar
```

Open http://127.0.0.1:8080 and fill in the setup wizard. It asks for a setup code, which is in the log:

```bash
docker logs sunkenstar
```

The link in the box opens the wizard with the code already filled in. From another computer, replace `127.0.0.1` with the server's IP or domain:

```text
================================================================
  SunkenStar is not set up yet. Open this address in a browser to set it up:

    http://127.0.0.1:8080/setup?code=XXXX-XXXX-XXXX

  From another computer, replace 127.0.0.1 with the server's IP address or domain.
  Setup code: XXXX-XXXX-XXXX (also in /data/setup-code.txt)
================================================================
```

To look around with sample content instead, skip the wizard, write the English demo data and restart. Every demo account uses the password `demo-password`; `demo1@example.com` is the admin.

```bash
docker exec sunkenstar sunkenstar seed --lang en
```

```bash
docker restart sunkenstar
```

Don't put a forum with demo accounts on the public internet.

## Install

The forum listens on port 8080 and leaves HTTPS to a reverse proxy. Images and packages are built for x86_64 and arm64 Linux.

### Docker Compose with PostgreSQL

Put [`docker-compose.yml`](docker-compose.yml) in a directory on your server. The defaults work, but the time zone is `Asia/Shanghai` and the language is Chinese, so create a `.env` file beside it with your own:

```bash
printf 'SUNKENSTAR_LANG=en\nSUNKENSTAR_TIMEZONE=America/New_York\n' > .env
```

```bash
docker compose up -d
```

Point your domain at `127.0.0.1:8080` with [Caddy](deploy/Caddyfile.example) or [Nginx](deploy/nginx.conf.example), open the site, and get the setup code with:

```bash
docker compose logs sunkenstar
```

The database has no public port, so the default password is fine. If you want to change it, set `POSTGRES_PASSWORD` in `.env` **before** the first start; changing it later locks the forum out of its database.

### A plain VPS with systemd

Point your domain at the server, open ports 80 and 443, then run:

```bash
curl -fsSL https://github.com/saladinxp/sunkenstar/releases/latest/download/install.sh | sh -s -- --lang en
```

The script downloads the package for your CPU, verifies its checksum and asks two questions:

1. **The forum's domain.** Type something like `forum.example.com`, or press Enter if you don't have one yet.
2. **Whether to install [Caddy](https://caddyserver.com/) too.** Press Enter for yes. It forwards your domain to the forum and takes care of HTTPS certificates. This needs Ubuntu 24.04, Debian 12 or newer, and is skipped when ports 80 or 443 are already in use.

It then starts the forum as a service and prints a link with the setup code in it. To answer the domain question up front, pass it as an option:

```bash
curl -fsSL https://github.com/saladinxp/sunkenstar/releases/latest/download/install.sh | sh -s -- --lang en --domain forum.example.com
```

Add `--port 8090` if port 8080 is taken. The program is in `/opt/sunkenstar`, its configuration in `/etc/sunkenstar/sunkenstar.env` and its data in `/var/lib/sunkenstar`.

### Panels: Coolify, Dokploy, Easypanel, aaPanel, 1Panel

Use the image `ghcr.io/saladinxp/sunkenstar` with a volume on `/data`, or paste [`docker-compose.yml`](docker-compose.yml) if your panel takes compose files. For the panel's own PostgreSQL, enter the connection in the setup wizard or set `SUNKENSTAR_DB_DRIVER=postgres` and `SUNKENSTAR_DB_DSN`.

### Build the image yourself

This needs at least 2 GB of memory. To use the result with Compose, put `SUNKENSTAR_IMAGE=sunkenstar` in `.env`.

```bash
docker build -t sunkenstar .
```

### Behind a reverse proxy

- Live updates use a long-lived connection. In Nginx, turn `proxy_buffering` off and keep `proxy_read_timeout` above 30 seconds, as [the example](deploy/nginx.conf.example) does. If the proxy gets this wrong the forum still works, but new replies only show after a refresh.
- Behind Cloudflare, use the "Full (strict)" SSL mode and leave Rocket Loader off. Visitor IPs are detected without extra settings.
- The forum can also run under a path such as `https://example.com/forum/`. Set `SUNKENSTAR_BASE_URL` to that address before the first start. [Details in Chinese](README.md#装在子路径下).

### The setup wizard

Until the forum has its first user, every page leads to the wizard. You enter the setup code, say how big you plan to make the site, name it, pick a language and look, and create the admin account. The site is ready as soon as you submit.

The size decides the database. A small site uses SQLite and needs nothing else. For a public site that should keep growing, use PostgreSQL on the same machine; for a very large one, give PostgreSQL its own machine or use a cloud database. The wizard shows what to install and has a button to test the connection. You can switch later.

The tabs at the top let you move an existing SunkenStar site here or restore a backup instead.

## Configuration

Most settings are in the admin panel and take effect as soon as you save. Email, sign-in providers, storage and backups are tested before they are saved.

The settings below can also come from environment variables, or from `config.env` in the data directory. Command-line flags win over environment variables, which win over `config.env`. A setting that comes from a flag or an environment variable is read-only in the admin panel.

| Variable | Default | Meaning |
|---|---|---|
| `SUNKENSTAR_ADDR` | `:8080` | Listen address |
| `SUNKENSTAR_BASE_URL` | | Public address, used for links in emails, passkeys, the sitemap and feeds |
| `SUNKENSTAR_DATA_DIR` | `./data` | Data directory |
| `SUNKENSTAR_DB_DRIVER` | `sqlite` | `sqlite` or `postgres` |
| `SUNKENSTAR_DB_DSN` | | PostgreSQL connection string |
| `SUNKENSTAR_SITE_NAME`, `SUNKENSTAR_SITE_DESC` | | Site name and description |
| `SUNKENSTAR_LANG` | `zh-CN` | Language of the log, the command line and visitors whose browser asks for neither English nor Chinese: `en`, `zh-CN` or `zh-TW`. The setup wizard sets it for you |
| `SUNKENSTAR_TIMEZONE` | the server's | Time zone that decides when a new day starts and when the nightly backup and upgrade run, such as `Europe/Berlin` |
| `SUNKENSTAR_SKIN` | `tide` | Default style: `tide`, `clean`, `nano` or `muse` |
| `SUNKENSTAR_THEME` | `ice` | Default palette: `rose`, `ice`, `white`, `nebula` or `teal` |
| `SUNKENSTAR_TRUSTED_PROXIES` | `127.0.0.1/8,::1/128` | Reverse proxies whose `X-Forwarded-For` is trusted |
| `SUNKENSTAR_LIVE_MAX` | `5000` | How many open pages get live updates at once; `0` turns them off |
| `SUNKENSTAR_DB_MAX_CONNS` | `20` | Maximum PostgreSQL connections |
| `SUNKENSTAR_UPLOAD_MAX_MB` | `10` | Largest image in MB; `0` turns uploads off |
| `SUNKENSTAR_FILE_MAX_MB` | `0` | Largest attachment in MB; `0` turns attachments off |
| `SUNKENSTAR_BACKUP_KEEP` | `7` | How many daily backups to keep; `0` turns them off |
| `SUNKENSTAR_UPDATE` | `manual` | Upgrades: `manual`, `auto`, `notify` or `off` |
| `SUNKENSTAR_UPDATE_BACKUP` | `true` | Back up the whole database before an upgrade |

[`.env.example`](.env.example) lists the rest, and `sunkenstar serve -h` shows the flags. Secrets can't be passed as flags, because flags are visible in the process list.

Email needs an SMTP server. Without one the forum works, but there is no email verification, no reset emails and no email sign-in. An admin can still create a password reset link on a member's profile. If you lock yourself out, create one with `sunkenstar reset-password NAME`.

### Running commands

Commands on this page are written as `sunkenstar …`. They must run with the same user and configuration as the forum. With Docker Compose, that is:

```bash
docker compose run --rm sunkenstar reset-password alice
```

With the systemd install:

```bash
sudo systemd-run --pty -p User=sunkenstar -p EnvironmentFile=/etc/sunkenstar/sunkenstar.env /opt/sunkenstar/sunkenstar reset-password alice
```

## Large forums

There is nothing to tune first. We tested with 3 million users, 3 million threads and 30 million posts on one 4-core, 16 GB machine that ran the forum, an untuned PostgreSQL 16 and the load generator together:

| | Result |
|---|---|
| Home page, boards and ordinary threads, signed in | 6–9 ms |
| Any page of a thread with 200,000 replies | 16 ms |
| Most searches | 0.05–0.15 s |
| 50 signed-in people clicking without pause | 370–450 pages per second |
| 200 people posting without pause | 264 replies per second, median wait 0.6 s |
| Forum memory with 1,000 guests reloading the home page without pause | 150–170 MB |

We also loaded 100 million posts in 6.65 million threads (41 GB) on the same kind of machine: pages still opened in under 10 ms, 3,000 people browsing kept it about half busy, and a full backup took 9 minutes with the site open.

Some pages are slower the first time after a restart: about 1 to 4 seconds for the home page and up to 6 seconds for the monthly leaderboard. The full numbers and method are in [`docs/design.md`](docs/design.md), section 8 (Chinese).

**Which database.** "System → Database" in the admin panel shows how big yours is and how long it will do, and reminds you when it's time. You can switch right there while the forum stays open.

| Posts | Database |
|---|---|
| Up to a million | SQLite is enough |
| Up to 50 million | PostgreSQL on the same machine |
| Beyond that, or when that machine can't keep up day after day | PostgreSQL on its own machine, or a cloud database |

We ran SQLite with 10 million posts; reading and posting stayed fast, but searches for rare words can time out. For a search-heavy site, use PostgreSQL earlier.

### PostgreSQL on its own machine

Keep both machines in the same data center and use their private addresses. Below, the forum is on `10.0.0.1` and the database on `10.0.0.2`. With a cloud database, create an empty database and a user that owns it, then skip to step 2.

**1. Set up PostgreSQL on the new machine.** On Ubuntu 24.04 (PostgreSQL 16; newer versions work too):

```bash
sudo apt update && sudo apt install -y postgresql
```

Create the user. It asks for a password twice; letters and digits are easiest, for example from `openssl rand -hex 16`:

```bash
sudo -u postgres createuser --pwprompt sunkenstar
```

Create an empty database, and let only the forum's machine connect:

```bash
sudo -u postgres createdb --owner sunkenstar sunkenstar
sudo -u postgres psql -c "ALTER SYSTEM SET listen_addresses = '*'"
echo "host sunkenstar sunkenstar 10.0.0.1/32 scram-sha-256" | sudo tee -a /etc/postgresql/16/main/pg_hba.conf
sudo systemctl restart postgresql
```

In your provider's firewall, open port 5432 to `10.0.0.1` only, never to the internet.

**2. Move, with the forum open.** In the admin panel, go to "System → Database", open "Want to give the database its own machine early?" (when it's time, the form is right on the page), and enter host `10.0.0.2`, port `5432`, database and user `sunkenstar`, the password from above, and encryption on. Click "Start copying" and follow [these steps](#moving-to-another-database-or-server).

With Docker Compose the database settings are in `docker-compose.yml`, which the forum can't change. The last step shows which two lines to edit; then run `docker compose up -d`.

**3. Clean up after a few days.** Until then you can go back by restoring the old address and restarting, but posts made after the move aren't in the old database. With Docker Compose, remove `depends_on`, the `db` service and `pgdata:` from `docker-compose.yml` and run `docker compose up -d --remove-orphans`. The old data stays in the volume whose name ends in `_pgdata` until you delete it.

## Upgrades

| How you run it | How to upgrade |
|---|---|
| systemd | Use the "Upgrade" page in the admin panel, or run the install command again |
| The binary on its own | Use the "Upgrade" page in the admin panel. The forum's user needs write access to the program's directory |
| Docker, Compose or a panel | Use the "Upgrade" page in the admin panel, or pull a new image: `docker compose pull && docker compose up -d` |

When you click upgrade, the forum checks for updates once more. If something newer is out within the same major version, you get the newest. If the update server can't be reached, it installs the version it already found. If the newest one is a different major version, or the one you clicked has been withdrawn, it stops and tells you why.

An upgrade from the admin panel checks the release's ed25519 signature, backs up the database, and restarts in place within a second or two. If the new version fails to start, the old one comes back by itself. Database changes are applied when the new version starts.

The backup can take as long as it needs, and the site keeps working meanwhile. On PostgreSQL, expect about 12 seconds per million posts. If you run a large forum and have backups of your own (cloud database snapshots, PostgreSQL incremental backups), you can turn off "Back up the whole database first" on the "Upgrade" page, or set `SUNKENSTAR_UPDATE_BACKUP=false`. Make sure that your backup is recent and that you can restore it.

**With Docker**, images from v0.10.0 on can be upgraded from the admin panel too. For an older image, pull a new one once first.

- The new version is stored in the data volume, and the image isn't touched. Recreating the container keeps the new version. If you pull a newer image later, the newer of the two is used.
- Start the container with a restart policy such as `--restart unless-stopped` (`docker-compose.yml` has it). Without one, a new version that exits right away can't be replaced by the old one.
- To go back to the version before the upgrade, run `docker compose run --rm sunkenstar upgrade --back`, then `docker compose restart sunkenstar`.

If you pull a new image or replace the program yourself, the forum backs up the database before changing it. On a large forum that takes a few minutes, and visitors see a page saying that the forum is upgrading. The old version can't come back by itself in this case: set `SUNKENSTAR_IMAGE` in `.env` to the previous version's image and run `docker compose up -d`.

## Backups

The forum writes a backup to `backups/` in the data directory every night at 3:00 in the site time zone and keeps the last seven. You can make, download and delete backups in the admin panel under "Backup and move".

- A backup is one `.tar.zst` file that doesn't depend on the database: one made on PostgreSQL restores into SQLite, and the other way round.
- **Nightly backups don't include uploaded images.** "Back up now" can include them.
- The files sit on the same server, so set up "Off-site copies" too. It sends every backup and all new images to S3-compatible storage. Use a private bucket, because backups contain email addresses and password hashes.

You can also run `sunkenstar backup` [from the command line](#running-commands). To restore, stop the forum, run the restore, then start it again. **This replaces everything in the current database.** With Docker Compose:

```bash
docker compose stop sunkenstar
```

```bash
docker compose run --rm sunkenstar restore /data/backups/FILE.tar.zst --force
```

```bash
docker compose start sunkenstar
```

With off-site copies set up, `restore remote:latest --force` fetches the newest one, images included. Restore into a spare SQLite file now and then to check that your backups work:

```bash
sunkenstar restore FILE.tar.zst --db-driver sqlite --db-dsn /tmp/restore-test.db
```

## Moving to another database or server

**Another database.** Use "System → Database" in the admin panel. The forum stays open:

1. Prepare an empty PostgreSQL database, enter its details and click "Start copying". Nothing starts unless it can be reached and is empty.
2. The forum copies everything, builds the search indexes, brings over what was posted meanwhile and compares every row. We tested 1.5 million posts: a little over three minutes. You can close the page, restart the forum, or stop at any time.
3. When it says you can switch, pick a quiet time and click "Switch now". Posting pauses while the last changes are copied and compared, then the forum restarts with the new database. With 1.5 million posts, posting was paused for about 10 seconds, and reading kept working.

If anything goes wrong, it stops and keeps using the old database, even if the forum can't start with the new one. Nobody has to sign in again, and the old database is never touched. If your database settings come from environment variables (Docker Compose, a systemd environment file, start options), the forum can't change them: after you click "Switch now", the page shows which two to change, and posting works again once you've changed them and restarted.

You can also switch from the command line, in either direction. Stop the forum first, then set `SUNKENSTAR_DB_DRIVER` and `SUNKENSTAR_DB_DSN` to the new database and start it again. Symbols in the password must be percent-encoded (`@` is `%40`, `/` is `%2F`, `#` is `%23`, `$` is `%24`).

```bash
sunkenstar switch-db --to "postgres://sunkenstar:PASSWORD@127.0.0.1:5432/sunkenstar?sslmode=disable"
```

**Another server.** Install SunkenStar on the new server and choose "Move from old site" in the setup wizard. On the old site, create a migration token under "Backup and move → Move to a new server", then enter the old address and the token in the wizard. Members keep their accounts and passwords. Secrets such as SMTP passwords are not copied; enter them again.

**Without downtime.** `sunkenstar sync` keeps a new server up to date with the old one until you switch. The old site is read-only for a few seconds to a few tens of seconds. [Details in Chinese](README.md#不停机换服务器).

## Importing from Discuz, phpBB or Flarum

SunkenStar reads the old forum's MySQL or MariaDB database directly and never writes to it, so the old site can stay online while you try. Discuz! X3.1–X5.0, phpBB 3.0–3.3 and Flarum 1.x are supported. Discuz needs v0.9.5 or newer: earlier versions stop with `Unknown column 'dateline'`.

Install SunkenStar but **don't go through the setup wizard**: the import needs an empty forum. Then run it with `discuz`, `phpbb` or `flarum`:

```bash
sunkenstar import phpbb --from "mysql://USER:PASSWORD@127.0.0.1:3306/DATABASE" --old-url https://forum.example.com
```

Start the forum (or restart it if it was waiting in the wizard) and sign in with your old admin account.

- **Comes along**: users, boards, threads, replies, reactions, and pinned, locked and deleted states. BBCode becomes Markdown.
- **Passwords keep working**, apart from a few unusual hash formats; those members use "Forgot password?".
- **Old links redirect** (301) to the matching thread, reply, board or profile once the old domain points to the new server.
- **Attachments stay on the old site**, so keep its attachment directory reachable.
- **Doesn't come along**: private messages, points, badges, polls and drafts. Private boards are left out unless you add `--all-boards`.

With Docker Compose, [run it in the container](#running-commands). If the old database is on the host, use the host's address on the Docker network instead of `127.0.0.1`. [All options, in Chinese](README.md#从其他论坛导入).

## API, connected apps, MCP and webhooks

- **API tokens.** Create one in the admin panel and choose what it may do: manage boards, post (replies, images, comments and reactions included), or moderate. It can't reach passwords, bans, site settings or backups. The API reference is on your own forum at `/api/v1`.
- **Connected apps.** Programs that deal with members, such as a lucky draw or a sync bot, run on their own server and talk to the forum with a key. Members can sign in to them with their forum account (standard OAuth 2.0), and the app can change stardust, give premium days (with a daily limit you set, 0 by default), give badges, send notifications or mute people, limited to what you tick. Taking stardust, sending notifications and seeing an email address also need the member's consent. Apps can also show up on the forum itself: switch it on per app and it can put a card on the front page, inside a thread (placed by the author) or on a member's profile (with their consent). The app sends text, numbers and pictures, and the forum draws the card and passes button presses on, so no foreign code runs on your pages and visitors never connect to the app's server. There is a runnable sample in [`examples/lucky-draw`](examples/lucky-draw).
- **MCP.** AI tools can connect to `/api/mcp` with the same token. For Claude Code:

  ```bash
  claude mcp add --transport http sunkenstar https://forum.example.com/api/mcp --header "Authorization: Bearer TOKEN"
  ```

- **Chat alerts and webhooks.** Send new threads, replies, comments, reactions, sign-ups, reports, posts waiting for review, edits, tips, check-ins, shop orders and more to Discord, Slack, Feishu, DingTalk or WeCom, or as signed JSON to your own program. Whatever hasn't gone out yet survives a restart or an upgrade. If the other side is down, the forum keeps trying for a day and then catches up in order. The chat formats follow each service's documentation but haven't been tried in live channels yet, so please [open an issue](https://github.com/saladinxp/sunkenstar/issues) if one doesn't arrive.

## Development

You need Go 1.26 or newer; the right toolchain is downloaded automatically.

```bash
make run
```

```bash
make test
```

After changing pages, styles or scripts, walk through a real forum in a browser as well (needs Node 20 or newer, downloads Chromium the first time):

```bash
make test-browser
```

`make seed` fills the database with demo data (in Chinese; use `sunkenstar seed --lang en` for English). Run `make generate` after changing a `*.templ` file or `internal/ent/schema`. The code layout, connected apps and webhook format are described in [`docs/develop.md`](docs/develop.md), and the design in [`docs/design.md`](docs/design.md), both in Chinese. Themes have [a guide in English](docs/themes.en.md).

Built with Go's `net/http`, Ent, templ, HTMX 2, server-sent events, goldmark and hand-written CSS.

Bug reports and questions are welcome in English or Chinese in [Issues](https://github.com/saladinxp/sunkenstar/issues).

## License

Copyright (C) 2026 The SunkenStar authors

SunkenStar is released under the [GNU General Public License, version 3](LICENSE) (GPL-3.0-only), without any warranty. In short:

- You can run a forum with it, including a commercial one.
- You can change the code for your own site without publishing your changes.
- If you give or sell the program to others, changed or not, you must provide the source and keep it under GPL-3.0.

The license text is what counts. v0.9.1 and earlier were released under AGPL-3.0. Third-party components keep their own licenses, listed in [THIRD_PARTY_NOTICES.txt](THIRD_PARTY_NOTICES.txt).
