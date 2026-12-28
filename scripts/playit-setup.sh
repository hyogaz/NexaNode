#!/usr/bin/env bash
# NexaHost — setup do túnel playit.gg numa máquina parceira (container ou
# VPS, COM ou SEM systemd). Idempotente: rodar de novo não duplica agente.
#
# Uso:  bash playit-setup.sh [porta_local_do_jogo]   (padrão 25565)
#       PLAYIT_BIN=/caminho/fake bash playit-setup.sh   (testes)
#
# O que faz: cria as pastas que faltavam no container (~/.config/playit_gg
# e XDG_RUNTIME_DIR — sem elas o agente 2.1.1 morre com "IPC error:
# Failed to bind to socket"), baixa o binário oficial, sobe em background
# com pidfile/log em /tmp, mostra o link de claim, espera a aprovação,
# confere agente vivo + porta do jogo e imprime os próximos passos.
# O secret do agente fica só na máquina (~/.config/playit_gg/playit.toml)
# e nunca é impresso. O NexaNode lê /tmp/playit.log + /tmp/playit.pid e
# mostra claim/endereço no painel NexaHost.
set -u

PORT="${1:-25565}"
BIN_DIR="$HOME/.local/bin"
BIN="${PLAYIT_BIN:-$BIN_DIR/playit-agent}"
LOG="${PLAYIT_LOG:-/tmp/playit.log}"
PIDFILE="${PLAYIT_PIDFILE:-/tmp/playit.pid}"
RUNTIME_DIR="${PLAYIT_RUNTIME_DIR:-/tmp/playit-runtime}"
WAIT_CLAIM="${PLAYIT_WAIT_CLAIM:-180}"

echo "== NexaHost · setup playit.gg (porta local $PORT) =="

# 1) pastas que o agente precisa (a causa da morte no container)
mkdir -p "$BIN_DIR" "$HOME/.config/playit_gg" "$HOME/.cache" "$RUNTIME_DIR"
mkdir -p /run/playit 2>/dev/null || true
chmod 700 "$RUNTIME_DIR" 2>/dev/null || true
export XDG_RUNTIME_DIR="$RUNTIME_DIR"
export XDG_CONFIG_HOME="${XDG_CONFIG_HOME:-$HOME/.config}"

# 2) binário oficial STANDALONE próprio. NUNCA o playit do PATH/pacote
# apt (/opt/playit/agent --systemd): ele exige systemd e morre em loop
# no container ("IPC socket does not exist yet: /run/playit/playitd.sock").
# Se o arquivo parado aqui for script/wrapper (não-ELF), baixa de novo.
if [ -z "${PLAYIT_BIN:-}" ] && [ -x "$BIN" ] && [ "$(head -c 4 "$BIN" 2>/dev/null | od -An -tx1 | tr -d ' \n')" != "7f454c46" ]; then
  echo "binário parado em $BIN não é standalone (wrapper?) — baixando o oficial"
  mv -f "$BIN" "$BIN.wrapper-bak" 2>/dev/null || rm -f "$BIN"
fi
if [ ! -x "$BIN" ]; then
  case "$(uname -m)" in
    x86_64)        ASSET="playit-linux-amd64" ;;
    aarch64|arm64) ASSET="playit-linux-aarch64" ;;
    *) echo "ERRO: arquitetura $(uname -m) sem binário oficial do playit."; exit 1 ;;
  esac
  echo "baixando agente oficial ($ASSET)…"
  if ! curl -fsSL "https://github.com/playit-cloud/playit-agent/releases/latest/download/$ASSET" -o "$BIN.tmp"; then
    if [ "$ASSET" = "playit-linux-aarch64" ]; then
      curl -fsSL "https://github.com/playit-cloud/playit-agent/releases/latest/download/playit-linux-arm64" -o "$BIN.tmp" || { echo "ERRO: download do playit falhou."; exit 1; }
    else
      echo "ERRO: download do playit falhou."; exit 1
    fi
  fi
  chmod +x "$BIN.tmp" && mv "$BIN.tmp" "$BIN"
