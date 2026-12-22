#!/bin/sh
# 下载最新的沉星（SunkenStar），装成 systemd 服务。在服务器上运行：
#
#   curl -fsSL https://github.com/saladinxp/sunkenstar/releases/latest/download/install.sh | sh
#
# 它挑好架构、下载安装包、核对校验值，再运行 sunkenstar install（会问域名、要不要顺便装 Caddy）。
# 装过的再运行一次就是升级，配置和数据不动。后面能带 install 的参数：
#
#   curl -fsSL …/install.sh | sh -s -- --domain forum.example.com
#
# In English:
#
#   curl -fsSL …/install.sh | sh -s -- --lang en
#
# --lang 也是论坛的默认语言。不写就是中文；装过的跟着论坛现在的语言。
#
# 环境变量：
#   SUNKENSTAR_VERSION=v0.9.0      装指定的版本，不写就是最新的
#   SUNKENSTAR_RELEASES=https://…  从别处下载，目录结构要和 GitHub 的 releases 一样（服务器连不上 GitHub 时用）
set -eu

# say 中文 英文：按 lang 说其中一句。
lang=
say() {
  if [ "$lang" = en ]; then echo "$2"; else echo "$1"; fi
}

die() {
  say "$@" >&2
  exit 1
}

# pick_lang 参数…：先看 --lang，再看环境变量，最后看装好的论坛用的是哪种。
pick_lang() {
  while [ $# -gt 0 ]; do
    case $1 in
      --lang=* | -lang=*) lang=${1#*=} ;;
      --lang | -lang) lang=${2:-} ;;
    esac
    shift
  done
  [ -n "$lang" ] || lang=${SUNKENSTAR_LANG:-}
  for f in /etc/sunkenstar/sunkenstar.env /var/lib/sunkenstar/config.env; do
    if [ -z "$lang" ] && [ -r "$f" ]; then
      lang=$(sed -n 's/^SUNKENSTAR_LANG=//p' "$f" | tr -d "\"' " | tail -n 1)
    fi
  done
}

# fetch 地址 文件
fetch() {
  if command -v curl >/dev/null 2>&1; then
    curl -fL --retry 3 --connect-timeout 20 -sS -o "$2" "$1"
  elif command -v wget >/dev/null 2>&1; then
    wget -q --tries=3 --timeout=60 -O "$2" "$1"
  else
    die "没有 curl 也没有 wget，先装一个：apt install curl" "Neither curl nor wget is installed. Install one first: apt install curl"
  fi || die "下载失败：$1
连不上 GitHub 的话，在别的机器上下载安装包再传上来，解压后运行 ./sunkenstar install" "Download failed: $1
If this server can't reach GitHub, download the package on another machine, copy it here, unpack it and run ./sunkenstar install"
}

# 整个脚本包在函数里：下载到一半断了，就什么都不会执行。
main() {
  pick_lang "$@"
  [ "$(uname -s)" = Linux ] || die "只能装在 Linux 上" "This only installs on Linux"
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) die "没有给 $(uname -m) 编译的版本，只有 x86_64 和 arm64" "There is no build for $(uname -m), only for x86_64 and arm64" ;;
  esac
  command -v systemctl >/dev/null 2>&1 || die "这台机器没有 systemd，请改用 Docker 或面板安装" "This machine doesn't have systemd. Use Docker or a hosting panel instead"
  sudo=
  if [ "$(id -u)" != 0 ]; then
    command -v sudo >/dev/null 2>&1 || die "要用 root 运行" "Run this as root"
    sudo=sudo
  fi

  releases=${SUNKENSTAR_RELEASES:-https://github.com/saladinxp/sunkenstar/releases}
  releases=${releases%/}
  want=${SUNKENSTAR_VERSION:-}
  if [ -n "$want" ]; then
    want=v${want#v}
    list=$releases/download/$want/checksums.txt
  else
    list=$releases/latest/download/checksums.txt
  fi

  dir=$(mktemp -d)
  trap 'rm -rf -- "$dir"' EXIT
  trap 'exit 130' INT TERM
  fetch "$list" "$dir/checksums.txt"
  # 每行是"校验值  文件名"，文件名里有版本号：sunkenstar_0.9.0_linux_amd64.tar.gz
  line=$(grep -E "^[0-9a-f]{64}  sunkenstar_[0-9A-Za-z.+-]+_linux_$arch\.tar\.gz\$" "$dir/checksums.txt" | head -n 1) || true
  [ -n "$line" ] || die "这个版本里没有 linux_$arch 的安装包" "This release has no package for linux_$arch"
  file=${line##* }
  version=${file#sunkenstar_}
  version=v${version%_linux_*}
  if [ -z "$lang" ] && [ ! -e /etc/sunkenstar/sunkenstar.env ]; then
    echo "For English, stop with Ctrl+C and run this again with  | sh -s -- --lang en"
  fi
  say "下载沉星 $version（$arch）……" "Downloading SunkenStar $version ($arch)..."
  fetch "$releases/download/$version/$file" "$dir/$file"
  (cd "$dir" && printf '%s\n' "$line" | sha256sum -c - >/dev/null 2>&1) || die "安装包和校验值对不上，可能没下载完整，再运行一次试试" "The package doesn't match its checksum. The download may be incomplete; run this again"
  tar -xzf "$dir/$file" -C "$dir" sunkenstar
  "$dir/sunkenstar" version >/dev/null 2>&1 || die "程序在 $dir 里运行不了（这个目录可能不让运行程序）。换个目录再试：把命令最后的 sh 改成 TMPDIR=/root sh" "The program can't run in $dir (programs may not be allowed to run there). Try another directory: replace sh in the command with TMPDIR=/root sh"

  # sudo 不带环境变量过去，用环境变量说的语言换成参数。
  case " $* " in
    *" --lang"* | *" -lang"*) ;;
    *) [ -z "${SUNKENSTAR_LANG:-}" ] || set -- "$@" --lang "$SUNKENSTAR_LANG" ;;
  esac

  # 用 curl … | sh 运行时，标准输入是这个脚本，要从终端读回答；没有终端（写在别的脚本里）就不问。
  if (: </dev/tty) 2>/dev/null; then
    $sudo "$dir/sunkenstar" install "$@" </dev/tty
  else
    $sudo "$dir/sunkenstar" install "$@" </dev/null
  fi
}

main "$@"
