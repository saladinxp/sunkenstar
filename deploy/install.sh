#!/bin/sh
# 在纯 VPS 上把沉星（SunkenStar）装成 systemd 服务。程序自己就会装，这个脚本只是给照老办法装的人留着：
#
#   sudo sh deploy/install.sh ./sunkenstar      等于      sudo ./sunkenstar install
#
# 后面还能带 install 的参数，比如 --domain forum.example.com。
set -eu

BIN=${1:-./sunkenstar}
[ $# -gt 0 ] && shift
if [ ! -f "$BIN" ]; then
  echo "找不到程序文件 $BIN" >&2
  exit 1
fi
case $BIN in */*) ;; *) BIN=./$BIN ;; esac
chmod +x "$BIN"
exec "$BIN" install "$@"
