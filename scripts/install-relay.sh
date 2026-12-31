#!/usr/bin/env bash
# Install fleet-relay as a systemd service on a public VPS (Linux).
#
#   sudo ./scripts/install-relay.sh --bin ./bin/fleet-relay-linux-amd64
#
# The relay only forwards bytes; agent TLS and SSH stay end-to-end. Open the
# listen port (default TCP 7443) in the VPS firewall / cloud security group.
set -euo pipefail

BIN=""
LISTEN="0.0.0.0:7443"
PREFIX="/usr/local/bin"
CONFIG="/etc/fleet-relay/relay.json"
SERVICE="/etc/systemd/system/fleet-relay.service"

usage() {
  cat <<'EOF'
Usage: sudo install-relay.sh [options]

  --bin PATH       fleet-relay binary (default: fleet-relay from PATH)
  --listen ADDR    listen address (default 0.0.0.0:7443)
  --config PATH    config path (default /etc/fleet-relay/relay.json)
  --prefix DIR     binary directory (default /usr/local/bin)
  -h, --help       show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --bin) BIN="$2"; shift 2 ;;
    --listen) LISTEN="$2"; shift 2 ;;
    --config) CONFIG="$2"; shift 2 ;;
    --prefix) PREFIX="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage; exit 1 ;;
  esac
done

if [[ $EUID -ne 0 ]]; then
  echo "请使用 sudo 运行本脚本" >&2
  exit 1
fi

if [[ -z "$BIN" ]]; then
  BIN="$(command -v fleet-relay || true)"
  if [[ -z "$BIN" ]]; then
    echo "未找到 fleet-relay，请用 --bin 指定二进制路径" >&2
    exit 1
  fi
fi
[[ -f "$BIN" ]] || { echo "二进制不存在: $BIN" >&2; exit 1; }

install -m 0755 "$BIN" "$PREFIX/fleet-relay"
CONF_DIR="$(dirname "$CONFIG")"
mkdir -p "$CONF_DIR"
chmod 700 "$CONF_DIR"

# init is idempotent: it keeps an existing token and certificate.
"$PREFIX/fleet-relay" init -config "$CONFIG" -listen "$LISTEN"

cat > "$SERVICE" <<EOF
[Unit]
Description=Fleet relay (NAT traversal for fleet agents/clients)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$PREFIX/fleet-relay run -config $CONFIG
Restart=always
RestartSec=2
LimitNOFILE=65536
NoNewPrivileges=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now fleet-relay
sleep 0.5
systemctl --no-pager --lines=0 status fleet-relay || true

PORT="${LISTEN##*:}"
echo
echo "================ relay 已安装 ================"
"$PREFIX/fleet-relay" show -config "$CONFIG"
echo
echo "防火墙提示:  sudo ufw allow $PORT/tcp    （云主机请在安全组放行 TCP $PORT）"
echo "查看日志:    journalctl -u fleet-relay -f"
