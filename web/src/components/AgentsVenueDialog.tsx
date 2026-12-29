import { type FormEvent, useEffect, useId, useRef, useState } from "react";
import { fetchExnessAccounts, fetchMT5Accounts, setAgentsVenue } from "../api/client";
import type {
  AgentSettings,
  AgentsVenueResponse,
  ExnessAccountInfo,
  MT5AccountInfo,
} from "../api/types";
import { ExchangeExness } from "../api/types";
import type { ResultLabel } from "../lib/agentsParam";
import {
  type AgentsVenueForm,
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
} from "../lib/agentsVenue";
import { exchangeLabel, exchanges } from "../lib/exnessAccounts";
import { kindLabel } from "../lib/mt5Accounts";
import { DialogHeader } from "./Dialog";
import { Icon } from "./Icon";
import { Select } from "./Select";
import { Alert } from "./States";

interface Props {
  /** The agents as the page has them. */
  agents: AgentSettings[];
  /** Tells the page the agents changed, once switched. */
  onApplied: () => void;
  onClose: () => void;
}

/**
 * The bulk switch of the bridge (Ponte) and the account of agents, in a modal
 * dialog: the agents picked (searched, all of the search at once), the bridge
 * and the account of destination, in paper or not, the agents enabled stopped
 * first and enabled again when asked; checked first (Conferir, nothing
 * changed), each agent as its own form would switch it, then switched, what
 * was done on each one told, the refused ones first.
 */
