# NexaNode — máquina parceira do NexaHost

O **NexaNode** transforma um PC ou VPS Linux qualquer (amd64/arm64) numa
**máquina parceira** do [NexaHost](https://nexahost-production.up.railway.app):
o painel controla, esta máquina roda os servidores de jogo de verdade
(Minecraft, Terraria e os outros templates do NexaHost).

- Binário único em Go, sem dependências.
- Conexão **de saída** para o painel: funciona atrás de NAT, sem abrir
  porta de entrada para o painel.
- **Limite de 5 servidores por máquina**, imposto no painel e no próprio
  NexaNode: o 6º é recusado com erro claro em pt-BR. Precisa de mais?
  Conecte outra máquina parceira.
- Console, arquivos, backups, métricas e fila de RAM pelo painel.
- **Terraria**: tamanho do mundo escolhido no painel (pequeno/médio/grande,
  padrão grande) vira `autocreate=1/2/3` no `serverconfig.txt`, sincronizado
  na instalação e a cada start. Mundo existente nunca é apagado: trocar o
  tamanho exige apagar o mundo atual e reiniciar.
- Nenhum comando arbitrário do painel é executado: só operações conhecidas
  dos templates declarativos, com jail de arquivos por servidor.

## Conectar uma máquina (passo a passo)

1. No painel NexaHost, entre como administrador e abra **Máquinas →
   Conectar máquina parceira**. Dê um nome à máquina (ex.: "PC do mimas")
   e gere o token. O token aparece **uma vez** — trate como senha e
   **nunca cole em chat**.
2. Na máquina Linux que vai hospedar, rode o comando que o painel gerou
   (é este formato; o token vem preenchido pelo painel):

   ```bash
   curl -fsSL https://raw.githubusercontent.com/hyogaz/NexaNode/main/install.sh \
     | sudo NEXAHOST_PANEL=https://nexahost-production.up.railway.app \
            NEXANODE_TOKEN=<token gerado no painel> bash
   ```

   O instalador baixa o binário da release (amd64/arm64), cria o usuário
   `nexanode`, guarda o token em `/etc/nexanode/nexanode.env`
   (permissão 600) e liga o serviço systemd `nexanode`, verificando que
   ele subiu. Token de exemplo (`SEU_TOKEN_AQUI`, `<token...>`) ou curto
   demais é recusado antes de baixar qualquer coisa — use o comando
   gerado pelo painel, com o token já preenchido.
   **Sem systemd** (container): o instalador detecta e sobe o binário
   direto em background, com log em `/var/log/nexanode.log` e pidfile em
   `/var/lib/nexanode/nexanode.pid` (parar: `kill $(cat /var/lib/nexanode/nexanode.pid)`).
   Nesse modo ele não volta sozinho se o container reiniciar.
3. Volte ao painel → **Máquinas**: a máquina aparece **Online** com
   `0/5 servidores`. Crie servidores escolhendo ela (ou no automático).

Sem systemd ou só para testar, dá para rodar direto:

```bash
NEXAHOST_PANEL=https://nexahost-production.up.railway.app \
NEXANODE_TOKEN=<token gerado no painel> ./nexanode
```

Variáveis: `NEXAHOST_PANEL` (URL do painel), `NEXANODE_TOKEN` (token da
máquina), `NEXANODE_DATA` (pasta de dados, padrão `./nexanode-data`),
`NEXANODE_MAX_SERVERS` (só pode **baixar** o teto de 5 em máquina fraca;
nunca passa de 5).

## Túnel playit automático

Com `NEXANODE_PLAYIT=1` (padrão do instalador) o NexaNode baixa e sobe o
agente playit.gg junto, e o painel mostra o link de resgate (claim) e o
endereço público do túnel com botão copiar. Manual/alternativo:
`scripts/playit-setup.sh [porta]`. Detalhes em docs/TUNEL-PLAYIT.md.

## Jogadores entrando de fora

O painel alcança a máquina pela conexão de saída, mas os **jogadores**
precisam de um endereço alcançável:

- **Endereço público** (VPS ou IP fixo): libere as portas dos servidores
  (faixa cadastrada no painel, padrão 25565–25665) no firewall/roteador.
- **Atrás de NAT** (internet residencial): use o túnel **playit.gg** nesta
  máquina — passo a passo em [docs/TUNEL-PLAYIT.md](docs/TUNEL-PLAYIT.md).
  Minecraft Java e Terraria são TCP; jogos UDP (ex.: Minecraft Bedrock)
  precisam de túnel UDP no playit — se o seu plano/conta não incluir,
  esse jogo não entra de fora por esse caminho.

## GitHub Codespaces não é host

O `.devcontainer/` deste repositório existe **só para desenvolver e testar
o NexaNode**. Os termos do GitHub proíbem usar Codespaces para hospedar
aplicação de produção ou atividade alheia ao desenvolvimento/teste do
projeto, sob pena de restrição de acesso e desativação do repositório —
além da quota gratuita (60 h/mês na máquina de 2 núcleos), do desligamento
por inatividade e das portas públicas só HTTP/HTTPS. Máquina parceira de
verdade é um PC/VPS Linux com o NexaNode instalado como acima.

## Desenvolver

```bash
go vet ./...
go test ./...        # inclui o teste do limite de 5 servidores
go build -o nexanode .
```

## Desinstalar

```bash
sudo systemctl disable --now nexanode
sudo rm /etc/systemd/system/nexanode.service
sudo rm -rf /opt/nexanode /etc/nexanode
# mundos/arquivos ficam em /var/lib/nexanode — apague só se tiver backup
```

Licença: MIT.
