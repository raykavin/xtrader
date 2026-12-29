// The bulk switch of the bridge (Ponte) and the account of agents (Agentes ›
// Trocar ponte em lote): its form, the request, and how its results show.

import type {
  AgentSettings,
  AgentsVenueRequest,
  AgentsVenueResponse,
  AgentsVenueResult,
} from "../api/types";
import { ExchangeExness, ExchangeMT5, MaxAgentsVenue } from "../api/types";
import type { ResultLabel } from "./agentsParam";
import { exchangeLabel } from "./exnessAccounts";
import { searchAgents } from "./settings";

/** The form of a bulk switch, as typed. */
export interface AgentsVenueForm {
  /** The bridge of destination: ExchangeMT5 or ExchangeExness. */
  exchange: string;
  /** The account of destination, its ID; "" for none yet. */
  accountID: string;
  /** The agents picked, by name. */
  selected: string[];
  /** The search of the list of the agents. */
  query: string;
  /** Put the agents in paper too: on by default, the safe start on a new bridge. */
  paper: boolean;
  /** The agents' half of the double authorization of a real account of Exness. */
  realAllowed: boolean;
  /** Disable the agents enabled first, waiting for them to stop. */
  stopEnabled: boolean;
  /** Enable them again at the end. */
  enableAfter: boolean;
  reason: string;
}

/** A new form: to the Exness API, in paper. */
export function emptyAgentsVenueForm(): AgentsVenueForm {
  return {
    exchange: ExchangeExness,
    accountID: "",
    selected: [],
    query: "",
    paper: true,
    realAllowed: false,
    stopEnabled: false,
    enableAfter: false,
    reason: "",
  };
}

/** The form with its bridge changed: the account of the other bridge cleared, real off on MT5. */
export function withVenueExchange(form: AgentsVenueForm, exchange: string): AgentsVenueForm {
  if (exchange === form.exchange) return form;
  return {
    ...form,
    exchange,
    accountID: "",
    realAllowed: exchange === ExchangeExness ? form.realAllowed : false,
  };
}

/** The form with the agent of name picked or not. */
export function toggled(form: AgentsVenueForm, name: string, on: boolean): AgentsVenueForm {
  const selected = form.selected.filter((n) => n !== name);
  return { ...form, selected: on ? [...selected, name] : selected };
}

/** The form with the agents shown picked (on) or not, the others kept as they are. */
export function toggledAll(
  form: AgentsVenueForm,
  shown: AgentSettings[],
  on: boolean,
): AgentsVenueForm {
  const names = shown.map((a) => a.name);
  const kept = form.selected.filter((n) => !names.includes(n));
  return { ...form, selected: on ? [...kept, ...names] : kept };
}

/** The agents the list shows: the ones of the search, in the order of their groups. */
export function shownAgents(agents: AgentSettings[], form: AgentsVenueForm): AgentSettings[] {
  return searchAgents(agents, form.query);
}

/** Why the form is refused, as the controller refuses it; {} when it is taken. */
export function agentsVenueErrors(form: AgentsVenueForm): { agents?: string; account?: string } {
  const errors: { agents?: string; account?: string } = {};
  if (form.selected.length === 0) errors.agents = "Escolha os agentes.";
  else if (form.selected.length > MaxAgentsVenue)
    errors.agents = `Escolha no máximo ${MaxAgentsVenue} agentes de uma vez.`;
  if (form.accountID === "") errors.account = "Escolha a conta de destino.";
  return errors;
}

/** The request of the form, taken (see agentsVenueErrors): a preview, or the switch. */
export function agentsVenueRequest(form: AgentsVenueForm, preview: boolean): AgentsVenueRequest {
  return {
    agents: form.selected,
    exchange: form.exchange,
    account_id: Number(form.accountID),
    real_allowed: form.exchange === ExchangeExness && form.realAllowed ? true : undefined,
    mode: form.paper ? "paper" : undefined,
    stop_enabled: form.stopEnabled || undefined,
    enable_after: (form.stopEnabled && form.enableAfter) || undefined,
    preview: preview || undefined,
    reason: form.reason.trim() || undefined,
  };
}

/** Where an agent trades now, for the list: its bridge and the account it has, if any. */
export function currentVenue(agent: AgentSettings): string {
  const account = agent.venue?.account;
  const bridge = exchangeLabel(agent.exchange);
  if (account) return `${bridge} · ${account}`;
  return agent.exchange === ExchangeMT5 || !agent.exchange ? `${bridge} · bridge própria` : bridge;
}

/** How the result of an agent shows. */
export function venueResultLabel(result: AgentsVenueResult): ResultLabel {
  const enabled = result.enable_detail
    ? `não religado: ${result.enable_detail}`
    : result.enabled
      ? "religado"
      : result.stopped
        ? "desligado"
        : "";
  const join = (...parts: (string | undefined)[]) => parts.filter(Boolean).join(" · ") || undefined;
  switch (result.status) {
    case "moved":
      return { label: "Trocado", tone: "on", detail: join(`antes: ${result.from}`, enabled) };
    case "would_move":
      return { label: "Será trocado", tone: "info", detail: join(`hoje: ${result.from}`) };
    case "unchanged":
      return { label: "Já está na conta", tone: "off", detail: join(enabled) };
  }
  return {
    label: "Recusado",
    tone: "error",
    detail: join(result.detail, result.enable_detail ? enabled : result.stopped ? enabled : ""),
  };
}

/** The results, the refused ones first, then the others in their order. */
export function sortedVenueResults(results: AgentsVenueResult[]): AgentsVenueResult[] {
  const rank = (r: AgentsVenueResult) =>
    r.status === "refused" || r.enable_detail ? 0 : r.status === "unchanged" ? 2 : 1;
  return results
    .map((result, index) => ({ result, index }))
    .sort((a, b) => rank(a.result) - rank(b.result) || a.index - b.index)
    .map(({ result }) => result);
}

/** The outcome of a switch or of its preview in a sentence. */
export function venueSummary(response: AgentsVenueResponse): string {
  const count = (status: string) => response.results.filter((r) => r.status === status).length;
  const agents = (n: number) => (n === 1 ? "1 agente" : `${n} agentes`);
  const refused = count("refused");
  const unchanged = count("unchanged");
  const target = `${exchangeLabel(response.exchange)} · ${response.account}`;
  const main = response.preview
    ? `${agents(count("would_move"))} ${count("would_move") === 1 ? "será trocado" : "serão trocados"} para ${target}`
    : `${agents(response.moved)} ${response.moved === 1 ? "trocado" : "trocados"} para ${target}`;
  return [
    main,
    refused > 0 ? `${refused} ${refused === 1 ? "recusado" : "recusados"}` : "",
    unchanged > 0 ? `${unchanged} já ${unchanged === 1 ? "estava" : "estavam"} na conta` : "",
  ]
    .filter(Boolean)
    .join("; ")
    .concat(".");
}