export function AgentsVenueDialog({ agents, onApplied, onClose }: Props) {
  const id = useId();
  const dialog = useRef<HTMLDialogElement>(null);
  const [form, setForm] = useState<AgentsVenueForm>(emptyAgentsVenueForm);
  const [mt5Accounts, setMT5Accounts] = useState<MT5AccountInfo[]>([]);
  const [exnessAccounts, setExnessAccounts] = useState<ExnessAccountInfo[]>([]);
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState<"" | "preview" | "apply">("");
  const [error, setError] = useState<string | null>(null);
  const [preview, setPreview] = useState<AgentsVenueResponse | null>(null);
  const [response, setResponse] = useState<AgentsVenueResponse | null>(null);

  useEffect(() => {
    const element = dialog.current;
    if (element && !element.open) element.showModal();
  }, []);
  useEffect(() => {
    const controller = new AbortController();
    fetchMT5Accounts(controller.signal)
      .then((r) => setMT5Accounts(r.accounts))
      .catch(() => {});
    fetchExnessAccounts(controller.signal)
      .then((r) => setExnessAccounts(r.accounts))
      .catch(() => {});
    return () => controller.abort();
  }, []);

  const close = () => dialog.current?.close();
  // a change of the form drops the preview: it checked another switch
  const change = (next: AgentsVenueForm) => {
    setForm(next);
    setPreview(null);
  };
  const set = <K extends keyof AgentsVenueForm>(field: K, value: AgentsVenueForm[K]) =>
    change({ ...form, [field]: value });

  const errors = agentsVenueErrors(form);
  const invalid = Object.keys(errors).length > 0;
  const shown = shownAgents(agents, form);
  const allShown = shown.length > 0 && shown.every((a) => form.selected.includes(a.name));
  const onExness = form.exchange === ExchangeExness;
  const accountOptions = onExness
    ? exnessAccounts.map((a) => ({
        value: String(a.id),
        label: a.name,
        hint: [a.account_number, kindLabel(a.kind).text, a.read_only ? "somente leitura" : ""]
          .filter(Boolean)
          .join(" · "),
      }))
    : mt5Accounts.map((a) => ({
        value: String(a.id),
        label: a.name,
        hint: `${a.login}${a.active ? "" : " · inativa"}`,
      }));

  const run = async (asPreview: boolean) => {
    setTried(true);
    if (busy || invalid) return;
    setBusy(asPreview ? "preview" : "apply");
    setError(null);
    try {
      const done = await setAgentsVenue(agentsVenueRequest(form, asPreview));
      if (asPreview) setPreview(done);
      else {
        setResponse(done);
        onApplied();
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy("");
    }
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    void run(preview === null);
  };
  const toMove = preview?.results.filter((r) => r.status === "would_move").length ?? 0;

  return (
    // biome-ignore lint/a11y/useKeyWithClickEvents: Esc closes the dialog natively
    <dialog
      ref={dialog}
      className="dialog dialog-md"
      aria-labelledby={`${id}-title`}
      onClose={onClose}
      onClick={(e) => {
        if (e.target === dialog.current && !busy) close(); // the backdrop
      }}
    >
      <DialogHeader
        id={`${id}-title`}
        title="Trocar ponte em lote"
        subtitle={response ? venueSummary(response) : undefined}
        onClose={close}
        disabled={busy !== ""}
      />
      {response ? (
        <div className="dialog-form">
          <div className="dialog-body">
            <Alert
              tone={response.results.some((r) => r.status === "refused") ? "warn" : "success"}
              title={venueSummary(response)}
            >
              Nada foi fechado, movido nem autorizado pela troca; o histórico de cada agente fica na
              conta de origem.
            </Alert>
            <VenueResults response={response} />
          </div>
          <div className="dialog-foot">
            <button type="button" className="btn btn-primary" onClick={close}>
              Concluir
            </button>
          </div>
        </div>
      ) : (
        <form className="dialog-form" onSubmit={submit} noValidate>
          <div className="dialog-body">
            <p className="dialog-lead">
              Cada agente é trocado como no formulário dele: só parado, sem posições, ordens
              pendentes nem operações de resultado incerto na conta atual (conferidas na conta), e
              com os ativos e o lote válidos no destino. <strong>Conferir</strong> mostra o que
              acontece com cada um sem mudar nada.
            </p>
            <div className="form-grid">
              <div className="field">
                <span className="field-label">Ponte</span>
                <Select
                  caption="Ponte"
                  value={form.exchange}
                  options={exchanges.map((e) => ({ value: e, label: exchangeLabel(e) }))}
                  onChange={(exchange) => change(withVenueExchange(form, exchange))}
                />
              </div>
              <div className="field" data-invalid={tried && errors.account ? "" : undefined}>
                <span className="field-label">Conta de destino</span>
                <Select
                  caption="Conta de destino"
                  value={form.accountID || null}
                  placeholder={
                    accountOptions.length === 0
                      ? `Nenhuma conta ${onExness ? "Exness" : "MT5"}`
                      : "Escolha a conta"
                  }
                  options={accountOptions}
                  onChange={(accountID) => set("accountID", accountID)}
                />
                {tried && errors.account && <span className="field-error">{errors.account}</span>}
              </div>
            </div>

            <fieldset
              className="venue-agents"
              data-invalid={tried && errors.agents ? "" : undefined}
            >
              <legend className="field-label">
                Agentes ({form.selected.length} de {agents.length})
              </legend>
              <div className="venue-agents-tools">
                <input
                  className="input"
                  type="search"
                  value={form.query}
                  placeholder="Buscar por nome, tipo, estratégia, ativo ou modelo"
                  aria-label="Buscar agentes"
                  onChange={(e) => setForm({ ...form, query: e.target.value })}
                />
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={shown.length === 0}
                  onClick={() => change(toggledAll(form, shown, !allShown))}
                >
                  {allShown ? "Desmarcar os mostrados" : "Marcar os mostrados"}
                </button>
              </div>
              <ul className="venue-agents-list">
                {shown.map((agent) => (
                  <li key={agent.name}>
                    <label className="hours-check">
                      <input
                        type="checkbox"
                        checked={form.selected.includes(agent.name)}
                        onChange={(e) => change(toggled(form, agent.name, e.target.checked))}
                      />
                      <span className="mono">{agent.name}</span>
                      <span className="field-hint">
                        {currentVenue(agent)} · {agent.mode}
                        {agent.enabled ? " · ligado" : ""}
                      </span>
                    </label>
                  </li>
                ))}
              </ul>
              {tried && errors.agents && <span className="field-error">{errors.agents}</span>}
            </fieldset>

            <fieldset className="agents-param-options">
              <legend className="sr-only">Opções</legend>
              <label className="hours-check">
                <input
                  type="checkbox"
                  checked={form.paper}
                  onChange={(e) => set("paper", e.target.checked)}
                />
                Colocar em paper (dados da ponte, execução simulada)
              </label>
              {onExness && (
                <label className="hours-check">
                  <input
                    type="checkbox"
                    checked={form.realAllowed}
                    onChange={(e) => set("realAllowed", e.target.checked)}
                  />
                  Permitir conta real (a metade dos agentes; a conta também precisa permitir)
                </label>
              )}
              <label className="hours-check">
                <input
                  type="checkbox"
                  checked={form.stopEnabled}
                  onChange={(e) =>
                    change({
                      ...form,
                      stopEnabled: e.target.checked,
                      enableAfter: e.target.checked && form.enableAfter,
                    })
                  }
                />
                Desligar antes os agentes ligados (e esperar que parem)
              </label>
              <label className="hours-check">
                <input
                  type="checkbox"
                  checked={form.enableAfter}
                  disabled={!form.stopEnabled}
                  onChange={(e) => set("enableAfter", e.target.checked)}
                />
                Religar depois os que foram desligados
              </label>
              {onExness && !form.paper && (
                <p className="field-hint">
                  Em live, só um agente por ativo em cada conta Exness: os demais do lote são
                  recusados.
                </p>
              )}
            </fieldset>
            <div className="field">
              <label className="field-label" htmlFor={`${id}-reason`}>
                Motivo (registrado)
              </label>
              <input
                id={`${id}-reason`}
                className="input"
                value={form.reason}
                placeholder="opcional"
                onChange={(e) => setForm({ ...form, reason: e.target.value })}
              />
            </div>

            {preview && (
              <>
                <Alert tone={toMove > 0 ? "info" : "warn"} title={venueSummary(preview)}>
                  Nada foi alterado. Confira as recusas abaixo; ao trocar, cada agente é conferido
                  de novo.
                </Alert>
                <VenueResults response={preview} />
              </>
            )}
            {error && (
              <Alert tone="error" title="A troca não foi feita">
                {error}
              </Alert>
            )}
          </div>
          <div className="dialog-foot">
            {busy && (
              <span className="dialog-foot-hint">
                {busy === "preview"
                  ? "Conferindo os agentes…"
                  : form.stopEnabled
                    ? "Desligando, conferindo e trocando…"
                    : "Conferindo e trocando…"}
              </span>
            )}
            <button type="button" className="btn" onClick={close} disabled={busy !== ""}>
              Cancelar
            </button>
            {preview ? (
              <button
                type="submit"
                className="btn btn-primary"
                disabled={busy !== "" || toMove === 0}
                title={toMove === 0 ? "Nenhum agente seria trocado" : undefined}
              >
                <Icon name="success" size={14} />
                {busy === "apply"
                  ? "Trocando…"
                  : `Trocar ${toMove === 1 ? "1 agente" : `${toMove} agentes`}`}
              </button>
            ) : (
              <button type="submit" className="btn btn-primary" disabled={busy !== ""}>
                <Icon name="search" size={14} />
                {busy === "preview" ? "Conferindo…" : "Conferir"}
              </button>
            )}
          </div>
        </form>
      )}
    </dialog>
  );
}

/** What was (or would be) done on each agent, the refused ones first. */
function VenueResults({ response }: { response: AgentsVenueResponse }) {
  return (
    <ul className="agents-param-results" aria-label="Resultado por agente">
      {sortedVenueResults(response.results).map((result) => (
        <li key={result.agent} className="agents-param-result">
          <span className="agents-param-agent mono" title={result.agent}>
            {result.agent}
          </span>
          <Outcome outcome={venueResultLabel(result)} />
        </li>
      ))}
    </ul>
  );
}

/** An outcome of an agent: its chip, and what it adds after it. */
function Outcome({ outcome }: { outcome: ResultLabel }) {
  return (
    <span className="agents-param-outcome">
      <span className={`status-chip ${outcome.tone}`}>{outcome.label}</span>
      {outcome.detail && <span className="agents-param-detail">{outcome.detail}</span>}
    </span>
  );
}
