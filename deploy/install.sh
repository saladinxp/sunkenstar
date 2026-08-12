#!/bin/sh
# 在纯 VPS 上把沉星（SunkenStar）装成 systemd 服务。
#
#   sudo sh deploy/install.sh ./sunkenstar
#
# 做的事：创建系统用户 sunkenstar，把程序复制到 /usr/local/bin，
# 第一次安装时生成 /etc/sunkenstar/sunkenstar.env，注册并启动服务。
# 再次运行就是升级：换掉程序文件并重启，不会覆盖已有的配置。
set -eu

BIN=${1:-./sunkenstar}
DIR=$(cd "$(dirname "$0")" && pwd)
ENV_FILE=/etc/sunkenstar/sunkenstar.env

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

install -m 0755 "$BIN" /usr/local/bin/sunkenstar
install -d -m 0750 -o root -g sunkenstar /etc/sunkenstar

if [ ! -f "$ENV_FILE" ]; then
  install -m 0640 -o root -g sunkenstar "$DIR/../.env.example" "$ENV_FILE"
  sed -i \
    -e 's#^SUNKENSTAR_ADDR=.*#SUNKENSTAR_ADDR=127.0.0.1:8080#' \
    -e 's#^SUNKENSTAR_DATA_DIR=.*#SUNKENSTAR_DATA_DIR=/var/lib/sunkenstar#' \
    "$ENV_FILE"
  echo "已生成配置文件 $ENV_FILE，记得填 SUNKENSTAR_BASE_URL。"
fi

install -m 0644 "$DIR/sunkenstar.service" /etc/systemd/system/sunkenstar.service
systemctl daemon-reload
systemctl enable sunkenstar >/dev/null
systemctl restart sunkenstar

sleep 1
ADDR=$(sed -n 's/^SUNKENSTAR_ADDR=//p' "$ENV_FILE" | tail -n 1)
if SUNKENSTAR_ADDR=${ADDR:-:8080} /usr/local/bin/sunkenstar healthcheck >/dev/null 2>&1; then
  echo "沉星已启动：$(/usr/local/bin/sunkenstar version)"
else
  echo "服务已启动，但健康检查还没通过，查看日志：journalctl -u sunkenstar -n 50" >&2
fi
echo "下一步：用 Nginx 或 Caddy 把域名反向代理到 127.0.0.1:8080（示例在 deploy/ 目录），打开网站注册的第一个用户就是管理员。"
