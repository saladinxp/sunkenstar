#!/bin/sh
# 在纯 VPS 上把沉星（SunkenStar）装成 systemd 服务。
#
#   sudo sh deploy/install.sh ./sunkenstar
#
# 做的事：创建系统用户 sunkenstar，把程序装到 /opt/sunkenstar（并在 /usr/local/bin 放一个链接），
# 第一次安装时生成 /etc/sunkenstar/sunkenstar.env，注册并启动服务。
# 再次运行就是手动升级：换掉程序文件并重启，不会覆盖已有的配置。
#
# 程序目录属于 sunkenstar 用户，这样后台才能在线升级。不想让论坛改写自己的程序，
# 就在配置里设 SUNKENSTAR_UPDATE=notify，再执行 chown -R root: /opt/sunkenstar。
set -eu

BIN=${1:-./sunkenstar}
DIR=$(cd "$(dirname "$0")" && pwd)
ENV_FILE=/etc/sunkenstar/sunkenstar.env
APP_DIR=/opt/sunkenstar
APP=$APP_DIR/sunkenstar

if [ "$(id -u)" -ne 0 ]; then
  echo "请用 root 运行：sudo sh $0 $BIN" >&2
  exit 1
fi
if [ ! -f "$BIN" ]; then
  echo "找不到程序文件 $BIN" >&2
  exit 1
fi
if ! command -v systemctl >/dev/null 2>&1; then
  echo "这台机器没有 systemd，请改用 Docker 或面板安装" >&2
  exit 1
fi

if ! id sunkenstar >/dev/null 2>&1; then
  useradd --system --home-dir /var/lib/sunkenstar --shell /usr/sbin/nologin sunkenstar
fi

install -d -m 0755 -o sunkenstar -g sunkenstar "$APP_DIR"
install -m 0755 -o sunkenstar -g sunkenstar "$BIN" "$APP"
# 以前的版本装在 /usr/local/bin，换成指向新位置的链接，命令行里照样能用 sunkenstar
ln -sfn "$APP" /usr/local/bin/sunkenstar
install -d -m 0750 -o root -g sunkenstar /etc/sunkenstar

if [ ! -f "$ENV_FILE" ]; then
  install -m 0640 -o root -g sunkenstar "$DIR/../.env.example" "$ENV_FILE"
  sed -i \
    -e 's#^SUNKENSTAR_ADDR=.*#SUNKENSTAR_ADDR=127.0.0.1:8080#' \
    -e 's#^SUNKENSTAR_DATA_DIR=.*#SUNKENSTAR_DATA_DIR=/var/lib/sunkenstar#' \
    "$ENV_FILE"
  echo "已生成配置文件 $ENV_FILE。数据库、站名、对外网址等可以在网页安装向导里填，这个文件里的项会优先生效。"
fi

install -m 0644 "$DIR/sunkenstar.service" /etc/systemd/system/sunkenstar.service
systemctl daemon-reload
systemctl enable sunkenstar >/dev/null
systemctl restart sunkenstar

sleep 1
ADDR=$(sed -n 's/^SUNKENSTAR_ADDR=//p' "$ENV_FILE" | tail -n 1)
if SUNKENSTAR_ADDR=${ADDR:-:8080} "$APP" healthcheck >/dev/null 2>&1; then
  echo "沉星已启动：$("$APP" version)"
else
  echo "服务已启动，但健康检查还没通过，查看日志：journalctl -u sunkenstar -n 50" >&2
fi
echo "下一步：用 Nginx 或 Caddy 把域名反向代理到 127.0.0.1:8080（示例在 deploy/ 目录），然后打开网站按安装向导完成安装。"
# 还没装好时，安装码在数据目录的 setup-code.txt 里，装好以后这个文件会被删掉
DATA=$(sed -n 's/^SUNKENSTAR_DATA_DIR=//p' "$ENV_FILE" | tail -n 1)
CODE_FILE=${DATA:-/var/lib/sunkenstar}/setup-code.txt
if [ -f "$CODE_FILE" ]; then
  echo "安装码：$(cat "$CODE_FILE")（也可以用 journalctl -u sunkenstar 查看）"
fi