fi

# 3) idempotente: agente já vivo pelo pidfile = não sobe outro
if [ -f "$PIDFILE" ] && kill -0 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null; then
  echo "agente já rodando (PID $(cat "$PIDFILE")) — reaproveitando, sem duplicar."
else
  # mata resíduo (inclusive wrapper apt --systemd) e sobe limpo
  pkill -f '/opt/playit/agent' 2>/dev/null || true
  pkill -x playit 2>/dev/null || true
  pkill -x playit-agent 2>/dev/null || true
  sleep 1
  : > "$LOG"
  nohup "$BIN" > "$LOG" 2>&1 &
  echo $! > "$PIDFILE"
  echo "agente subiu (PID $(cat "$PIDFILE")), log em $LOG"
fi

# 4) espera o link de claim (ou endereço, se já resgatado antes)
claim_url() { grep -Eo 'https://playit\.gg/claim/[A-Za-z0-9-]+' "$LOG" 2>/dev/null | tail -1; }
tunnel_addr() { grep -Eoi '[a-z0-9][a-z0-9-]*(\.[a-z0-9-]+)*\.(ply\.gg|joinmc\.link)(:[0-9]{2,5})?' "$LOG" 2>/dev/null | tail -1; }
CLAIM=""; ADDR=""
for _ in $(seq 1 30); do
  CLAIM="$(claim_url)"; ADDR="$(tunnel_addr)"
  [ -n "$CLAIM" ] || [ -n "$ADDR" ] && break
  kill -0 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null || break
  sleep 2
done

if [ -n "$CLAIM" ] && [ -z "$ADDR" ]; then
  echo ""
  echo "=============================================================="
  echo " ABRE ESTE LINK LOGADO NA SUA CONTA PLAYIT E APROVA O AGENTE:"
  echo " $CLAIM"
  echo " (o mesmo link aparece no painel NexaHost, em Máquinas)"
  echo " Esperando a aprovação por até ${WAIT_CLAIM}s…"
  echo "=============================================================="
  waited=0
  while [ "$waited" -lt "$WAIT_CLAIM" ]; do
    ADDR="$(tunnel_addr)"
    [ -n "$ADDR" ] && break
    grep -qiE 'claimed|connected|agent.*ready' "$LOG" 2>/dev/null && break
    kill -0 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null || break
    sleep 3; waited=$((waited + 3))
  done
  ADDR="$(tunnel_addr)"
fi

# 5) estado final honesto
echo ""
echo "== estado =="
if kill -0 "$(cat "$PIDFILE" 2>/dev/null)" 2>/dev/null; then
  echo "playit: RODANDO (PID $(cat "$PIDFILE"))"
else
  echo "playit: MORREU — últimas linhas do log:"
  tail -n 15 "$LOG" 2>/dev/null
  exit 1
fi
if (echo > "/dev/tcp/127.0.0.1/$PORT") 2>/dev/null; then
  echo "jogo em 127.0.0.1:$PORT: ESCUTANDO"
else
  echo "jogo em 127.0.0.1:$PORT: NÃO escutando (liga/reinicia o servidor pelo painel NexaHost)"
fi
if [ -n "$ADDR" ]; then
  echo "endereço público do túnel: $ADDR"
  echo "→ é esse endereço (com a porta, se tiver) que os jogadores usam."
else
  echo "endereço público: aguardando túnel (nenhum endereço inventado)"
  echo ""
  echo "PRÓXIMO PASSO (uma vez só, na sua conta):"
  echo "  playit.gg → Tunnels → Create Tunnel → TCP → destino 127.0.0.1:$PORT"
  echo "  O endereço que aparecer lá entra sozinho no painel NexaHost"
  echo "  (Máquinas e aba Rede do servidor), com botão de copiar."
fi
echo ""
echo "logs: tail -f $LOG · parar: kill \$(cat $PIDFILE)"
echo "sem systemd o agente não volta sozinho se a máquina reiniciar:"
echo "rode este setup de novo (ou ligue NEXANODE_PLAYIT=1 no NexaNode)."
