# Túnel playit.gg — jogadores entrando numa máquina atrás de NAT

Se a máquina parceira está numa internet residencial (sem IP público
alcançável), o painel controla ela normalmente (conexão de saída), mas os
jogadores precisam de um túnel. O caminho gratuito é o **playit.gg**: um
agente nesta máquina conecta de saída na rede do playit e expõe um
endereço público que cai na porta local do servidor.

## Passo a passo

1. Crie sua conta gratuita em <https://playit.gg> (é a sua conta; o
   NexaHost não cria nem guarda essa credencial).
2. Instale o agente oficial nesta máquina (Linux):
   <https://playit.gg/download> — pacote para Ubuntu/Debian ou binário
   `playit-linux-amd64`/`arm64` das releases oficiais
   `playit-cloud/playit-agent`. Rode o agente uma vez e aprove o link de
   claim que ele mostra, logado na sua conta. A chave secreta do agente
   fica na máquina (ex.: `~/.config/playit_gg/playit.toml`) — nunca cole
   em chat nem no repositório.
3. No painel do playit (**Tunnels**), crie **um túnel por servidor**,
   apontando para a porta local que o NexaHost alocou (veja a porta na
   aba Rede do servidor no painel NexaHost):
   - **Minecraft Java**: túnel tipo Minecraft/TCP → `127.0.0.1:25565`
     (ou a porta alocada). Os jogadores usam o endereço que o playit
     mostrar (ex.: `algo.gl.joinmc.link`).
   - **Terraria**: túnel TCP genérico → `127.0.0.1:7777` (ou a porta
     alocada). Jogadores usam `endereço-do-túnel:porta-do-túnel`.
   - **Jogos UDP** (Minecraft Bedrock, Factorio, etc.): precisam de túnel
     **UDP** apontando para a porta UDP local. Se a sua conta/plano do
     playit não incluir túnel UDP para esse jogo, ele não entra de fora
     por aqui — nesse caso use máquina com endereço público.
4. Deixe o agente rodando junto com o NexaNode (serviço do pacote oficial
   ou `playit` no terminal). Se o agente cair, o servidor continua online
   no painel, mas ninguém entra de fora até ele voltar.

## Limites honestos

- O endereço é do playit, não seu: latência extra do túnel e regras/limites
  da conta gratuita do playit valem.
- Um túnel por porta/servidor: com até 5 servidores na máquina, são até
  5 túneis para criar na sua conta.
- Nada aqui contorna NAT do provedor de forma proibida: é o uso normal do
  playit.gg, feito para hospedar servidor de jogo em casa.

## Setup automático + endereço no painel (2026-12-28)

Dois caminhos, os dois mostram claim/endereço no painel NexaHost
(Máquinas e aba Rede do servidor, com botão copiar):

1. **Gerenciador interno**: com `NEXANODE_PLAYIT=1` (padrão no
   instalador), o próprio NexaNode baixa o agente oficial, cria
   `~/.config/playit_gg` + `XDG_RUNTIME_DIR` (sem isso o agente morre
   em container com "IPC error: Failed to bind to socket"), sobe junto
   e reporta estado/claim/endereço no heartbeat. O secret do agente
   (`playit.toml`) nunca é lido nem enviado ao painel.
2. **Script manual**: `scripts/playit-setup.sh [porta]` — idempotente,
   sem systemd, mostra o link de claim, espera a aprovação e confere
   agente + porta do jogo. O NexaNode lê `/tmp/playit.log` +
   `/tmp/playit.pid` e reflete no painel.

Sem endereço no log, o painel mostra "aguardando túnel" — nenhum
endereço é inventado. Há ainda um campo manual de endereço público
por servidor (aba Rede) como fallback editável. O túnel em si continua
sendo criado uma vez na sua conta: playit.gg → Tunnels → TCP →
`127.0.0.1:<porta do servidor>`.

## Container sem systemd / pacote apt instalado

Se a máquina tem o pacote apt do playit, o comando `playit` do PATH é um
wrapper que exige o serviço systemd (`/opt/playit/agent --systemd`) e morre
em loop no container: "IPC socket does not exist yet: /run/playit/playitd.sock".
O NexaNode (e o `scripts/playit-setup.sh`) **não usa esse wrapper**: baixa o
binário standalone oficial para a pasta de dados (`playit-agent`, validado
como ELF), cria HOME/config/runtime próprios e reinicia com backoff
exponencial (15s→300s) se cair. O link de claim aparece no painel mesmo
durante o backoff.
