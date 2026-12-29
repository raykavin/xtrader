# Exness API: choosing the bridge of each agent

[Português](exness-api.pt-BR.md)

Each agent trades **one account**, and the account decides the **bridge** (_Ponte_ in the dashboard) the agent trades through:

- **MetaTrader 5**: the terminal on Wine, reached through `tools/mt5bridge`, as before.
- **Exness API**: the [Exness Trader API](https://api-docs.exness.com/), reached directly from Go (REST and WebSocket, requests signed with the account's Ed25519 key). No MT5 terminal, Wine or Python.

There is no global switch: two agents of the same installation can trade through different bridges. An order is never sent through the other bridge, and there is no automatic fallback from one bridge to the other.

> **Validation status.** The integration was tested only against local simulators of the API (REST and WebSocket), with a controlled clock and synthetic credentials. It has **not** been validated against the real Exness API. Follow the [demo validation guide](#demo-validation-guide) before trusting it with an account, and never start with a real one.

## Contents

- [Support matrix](#support-matrix)
- [Configuring it in the dashboard](#configuring-it-in-the-dashboard)
- [Moving an agent between bridges](#moving-an-agent-between-bridges)
- [Demo validation guide](#demo-validation-guide)
- [Safe rollback](#safe-rollback)
- [Security](#security)
- [Limitations and what depends on real access](#limitations-and-what-depends-on-real-access)

## Support matrix

| Feature | MetaTrader 5 | Exness API |
| --- | --- | --- |
| Live trading | yes | yes; a real account only with both authorizations (see below) |
| Paper (`-mode paper`) | MT5 data, simulated execution | Exness data (REST candles, WebSocket ticks), simulated execution; a Trading Read-only key is enough |
| Backtest | offline; candles read once through the bridge (`/rates`) | offline; candles read once from the official API history, through the controller (M1 to W1; no MN1) |
| Warm-up candles | from the bridge | from the REST history, closed candles only |
| Live quotes | bridge | WebSocket ticks (bid and ask); no fresh tick: entries suspended, never an old price |
| Candle in progress | bridge | built from the ticks, replaced by the official candle once closed; gaps recovered after a reconnection |
| Market orders, full and partial close | yes | yes |
| Pending limit and stop orders, modify, cancel | yes | yes |
| Stop loss and take profit at the broker | yes | yes (the API's SL/TP order of the position) |
| Ownership of the positions | magic number and comment | the controller's records (`exness_positions`) and the agent's journal: the API has no magic number |
| Manual positions and other agents' positions | never touched (other magic) | never touched (not in the agent's records) |
| Two live agents on the same account and asset | allowed with different magic numbers | **refused** |
| Daily limits and stops, exposure, XTrader AI closes, open P/L, performance | yes | yes, through the controller (see the limitation on point value) |
| Order of unknown outcome (answer lost) | reported, never resent | intent and idempotency key written before sending; reported as "resultado incerto", never resent; blocks the asset until reconciled |
| Real account | account **Permitir conta real** + agent **Permitir conta real** | the same double authorization, on the Exness account and on the agent |
| Read-only | the bridge refuses orders | account **Somente leitura**: its agents run in paper only and the controller refuses every write |
| Swaps and fees | deals of the terminal | merged into the swap of the position's exit deal |
| Installation | MT5 terminal, Wine, Python and the bridge | nothing beyond the controller |
| `xtrader download` (CLI) | yes | no (use the dashboard backtests) |
| Economic calendar (News) | MCP server of the MT5 image | the same MCP server: an Exness-only installation needs one reachable elsewhere, or runs without the news guard |

## Configuring it in the dashboard

### 1. At Exness

1. In the Exness Personal Area, open **API Management** and create an API key with the **Trading** scope: **Read-only** to test and run paper agents, **Full Access** to trade. The Partnership and Transfers scopes do not give access to Trading.
2. Link the trading account to the key. If the key has an IP restriction, allow the address of the server running XTrader.
3. Write down the **Gateway** (one of the DNS Hostnames shown by API Management), the **API key identifier** (`exnsk-…`) and the **private key** (the 128 hexadecimal characters Exness generates, or an unencrypted PKCS#8 PEM).

### 2. The account in XTrader

**Configurações › Contas de negociação** (Settings › Trading accounts) lists the accounts of both bridges. Under **Exness API**, click **Nova conta Exness** (New Exness account):

| Field | What to enter |
| --- | --- |
| Apelido (nickname) | a name of your choice, e.g. "Exness demo" |
| Número da conta de negociação | the trading account number |
| Gateway | `https://<DNS hostname>`, with no path |
| Identificador da API Key | `exnsk-…` (not a secret) |
| Chave privada Ed25519 | the private key; checked (its public half must match the seed), encrypted, never shown again. Left empty when editing, it is kept |
| Somente leitura | start with it **on** |
| Permitir conta real | off, unless the account is real and you really mean it |

Then click **Testar conexão** (Test connection). The test only reads; it never sends an order. It shows each step:

1. **Chave privada**: the key parses and its halves match.
2. **Descoberta do Access Point**: the Gateway answers and the Access Point it returns is an Exness host.
3. **Identidade da conta**: the account read there is the account number you entered.
4. **Ambiente**: demo or real; a real account without **Permitir conta real** fails here.

A failure tells the step and what to check. A `403` / `1002` (AUTH_PERMISSION_DENIED) means the key lacks the Trading scope, the account is not linked to the key, or the IP is not allowed. Permission errors are never retried automatically. A successful read does not prove the permission to trade: only an order proves Full Access.

### 3. The agent

In **Configurações › Agentes**, create or edit an agent. In **Ponte e conta** (Bridge and account):

- **Ponte**: **Exness API**.
- **Conta**: only the Exness accounts are offered. Changing the bridge clears an account of the other bridge.
- **Permitir conta real**: the agent's half of the double authorization; it is never turned on by itself.

The magic number and the comment fields disappear: on the Exness API the controller records which positions each agent opened. Start with **Modo: paper**.

The bridge, the account, the mode and the state of the connection are shown on the agent's card (Configurações › Agentes) and in the **Ponte** item of the dashboard's top bar.

## Moving an agent between bridges

A change of bridge or account is accepted only when **all** of these hold, checked by the controller, never assumed:

- the agent is **stopped** (the switch also fences it against a start meanwhile);
- it has no open position, no pending order and no operation of unknown outcome on its current account; an account that cannot be read blocks the switch;
- its assets exist and are tradable on the destination account, and its fixed lot (`lot`), if any, is within the least and the most volume there and a multiple of the volume step (read with that account's key). The same check runs when an agent is created on an Exness account.

The switch never closes, moves, restarts or authorizes anything, and the history stays with the original account.

**Many agents at once:** **Configurações › Agentes › Trocar ponte em lote** (Switch bridge in bulk). Pick the agents (the search, then "Marcar os mostrados" for all of it), the bridge and the account of destination; optionally **Colocar em paper**, **Desligar antes os agentes ligados** (they are disabled and awaited) and **Religar depois** (enabled again at the end). **Conferir** shows what would happen to each agent without changing anything; **Trocar** then switches each one with the checks above, the refused ones listed with why. On the Exness API, only one live agent per asset of an account is taken: the others of the batch are refused, or put them in paper. Back on MT5, the agent keeps its previous magic number and comment.

## Demo validation guide

Do every step on a **demo** account. Write down what you see at each checkpoint.

1. **Read-only account.** Create a demo trading account at Exness and an API key with **Trading Read-only**. Add the account in XTrader with **Somente leitura** on. **Testar conexão**: the four steps succeed; the type is _Demo_ and the currency is the account's.
2. **Paper agent.** Create an agent with **Ponte: Exness API**, that account and **Modo: paper**, on one asset named as the API names it (e.g. `XAUUSD`; the switch refuses an unknown name). Start it. Check that the chart's candles match the Exness terminal or web terminal, that the price moves, and that **Ponte** shows "Exness API · <nickname> · paper · demo".
3. **Trading key.** Change the key to **Full Access** (or create another one and enter it), stop the agents of the account, turn **Somente leitura** off and test again.
4. **Live on demo.** Switch the agent to **live** with the smallest lot. When it opens a position, check at Exness that the position exists with its stop loss and take profit, and that the dashboard shows it (and its open P/L, for an asset quoted in the account currency).
5. **Close from the dashboard.** Close the agent's position with **×** and check at Exness that it closed once.
6. **Manual position.** Open a position by hand at Exness on the same asset. Check that the agent and the controller leave it alone and do not count it in the agent's P/L.
7. **Restart.** Restart the agent with a position open. It must resume managing it without opening another one.
8. **Connection.** Cut the server's network briefly. The agent must stop opening positions while the quotes are stale, then resume and reconcile its positions.
9. **Daily limit.** Set a small daily loss limit and check that it flattens the agent's positions on demo.
10. **Permission error.** Remove the Trading scope of the key: **Testar conexão** must explain the `1002`, and the agent must refuse to trade.

Only after all of this consider a real account, with both **Permitir conta real** switches on, and the smallest lot.

## Safe rollback

- **One agent back on MT5:** stop it; close its positions and cancel its orders at Exness (or from the dashboard); in its form choose **Ponte: MetaTrader 5** and its MT5 account; start it. The agent's Exness history stays recorded.
- **Every agent:** do the above for each one. With no agent linked, an Exness account can be deleted (it is refused while an agent uses it).
- **Back to a build without this feature:** migrations `000053` to `000056` only **create** four tables (`exness_accounts`, `agent_exness_accounts`, `exness_account_events`, `exness_positions`); no existing table changes, and agents created before them stay on MT5. To run an older build:
  1. **First** move every Exness agent back to MT5 (above) or turn it off. An older build does not know the link to Exness: it would launch the agent with its MT5 settings.
  2. Take a backup (`pg_dump`).
  3. Set the version of the schema back to 52, **keeping** the tables: `UPDATE schema_migrations SET version = 52;`. Without this, the older migrator stops at every start with "no migration found for version 56", and the compose does not start the controller.
  4. Start the older build. The four tables stay, unused, with their data.

  Coming back to this build later, the migrator applies `000053` to `000056` again; they only create what is missing (`IF NOT EXISTS`), so the Exness accounts and records are kept. This round trip was tested on a disposable database.
- **Removing the tables** (only if you really want them gone): with every agent unlinked, no Exness position open and a backup taken, run the `.down.sql` files of `000056` down to `000053` (in that order, in one transaction) and set `schema_migrations` to version 52. This deletes the Exness accounts, their keys and the ownership records. `cmd/migrator` only applies migrations (`up`).
- **Never** drop the tables or delete the records while an Exness position is open: without its ownership record, XTrader treats the position as manual and stops managing it.

## Security

- The private key is encrypted with `XTRADER_SECRETS_KEY` (AES-GCM, bound to its record). It is never returned to the browser, logged, written in an event or a configuration export in clear (exports seal it with the file's password), or put on a command line. A launched agent receives it through the controller's internal API, on the loopback, with its own token; an agent run on its own reads it from `EXNESS_PRIVATE_KEY`.
- Only HTTPS and WSS. The Gateway must be an `https://` host; the Access Point it returns must be under `exness.com`, `exness-api.com` or the Gateway's own domain; redirects are refused, so the signed headers never reach another host.
- Every order has its idempotency key, written with its intent before it is sent. An answer lost is never resent blindly. Permission errors are never retried.

## Limitations and what depends on real access

- **Not validated against the real API.** Local simulators cannot confirm: that the real Gateway accepts the signatures; the real error codes and messages; whether the account nets or hedges positions; the real rate limits; the heartbeat of the streams; and the instrument names of the API for your account type.
- **Point value.** The API does not tell the tick value. The profit of a position, its tick value and the conversions of the daily stops are known only for instruments **quoted in the account currency** (e.g. `XAUUSD` on a USD account). For other instruments the dashboard shows a gap, never a zero.
- **Unknown outcome.** An order whose answer was lost is not resent after a restart. It blocks its asset, shown as "operação de resultado incerto", until the agent reconciles it with the account.
- **Sharing.** Two live agents on the same asset of the same Exness account are refused.
- **CLI.** `xtrader download` reads only from MT5; for Exness agents, the dashboard backtests read the official history through the controller.
- **Installation without MT5.** The Docker compose starts the `mt5` service with the controller. For an Exness-only installation without the compose changes, run the controller on the host without the `services` entry of the MT5 bridge in `config.yml` (see [Running locally](../README.md#running-locally-host)).
