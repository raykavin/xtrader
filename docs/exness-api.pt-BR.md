# Exness API: a ponte de cada agente

[English](exness-api.md)

Cada agente opera **uma conta**, e a conta define a **ponte** por onde ele opera:

- **MetaTrader 5**: o terminal no Wine, pela `tools/mt5bridge`, como antes.
- **Exness API**: a [Exness Trader API](https://api-docs.exness.com/), direto do Go (REST e WebSocket, requisições assinadas com a chave Ed25519 da conta). Sem terminal MT5, sem Wine, sem Python.

Não há chave global: dois agentes da mesma instalação podem operar por pontes diferentes. Uma ordem nunca é enviada pela outra ponte, e não existe troca automática de uma ponte para a outra.

> **Estado da validação.** A integração foi testada só contra simuladores locais da API (REST e WebSocket), com relógio controlado e credenciais sintéticas. Ela **não** foi validada contra a API real da Exness. Siga o [guia de validação em demo](#guia-de-validação-em-demo) antes de confiar uma conta a ela, e nunca comece por uma conta real.

## Conteúdo

- [Matriz de suporte](#matriz-de-suporte)
- [Configuração no painel](#configuração-no-painel)
- [Trocar a ponte de um agente](#trocar-a-ponte-de-um-agente)
- [Guia de validação em demo](#guia-de-validação-em-demo)
- [Rollback seguro](#rollback-seguro)
- [Segurança](#segurança)
- [Limitações e o que depende de acesso real](#limitações-e-o-que-depende-de-acesso-real)

## Matriz de suporte

| Recurso | MetaTrader 5 | Exness API |
| --- | --- | --- |
| Operação live | sim | sim; conta real só com as duas autorizações (veja abaixo) |
| Paper (`-mode paper`) | dados do MT5, execução simulada | dados da Exness (candles REST, ticks WebSocket), execução simulada; basta uma key Trading Read-only |
| Backtest | offline; candles lidos uma vez pela bridge (`/rates`) | offline; candles lidos uma vez do histórico oficial da API, pelo controller (M1 a W1; sem MN1) |
| Candles de aquecimento | da bridge | do histórico REST, só candles fechados |
| Cotações ao vivo | bridge | ticks WebSocket (bid e ask); sem tick recente, entradas suspensas, nunca um preço antigo |
| Candle em formação | bridge | montado pelos ticks, trocado pelo candle oficial ao fechar; lacunas recuperadas após reconexão |
| Ordens a mercado, fechamento total e parcial | sim | sim |
| Ordens pendentes limit e stop, alterar, cancelar | sim | sim |
| Stop loss e take profit na corretora | sim | sim (a ordem SL/TP da posição na API) |
| De quem é cada posição | magic e comentário | registros do controller (`exness_positions`) e o diário do agente: a API não tem magic |
| Posições manuais e de outros agentes | nunca tocadas (outro magic) | nunca tocadas (fora dos registros do agente) |
| Dois agentes live na mesma conta e ativo | permitidos com magics diferentes | **recusados** |
| Limites e stops diários, exposição, fechamentos do XTrader AI, P/L aberto, desempenho | sim | sim, pelo controller (veja a limitação do valor do ponto) |
| Ordem de resultado incerto (resposta perdida) | informada, nunca reenviada | intenção e chave de idempotência gravadas antes do envio; informada como "resultado incerto", nunca reenviada; bloqueia o ativo até reconciliar |
| Conta real | **Permitir conta real** na conta + no agente | a mesma dupla autorização, na conta Exness e no agente |
| Somente leitura | a bridge recusa ordens | conta **Somente leitura**: os agentes dela só rodam em paper e o controller recusa toda escrita |
| Swaps e taxas | deals do terminal | somados ao swap do deal de saída da posição |
| Instalação | terminal MT5, Wine, Python e a bridge | nada além do controller |
| `xtrader download` (CLI) | sim | não (use os backtests do painel) |
| Calendário econômico (Notícias) | servidor MCP da imagem do MT5 | o mesmo servidor MCP: uma instalação só com Exness precisa de um acessível em outro lugar, ou roda sem a trava de notícias |

## Configuração no painel

### 1. Na Exness

1. Na Área Pessoal da Exness, abra **API Management** e crie uma API key com o escopo **Trading**: **Read-only** para testar e rodar agentes em paper, **Full Access** para operar. Os escopos Partnership e Transfers não dão acesso a Trading.
2. Vincule a conta de negociação à key. Se a key tiver restrição de IP, libere o endereço do servidor do XTrader.
3. Anote o **Gateway** (um dos DNS Hostnames mostrados no API Management), o **identificador da API key** (`exnsk-…`) e a **chave privada** (os 128 caracteres hexadecimais gerados pela Exness, ou um PEM PKCS#8 sem senha).

### 2. A conta no XTrader

**Configurações › Contas de negociação** lista as contas das duas pontes. Em **Exness API**, clique em **Nova conta Exness**:

| Campo | O que informar |
| --- | --- |
| Apelido | um nome à sua escolha, ex.: "Exness demo" |
| Número da conta de negociação | o número da conta |
| Gateway | `https://<DNS hostname>`, sem caminho |
| Identificador da API Key | `exnsk-…` (não é segredo) |
| Chave privada Ed25519 | a chave privada; conferida (a parte pública precisa corresponder à semente), cifrada e nunca mais exibida. Em branco numa edição, é mantida |
| Somente leitura | comece **ligado** |
| Permitir conta real | desligado, a não ser que a conta seja real e você queira mesmo |

Depois clique em **Testar conexão**. O teste só lê: nunca envia ordem. Ele mostra cada etapa:

1. **Chave privada**: a chave é válida e as duas partes correspondem.
2. **Descoberta do Access Point**: o Gateway responde e o Access Point que ele devolve é um host da Exness.
3. **Identidade da conta**: a conta lida lá é o número informado.
4. **Ambiente**: demo ou real; uma conta real sem **Permitir conta real** falha aqui.

Uma falha diz a etapa e o que conferir. Um `403` / `1002` (AUTH_PERMISSION_DENIED) significa que a key não tem o escopo Trading, que a conta não está vinculada à key ou que o IP não está liberado. Erros de permissão nunca são repetidos automaticamente. Uma leitura bem-sucedida não comprova a permissão de negociar: só uma ordem comprova o Full Access.

### 3. O agente

Em **Configurações › Agentes**, crie ou edite um agente. Em **Ponte e conta**:

- **Ponte**: **Exness API**.
- **Conta**: só as contas Exness aparecem. Trocar a ponte limpa a conta escolhida da outra ponte.
- **Permitir conta real**: a metade do agente na dupla autorização; nunca é ligada sozinha.

Os campos de magic e comentário somem: na Exness API o controller registra quais posições cada agente abriu. Comece com **Modo: paper**.

A ponte, a conta, o modo e o estado da conexão aparecem no card do agente (Configurações › Agentes) e no item **Ponte** da barra superior do painel.

## Trocar a ponte de um agente

A troca de ponte ou de conta só é aceita quando **tudo** isto vale, conferido pelo controller, nunca presumido:

- o agente está **parado** (a troca também o impede de iniciar enquanto acontece);
- ele não tem posição aberta, ordem pendente nem operação de resultado incerto na conta atual; uma conta que não pode ser lida bloqueia a troca;
- os ativos dele existem e estão negociáveis na conta de destino, e o lote fixo dele (`lot`), se houver, fica entre o volume mínimo e o máximo de lá e é múltiplo do passo de volume (lidos com a chave dessa conta). A mesma conferência vale ao criar um agente numa conta Exness.

A troca nunca fecha, move, reinicia nem autoriza nada, e o histórico fica na conta de origem.

**Vários agentes de uma vez:** **Configurações › Agentes › Trocar ponte em lote**. Escolha os agentes (pela busca, e "Marcar os mostrados" para todos dela), a ponte e a conta de destino; opcionalmente **Colocar em paper**, **Desligar antes os agentes ligados** (são desligados e o painel espera que parem) e **Religar depois** (religados no fim). **Conferir** mostra o que aconteceria com cada agente sem mudar nada; **Trocar** troca cada um com as conferências acima, os recusados listados com o motivo. Na Exness API só um agente live por ativo de uma conta é aceito: os demais do lote são recusados, ou coloque-os em paper. De volta ao MT5, o agente mantém o magic e o comentário que tinha.

## Guia de validação em demo

Faça tudo numa conta **demo**. Anote o que viu em cada ponto de conferência.

1. **Conta só leitura.** Crie uma conta demo na Exness e uma API key **Trading Read-only**. Cadastre a conta no XTrader com **Somente leitura** ligado. **Testar conexão**: as quatro etapas passam; o tipo é _Demo_ e a moeda é a da conta.
2. **Agente em paper.** Crie um agente com **Ponte: Exness API**, essa conta e **Modo: paper**, num ativo com o nome da API (ex.: `XAUUSD`; a troca recusa um nome desconhecido). Inicie-o. Confira se os candles do gráfico batem com o terminal (ou o terminal web) da Exness, se o preço se move e se **Ponte** mostra "Exness API · <apelido> · paper · demo".
3. **Key de negociação.** Troque a key para **Full Access** (ou crie outra e informe), pare os agentes da conta, desligue **Somente leitura** e teste de novo.
4. **Live em demo.** Passe o agente para **live** com o menor lote. Quando ele abrir uma posição, confira na Exness se a posição existe com stop loss e take profit, e se o painel a mostra (e o P/L aberto, num ativo cotado na moeda da conta).
5. **Fechar pelo painel.** Feche a posição do agente no **×** e confira na Exness que fechou uma vez só.
6. **Posição manual.** Abra uma posição à mão na Exness, no mesmo ativo. Confira que o agente e o controller não mexem nela nem a somam no P/L do agente.
7. **Reinício.** Reinicie o agente com uma posição aberta. Ele precisa voltar a acompanhá-la sem abrir outra.
8. **Conexão.** Corte a rede do servidor por instantes. O agente precisa parar de abrir posições enquanto as cotações estiverem velhas, depois retomar e reconciliar as posições.
9. **Limite diário.** Defina um limite de perda diária pequeno e confira se ele zera as posições do agente na demo.
10. **Erro de permissão.** Tire o escopo Trading da key: **Testar conexão** precisa explicar o `1002`, e o agente precisa se recusar a operar.

Só depois de tudo isso considere uma conta real, com os dois **Permitir conta real** ligados e o menor lote.

## Rollback seguro

- **Um agente de volta ao MT5:** pare-o; feche as posições e cancele as ordens dele na Exness (ou pelo painel); no formulário escolha **Ponte: MetaTrader 5** e a conta MT5; inicie-o. O histórico do agente na Exness fica registrado.
- **Todos os agentes:** repita o passo acima para cada um. Sem agentes vinculados, a conta Exness pode ser excluída (é recusado enquanto um agente a usa).
- **Voltar para uma versão sem este recurso:** as migrações `000053` a `000056` só **criam** quatro tabelas (`exness_accounts`, `agent_exness_accounts`, `exness_account_events`, `exness_positions`); nenhuma tabela existente muda, e os agentes de antes continuam no MT5. Para rodar uma versão anterior:
  1. **Antes** leve todo agente da Exness de volta ao MT5 (acima) ou desligue-o. Uma versão anterior não conhece o vínculo com a Exness: ela iniciaria o agente com as configurações de MT5 dele.
  2. Faça um backup (`pg_dump`).
  3. Volte a versão do schema para 52, **mantendo** as tabelas: `UPDATE schema_migrations SET version = 52;`. Sem isso, o migrator anterior para a cada início com "no migration found for version 56", e o compose não sobe o controller.
  4. Suba a versão anterior. As quatro tabelas ficam, sem uso, com os dados.

  Voltando a esta versão depois, o migrator aplica de novo `000053` a `000056`; elas só criam o que falta (`IF NOT EXISTS`), então as contas e os registros da Exness são mantidos. Essa ida e volta foi testada num banco descartável.
- **Remover as tabelas** (só se quiser mesmo): com todos os agentes desvinculados, nenhuma posição Exness aberta e um backup feito, rode os `.down.sql` de `000056` até `000053` (nessa ordem, numa transação) e ajuste `schema_migrations` para a versão 52. Isso apaga as contas Exness, as chaves e os registros de posse. O `cmd/migrator` só aplica migrações (`up`).
- **Nunca** remova as tabelas nem apague os registros com uma posição Exness aberta: sem o registro de posse, o XTrader trata a posição como manual e deixa de acompanhá-la.

## Segurança

- A chave privada é cifrada com `XTRADER_SECRETS_KEY` (AES-GCM, presa ao registro). Ela nunca volta ao navegador, nunca vai para log, evento ou exportação de configuração em claro (a exportação a sela com a senha do arquivo) e nunca entra numa linha de comando. Um agente iniciado pelo controller a recebe pela API interna, no loopback, com o token dele; um agente rodando à parte a lê de `EXNESS_PRIVATE_KEY`.
- Só HTTPS e WSS. O Gateway precisa ser um host `https://`; o Access Point que ele devolve precisa estar em `exness.com`, `exness-api.com` ou no domínio do próprio Gateway; redirecionamentos são recusados, então os cabeçalhos assinados nunca chegam a outro host.
- Toda ordem tem sua chave de idempotência, gravada com a intenção antes do envio. Uma resposta perdida nunca é reenviada às cegas. Erros de permissão nunca são repetidos.

## Limitações e o que depende de acesso real

- **Sem validação contra a API real.** Simuladores locais não confirmam: se o Gateway real aceita as assinaturas; os códigos e mensagens de erro reais; se a conta é netting ou hedging; os limites de requisição reais; o heartbeat dos streams; e os nomes dos instrumentos na API para o seu tipo de conta.
- **Valor do ponto.** A API não informa o valor do tick. O lucro de uma posição, o valor do tick e as conversões dos stops diários só são conhecidos para instrumentos **cotados na moeda da conta** (ex.: `XAUUSD` numa conta em USD). Para os outros, o painel mostra uma lacuna, nunca zero.
- **Resultado incerto.** Uma ordem cuja resposta se perdeu não é reenviada depois de um reinício. Ela bloqueia o ativo, mostrada como "operação de resultado incerto", até o agente reconciliá-la com a conta.
- **Compartilhamento.** Dois agentes live no mesmo ativo da mesma conta Exness são recusados.
- **CLI.** O `xtrader download` só lê do MT5; para agentes Exness, os backtests do painel leem o histórico oficial pelo controller.
- **Instalação sem MT5.** O compose do Docker sobe o serviço `mt5` junto com o controller. Para uma instalação só com Exness sem mudar o compose, rode o controller no host sem a entrada `services` da bridge do MT5 no `config.yml` (veja [Execução local](../README.pt-BR.md#execução-local-host)).
