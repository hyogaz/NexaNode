#!/usr/bin/env bash
# NexaNode — instala esta máquina Linux como máquina parceira do NexaHost.
#
# Uso (comando gerado pelo painel em Máquinas → Conectar máquina parceira):
#   curl -fsSL https://raw.githubusercontent.com/hyogaz/NexaNode/main/install.sh \
#     | sudo NEXAHOST_PANEL=https://nexahost-production.up.railway.app \
#            NEXANODE_TOKEN=<token gerado no painel> bash
#
# O token é colado só aqui, nesta máquina — nunca em chat. Ele fica em
# /etc/nexanode/nexanode.env (permissão 600, dono root).
# Limite: no máximo 5 servidores nesta máquina (imposto no painel e aqui).
set -euo pipefail

PANEL="${NEXAHOST_PANEL:-}"
TOKEN="${NEXANODE_TOKEN:-}"
REPO="${NEXANODE_REPO:-hyogaz/NexaNode}"
DRY="${NEXANODE_INSTALL_DRY_RUN:-}"

case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "Arquitetura não suportada: $(uname -m) (use amd64 ou arm64)" >&2; exit 1 ;;
esac

if [ -z "$PANEL" ] || [ -z "$TOKEN" ]; then
  echo "Faltou NEXAHOST_PANEL e/ou NEXANODE_TOKEN." >&2
  echo "No painel NexaHost: Máquinas → Conectar máquina parceira → copie o comando gerado e rode ele aqui." >&2
  exit 2
fi

echo "[nexanode] painel: $PANEL"
echo "[nexanode] arquitetura: linux/$ARCH · limite: 5 servidores nesta máquina"

if [ -n "$DRY" ]; then
  echo "[dry-run] baixaria nexanode-linux-$ARCH das releases de $REPO (ou compilaria do código local)"
  echo "[dry-run] criaria usuário 'nexanode', /opt/nexanode, /var/lib/nexanode, /etc/nexanode/nexanode.env (600)"
  echo "[dry-run] instalaria e ligaria o serviço systemd 'nexanode'"
  echo "[dry-run] nada foi alterado nesta máquina."
  exit 0
fi

if [ "$(id -u)" -ne 0 ]; then
  echo "Rode com sudo (o instalador cria usuário e serviço systemd)." >&2
  exit 1
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
BIN="$TMP/nexanode"

# 1) binário: release oficial; se não houver release ainda e houver Go +
#    código local, compila daqui mesmo.
URL="https://github.com/$REPO/releases/latest/download/nexanode-linux-$ARCH"
if curl -fsSL "$URL" -o "$BIN"; then
  echo "[nexanode] binário baixado de $URL"
elif [ -f ./go.mod ] && command -v go >/dev/null; then
  echo "[nexanode] sem release baixável; compilando do código local com Go..."
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$BIN" .
else
  echo "Não consegui baixar $URL e não há código local + Go para compilar." >&2
  echo "Confira se a release do NexaNode já foi publicada em github.com/$REPO/releases" >&2
  exit 1
fi
chmod +x "$BIN"

# 2) usuário, pastas e segredo (600)
id nexanode >/dev/null 2>&1 || useradd --system --home-dir /var/lib/nexanode --shell /usr/sbin/nologin nexanode
install -d -o nexanode -g nexanode /opt/nexanode /var/lib/nexanode
install -d -m 750 /etc/nexanode
install -m 755 "$BIN" /opt/nexanode/nexanode
umask 077
cat > /etc/nexanode/nexanode.env <<EOF
NEXAHOST_PANEL=$PANEL
NEXANODE_TOKEN=$TOKEN
NEXANODE_DATA=/var/lib/nexanode
NEXANODE_MAX_SERVERS=5
EOF
chmod 600 /etc/nexanode/nexanode.env
chown -R nexanode:nexanode /opt/nexanode /var/lib/nexanode

# 3) serviço systemd
cat > /etc/systemd/system/nexanode.service <<'EOF'
[Unit]
Description=NexaNode — máquina parceira do NexaHost (até 5 servidores)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=nexanode
Group=nexanode
EnvironmentFile=/etc/nexanode/nexanode.env
ExecStart=/opt/nexanode/nexanode
WorkingDirectory=/var/lib/nexanode
Restart=on-failure
RestartSec=5
NoNewPrivileges=true
ProtectSystem=full
ReadWritePaths=/var/lib/nexanode

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now nexanode
sleep 2
systemctl --no-pager --lines=10 status nexanode || true
echo
echo "[nexanode] pronto. Volte ao painel NexaHost → Máquinas: esta máquina deve aparecer Online (0/5 servidores)."
echo "[nexanode] logs: journalctl -u nexanode -f"
echo "[nexanode] para os jogadores entrarem de fora: endereço público nesta máquina ou túnel playit.gg (ver docs/TUNEL-PLAYIT.md)."
