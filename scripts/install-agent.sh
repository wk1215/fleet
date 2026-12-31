#!/usr/bin/env bash
# Install the fleet agent as a systemd service on a Linux host.
#
#   sudo ./scripts/install-agent.sh --bin ./bin/fleetd-linux-amd64 --user wk
#
# The agent runs as an ordinary user and can only touch --root (default: that
# user's home directory).
set -euo pipefail

BIN=""
LISTEN="0.0.0.0:7443"
ROOT=""
NAME=""
SSH_PORT="22"
RELAY_ADDR=""
RELAY_TOKEN=""
RELAY_FP=""
SERVICE_USER="${SUDO_USER:-$(id -un)}"
PREFIX="/usr/local/bin"
CONFIG="/etc/fleet/fleetd.json"
SERVICE="/etc/systemd/system/fleet-agent.service"

usage() {
  cat <<'EOF'
Usage: sudo install-agent.sh [options]

  --bin PATH       fleetd binary (default: fleetd from PATH)
  --listen ADDR    listen address (default 0.0.0.0:7443)
  --root DIR       file transfer root (default: home of the service user)
  --name NAME      display name (default: short hostname)
  --ssh-port PORT  SSH port advertised to clients (default 22)
  --relay-addr ADDR        fleet-relay address host:port (optional, for NAT traversal)
  --relay-token TOKEN      fleet-relay token
  --relay-fingerprint FP   fleet-relay certificate fingerprint
  --user USER      run the agent as this user (default: $SUDO_USER)
  --config PATH    config path (default /etc/fleet/fleetd.json)
  --prefix DIR     binary directory (default /usr/local/bin)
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
    --user) SERVICE_USER="$2"; shift 2 ;;
    --config) CONFIG="$2"; shift 2 ;;
    --prefix) PREFIX="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

if [[ $EUID -ne 0 ]]; then
  echo "请使用 sudo 运行本脚本（或使用用户级安装：见 README 的“无 sudo 安装”）" >&2
  exit 1
fi

if ! id "$SERVICE_USER" >/dev/null 2>&1; then
  echo "用户不存在: $SERVICE_USER" >&2
  exit 1
fi

if [[ -z "$BIN" ]]; then
  BIN="$(command -v fleetd || true)"
  if [[ -z "$BIN" ]]; then
    echo "未找到 fleetd，请用 --bin 指定二进制路径" >&2
    exit 1
  fi
fi
if [[ ! -f "$BIN" ]]; then
  echo "二进制不存在: $BIN" >&2
  exit 1
fi

if [[ -z "$ROOT" ]]; then
  ROOT="$(getent passwd "$SERVICE_USER" | cut -d: -f6)"
fi
if [[ -z "$ROOT" || ! -d "$ROOT" ]]; then
  echo "根目录不存在: $ROOT" >&2
  exit 1
fi
if [[ -z "$NAME" ]]; then
  NAME="$(hostname -s)"
fi

install -m 0755 "$BIN" "$PREFIX/fleetd"

CONF_DIR="$(dirname "$CONFIG")"
mkdir -p "$CONF_DIR"
chmod 755 "$CONF_DIR"

# init is idempotent: it keeps an existing token and certificates.
INIT_ARGS=(-config "$CONFIG" -listen "$LISTEN" -root "$ROOT" -name "$NAME" -ssh-port "$SSH_PORT")
if [[ -n "$RELAY_ADDR" ]]; then
  INIT_ARGS+=(-relay-addr "$RELAY_ADDR" -relay-token "$RELAY_TOKEN" -relay-fingerprint "$RELAY_FP")
fi
"$PREFIX/fleetd" init "${INIT_ARGS[@]}"

chown -R "$SERVICE_USER":"$SERVICE_USER" "$CONF_DIR"
chmod 700 "$CONF_DIR"
chmod 600 "$CONFIG" 2>/dev/null || true

cat > "$SERVICE" <<EOF
[Unit]
Description=Fleet agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=$SERVICE_USER
Group=$SERVICE_USER
ExecStart=$PREFIX/fleetd run -config $CONFIG
Restart=always
RestartSec=2
LimitNOFILE=65536
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now fleet-agent
sleep 0.5
systemctl --no-pager --lines=0 status fleet-agent || true

PORT="${LISTEN##*:}"
echo
echo "================ 服务端已安装 ================"
"$PREFIX/fleetd" show -config "$CONFIG"
echo
echo "防火墙提示:  sudo ufw allow $PORT/tcp    （云主机请在安全组放行 TCP $PORT）"
echo "查看日志:    journalctl -u fleet-agent -f"
