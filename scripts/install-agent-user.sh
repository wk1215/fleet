#!/usr/bin/env bash
# User-level agent install (no sudo): binary -> ~/.local/bin, service ->
# ~/.config/systemd/user. The agent runs as the current user and only touches
# --root (default: your home directory).
#
#   ./scripts/install-agent-user.sh --bin ./bin/fleetd-linux-amd64
#
# To keep the agent running after logout/boot, enable lingering once:
#   loginctl enable-linger "$USER"
set -euo pipefail

BIN=""
LISTEN="0.0.0.0:7443"
ROOT="${HOME}"
NAME=""
SSH_PORT="22"
RELAY_ADDR=""
RELAY_TOKEN=""
RELAY_FP=""
PREFIX="${HOME}/.local/bin"
CONFIG="${XDG_CONFIG_HOME:-$HOME/.config}/fleet/fleetd.json"
SERVICE_DIR="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
SERVICE="${SERVICE_DIR}/fleet-agent.service"

usage() {
  cat <<'EOF'
Usage: install-agent-user.sh [options]

  --bin PATH       fleetd binary (default: fleetd from PATH)
  --listen ADDR    listen address (default 0.0.0.0:7443)
  --root DIR       file transfer root (default: $HOME)
  --name NAME      display name (default: short hostname)
  --ssh-port PORT  SSH port advertised to clients (default 22)
  --relay-addr ADDR        fleet-relay address host:port (optional)
  --relay-token TOKEN      fleet-relay token
  --relay-fingerprint FP   fleet-relay certificate fingerprint
  --config PATH    config path (default ~/.config/fleet/fleetd.json)
  --prefix DIR     binary directory (default ~/.local/bin)
  -h, --help       show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --bin) BIN="$2"; shift 2 ;;
    --listen) LISTEN="$2"; shift 2 ;;
    --root) ROOT="$2"; shift 2 ;;
    --name) NAME="$2"; shift 2 ;;
    --ssh-port) SSH_PORT="$2"; shift 2 ;;
    --relay-addr) RELAY_ADDR="$2"; shift 2 ;;
    --relay-token) RELAY_TOKEN="$2"; shift 2 ;;
    --relay-fingerprint) RELAY_FP="$2"; shift 2 ;;
    --config) CONFIG="$2"; shift 2 ;;
    --prefix) PREFIX="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

if [[ -z "$BIN" ]]; then
  BIN="$(command -v fleetd || true)"
  if [[ -z "$BIN" ]]; then
    echo "未找到 fleetd，请用 --bin 指定二进制路径" >&2
    exit 1
  fi
fi
[[ -f "$BIN" ]] || { echo "二进制不存在: $BIN" >&2; exit 1; }
[[ -d "$ROOT" ]] || { echo "根目录不存在: $ROOT" >&2; exit 1; }
[[ -n "$NAME" ]] || NAME="$(hostname -s)"

mkdir -p "$PREFIX" "$(dirname "$CONFIG")" "$SERVICE_DIR"
install -m 0755 "$BIN" "$PREFIX/fleetd"
chmod 700 "$(dirname "$CONFIG")"

INIT_ARGS=(-config "$CONFIG" -listen "$LISTEN" -root "$ROOT" -name "$NAME" -ssh-port "$SSH_PORT")
if [[ -n "$RELAY_ADDR" ]]; then
  INIT_ARGS+=(-relay-addr "$RELAY_ADDR" -relay-token "$RELAY_TOKEN" -relay-fingerprint "$RELAY_FP")
fi
"$PREFIX/fleetd" init "${INIT_ARGS[@]}"

cat > "$SERVICE" <<EOF
[Unit]
Description=Fleet agent (user)
After=network-online.target

[Service]
Type=simple
ExecStart=$PREFIX/fleetd run -config $CONFIG
Restart=always
RestartSec=2
LimitNOFILE=65536
NoNewPrivileges=true

[Install]
WantedBy=default.target
EOF

if systemctl --user daemon-reload 2>/dev/null; then
  systemctl --user enable --now fleet-agent
  sleep 0.5
  systemctl --user --no-pager --lines=0 status fleet-agent || true
else
  echo "systemd 用户实例不可用；请手动运行: $PREFIX/fleetd run -config $CONFIG" >&2
fi

PORT="${LISTEN##*:}"
echo
echo "================ 服务端已安装（用户级） ================"
"$PREFIX/fleetd" show -config "$CONFIG"
echo
echo "防火墙提示:  sudo ufw allow $PORT/tcp    （云主机请在安全组放行 TCP $PORT）"
echo "开机自启:    loginctl enable-linger $USER"
echo "查看日志:    journalctl --user -u fleet-agent -f"
