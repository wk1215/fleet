#!/usr/bin/env bash
# Install the fleet client binary into ~/.local/bin (no sudo needed).
#
#   ./scripts/install-client.sh --bin ./bin/fleet-linux-amd64
set -euo pipefail

BIN=""
PREFIX="${HOME}/.local/bin"

usage() {
  cat <<'EOF'
Usage: install-client.sh [options]

  --bin PATH     fleet binary (default: auto-detect bin/fleet-<os>-<arch>)
  --prefix DIR   install directory (default ~/.local/bin)
  -h, --help     show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --bin) BIN="$2"; shift 2 ;;
    --prefix) PREFIX="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "不支持的架构: $(uname -m)" >&2; exit 1 ;;
esac

if [[ -z "$BIN" ]]; then
  HERE="$(cd "$(dirname "$0")" && pwd)"
  BIN="$HERE/../bin/fleet-${OS}-${ARCH}"
fi
if [[ ! -f "$BIN" ]]; then
  echo "二进制不存在: $BIN（先运行 make dist，或用 --bin 指定）" >&2
  exit 1
fi

mkdir -p "$PREFIX"
install -m 0755 "$BIN" "$PREFIX/fleet"
mkdir -p "${XDG_CONFIG_HOME:-$HOME/.config}/fleet"
chmod 700 "${XDG_CONFIG_HOME:-$HOME/.config}/fleet"

echo "已安装: $PREFIX/fleet"
case ":$PATH:" in
  *":$PREFIX:"*) ;;
  *) echo "提示: $PREFIX 不在 PATH 中，请加入 shell 配置" ;;
esac
echo
echo "下一步:"
echo "  fleet                       # 打开 TUI，按 a 添加主机"
echo "  fleet add --name home --addr <IP>:7443 --token <token> --user <ssh-user>"
