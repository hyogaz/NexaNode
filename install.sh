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

# Token de verdade é longo (nexanode_ + 48 hex). Placeholder de exemplo,
# texto entre < > ou token curto demais = comando copiado sem gerar o token.
case "$TOKEN" in
  SEU_TOKEN_AQUI|seu_token_aqui|"<"*">"|*"<token"*|token|TOKEN|exemplo|placeholder)
    echo "ERRO: NEXANODE_TOKEN está com valor de exemplo ('$TOKEN'), não é um token de verdade." >&2
    echo "Gere o token no painel NexaHost → Máquinas → Conectar máquina parceira," >&2
    echo "copie o comando completo que o painel montar (token já preenchido) e rode ele aqui." >&2
    exit 2 ;;
esac
if [ "${#TOKEN}" -lt 20 ]; then
  echo "ERRO: NEXANODE_TOKEN curto demais (${#TOKEN} caracteres) — não parece um token gerado pelo painel." >&2
  echo "Gere o token no painel NexaHost → Máquinas → Conectar máquina parceira e copie o comando gerado." >&2
  exit 2
fi

# systemd de verdade? /run/systemd/system só existe quando o systemd é o
# init da máquina; em container ele não existe e systemctl só cospe erro.
# NEXANODE_FORCE_NO_SYSTEMD=1 força o caminho direto (teste/container).
has_systemd() {
  [ -n "${NEXANODE_FORCE_NO_SYSTEMD:-}" ] && return 1
  [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1
}

echo "[nexanode] painel: $PANEL"
echo "[nexanode] arquitetura: linux/$ARCH · limite: 5 servidores nesta máquina"

if [ -n "$DRY" ]; then
  echo "[dry-run] baixaria nexanode-linux-$ARCH das releases de $REPO (ou compilaria do código local)"
  echo "[dry-run] criaria usuário 'nexanode', /opt/nexanode, /var/lib/nexanode, /etc/nexanode/nexanode.env (600)"
  if has_systemd; then
    echo "[dry-run] instalaria e ligaria o serviço systemd 'nexanode' (verificando is-active)"
  else
    echo "[dry-run] SEM systemd aqui: subiria o binário direto em background, log em /var/log/nexanode.log, pidfile em /var/lib/nexanode/nexanode.pid"
  fi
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
NEXANODE_PLAYIT=${NEXANODE_PLAYIT:-1}
EOF
chmod 600 /etc/nexanode/nexanode.env
chown -R nexanode:nexanode /opt/nexanode /var/lib/nexanode

# 3) subir o serviço — systemd se houver de verdade; senão direto.
if ! has_systemd; then
  echo "[nexanode] systemd NÃO está rodando nesta máquina (container?) — subindo direto em background."
  LOG=/var/log/nexanode.log
  touch "$LOG" 2>/dev/null || LOG=/var/lib/nexanode/nexanode.log
  touch "$LOG"
  chown nexanode:nexanode "$LOG"
  PIDFILE=/var/lib/nexanode/nexanode.pid
  # reinstalação: derruba a instância anterior antes de subir a nova
  if [ -f "$PIDFILE" ]; then
    OLD="$(cat "$PIDFILE" 2>/dev/null || true)"
    if [ -n "$OLD" ] && kill -0 "$OLD" 2>/dev/null; then
      echo "[nexanode] parando instância anterior (PID $OLD)..."
      kill "$OLD" 2>/dev/null || true
      sleep 1
    fi
  fi
  # env precisa ser lido por quem roda o processo (usuário nexanode):
  # dono do arquivo E travessia da pasta /etc/nexanode (750 root:nexanode)
  chgrp nexanode /etc/nexanode
  chmod 750 /etc/nexanode
  chown nexanode:nexanode /etc/nexanode/nexanode.env
  chmod 600 /etc/nexanode/nexanode.env
  if command -v setpriv >/dev/null 2>&1; then
    # setpriv troca de usuário sem processo intermediário: o PID guardado
    # é o do próprio binário (kill do pidfile para o NexaNode de verdade)
    setsid setpriv --reuid=nexanode --regid=nexanode --clear-groups bash -c \
      'unset NEXAHOST_PANEL NEXANODE_TOKEN; set -a; . /etc/nexanode/nexanode.env; cd /var/lib/nexanode; exec /opt/nexanode/nexanode' \
      >>"$LOG" 2>&1 </dev/null &
  else
    setsid bash -c \
      'unset NEXAHOST_PANEL NEXANODE_TOKEN; set -a; . /etc/nexanode/nexanode.env; cd /var/lib/nexanode; exec /opt/nexanode/nexanode' \
      >>"$LOG" 2>&1 </dev/null &
  fi
  PID=$!
  echo "$PID" > "$PIDFILE"
  chown nexanode:nexanode "$PIDFILE" 2>/dev/null || true
  sleep 2
  if ! kill -0 "$PID" 2>/dev/null; then
    echo "ERRO: o NexaNode morreu logo após subir. Últimas linhas de $LOG:" >&2
    tail -n 20 "$LOG" >&2 || true
    rm -f "$PIDFILE"
    exit 1
  fi
  echo
  echo "[nexanode] pronto — processo vivo (PID $PID, sem systemd)."
  echo "[nexanode] Volte ao painel NexaHost → Máquinas: esta máquina deve aparecer Online (0/5 servidores)."
  echo "[nexanode] logs: tail -f $LOG"
  echo "[nexanode] parar: kill \$(cat $PIDFILE)"
  echo "[nexanode] aviso: sem systemd ele NÃO volta sozinho se a máquina/container reiniciar — rode este instalador de novo."
  echo "[nexanode] para os jogadores entrarem de fora: endereço público nesta máquina ou túnel playit.gg (ver docs/TUNEL-PLAYIT.md)."
  exit 0
fi

# 3b) serviço systemd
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
if ! systemctl is-active --quiet nexanode; then
  echo "ERRO: o serviço nexanode não subiu. Últimas linhas do journal:" >&2
  journalctl -u nexanode -n 20 --no-pager >&2 || true
  exit 1
fi
systemctl --no-pager --lines=10 status nexanode || true
echo
echo "[nexanode] pronto — serviço systemd ativo. Volte ao painel NexaHost → Máquinas: esta máquina deve aparecer Online (0/5 servidores)."
echo "[nexanode] logs: journalctl -u nexanode -f"
echo "[nexanode] para os jogadores entrarem de fora: endereço público nesta máquina ou túnel playit.gg (ver docs/TUNEL-PLAYIT.md)."
