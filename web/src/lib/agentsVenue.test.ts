import { describe, expect, it } from "vitest";
import type { AgentSettings, AgentsVenueResponse, AgentsVenueResult } from "../api/types";
import {
  agentsVenueErrors,
  agentsVenueRequest,
  currentVenue,
  emptyAgentsVenueForm,
  shownAgents,
  sortedVenueResults,
  toggled,
  toggledAll,
  venueResultLabel,
  venueSummary,
  withVenueExchange,
} from "./agentsVenue";

const agent = (fields: Partial<AgentSettings>): AgentSettings =>
  ({
    name: "trend",
    kind: "trend",
    mode: "live",
    api_address: "localhost:5580",
    exchange: "mt5",
    enabled: false,
    launched: true,
    restart: true,
    trade_panel: false,
    telegram_control: false,
    running: false,
    params: {},
    secrets: { llm_api_key: false, bridge_token: false },
    ...fields,
  }) as AgentSettings;

describe("the form of a bulk switch of the bridge", () => {
  it("starts on the Exness API, in paper, nothing picked", () => {
    const form = emptyAgentsVenueForm();
    expect(form.exchange).toBe("exness");
    expect(form.paper).toBe(true);
    expect(form.stopEnabled).toBe(false);
    expect(agentsVenueErrors(form)).toEqual({
      agents: "Escolha os agentes.",
      account: "Escolha a conta de destino.",
    });
  });

  it("clears the account of the other bridge, and real on MT5", () => {
    const form = { ...emptyAgentsVenueForm(), accountID: "3", realAllowed: true };
    const mt5 = withVenueExchange(form, "mt5");
    expect(mt5.accountID).toBe("");
    expect(mt5.realAllowed).toBe(false);
    expect(withVenueExchange(form, "exness")).toBe(form);
  });

  it("picks the agents one by one or all of the search", () => {
    const agents = [agent({ name: "gold-a" }), agent({ name: "gold-b" }), agent({ name: "btc" })];
    let form = toggled(emptyAgentsVenueForm(), "btc", true);
    expect(form.selected).toEqual(["btc"]);
    const gold = shownAgents(agents, { ...form, query: "gold" });
    expect(gold.map((a) => a.name)).toEqual(["gold-a", "gold-b"]);
    form = toggledAll(form, gold, true);
    expect(form.selected.sort()).toEqual(["btc", "gold-a", "gold-b"]);
    form = toggledAll(form, gold, false);
    expect(form.selected).toEqual(["btc"]);
    expect(toggled(form, "btc", false).selected).toEqual([]);
  });

  it("asks a preview or the switch with the options typed only", () => {
    const form = {
      ...emptyAgentsVenueForm(),
      selected: ["a", "b"],
      accountID: "7",
      reason: " teste ",
      enableAfter: true,
    };
    expect(agentsVenueRequest(form, true)).toEqual({
      agents: ["a", "b"],
      exchange: "exness",
      account_id: 7,
      real_allowed: undefined,
      mode: "paper",
      stop_enabled: undefined,
      enable_after: undefined,
      preview: true,
      reason: "teste",
    });
    const applied = agentsVenueRequest(
      { ...form, paper: false, stopEnabled: true, realAllowed: true },
      false,
    );
    expect(applied.mode).toBeUndefined();
    expect(applied.stop_enabled).toBe(true);
    expect(applied.enable_after).toBe(true);
    expect(applied.real_allowed).toBe(true);
    expect(applied.preview).toBeUndefined();
    expect(
      agentsVenueRequest({ ...form, exchange: "mt5", realAllowed: true }, false).real_allowed,
    ).toBeUndefined();
  });
});

describe("the results of a bulk switch", () => {
  const result = (fields: Partial<AgentsVenueResult>): AgentsVenueResult => ({
    agent: "a",
    status: "moved",
    from: "MetaTrader 5 · Demo",
    ...fields,
  });

  it("tells where an agent trades now", () => {
    expect(
      currentVenue(
        agent({
          venue: { exchange: "exness", account: "Exness demo", mode: "paper", connection: "ok" },
          exchange: "exness",
        }),
      ),
    ).toBe("Exness API · Exness demo");
    expect(currentVenue(agent({}))).toBe("MetaTrader 5 · bridge própria");
  });

  it("labels each outcome, the refusals with why", () => {
    expect(venueResultLabel(result({}))).toEqual({
      label: "Trocado",
      tone: "on",
      detail: "antes: MetaTrader 5 · Demo",
    });
    expect(venueResultLabel(result({ stopped: true, enabled: true })).detail).toBe(
      "antes: MetaTrader 5 · Demo · religado",
    );
    expect(venueResultLabel(result({ status: "would_move" })).label).toBe("Será trocado");
    expect(venueResultLabel(result({ status: "unchanged" })).label).toBe("Já está na conta");
    const refused = venueResultLabel(result({ status: "refused", detail: "Pare o agente." }));
    expect(refused).toEqual({ label: "Recusado", tone: "error", detail: "Pare o agente." });
  });

  it("shows the refusals first and sums up", () => {
    const results = [
      result({ agent: "x" }),
      result({ agent: "y", status: "unchanged" }),
      result({ agent: "z", status: "refused" }),
    ];
    expect(sortedVenueResults(results).map((r) => r.agent)).toEqual(["z", "x", "y"]);
    const response: AgentsVenueResponse = {
      exchange: "exness",
      account: "Exness demo",
      preview: false,
      moved: 1,
      results,
    };
    expect(venueSummary(response)).toBe(
      "1 agente trocado para Exness API · Exness demo; 1 recusado; 1 já estava na conta.",
    );
    expect(
      venueSummary({
        ...response,
        preview: true,
        results: [result({ status: "would_move" }), result({ status: "would_move" })],
      }),
    ).toBe("2 agentes serão trocados para Exness API · Exness demo.");
  });
});
