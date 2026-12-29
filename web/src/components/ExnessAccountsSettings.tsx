import { type FormEvent, useId, useState } from "react";
import {
  createExnessAccount,
  deleteExnessAccount,
  fetchExnessAccountEvents,
  fetchExnessAccountsPage,
  testExnessAccount,
  updateExnessAccount,
} from "../api/client";
import type { ExnessAccountInfo, ExnessAccountTest, MT5AccountEventInfo } from "../api/types";
import { PermMT5AccountsManage } from "../api/types";
import {
  changesAccess,
  type ExnessField,
  type ExnessForm,
  exnessCreateRequest,
  exnessErrors,
  exnessForm,
  exnessStepLabels,
  exnessTestTitle,
  exnessUpdateRequest,
} from "../lib/exnessAccounts";
import { formatTime } from "../lib/format";
import { type AccountLabel, agentsLabel, eventLabels, kindLabel } from "../lib/mt5Accounts";
import { searchNote } from "../lib/pagination";
import { useCan } from "./AccessContext";
import { AccountsGroupHead } from "./AccountsGroupHead";
import { ConfirmButton } from "./ConfirmButton";
import { Icon } from "./Icon";
import { ListPages } from "./Paginator";
import { SearchField } from "./SearchField";
import { Alert, EmptyState, Loading, Skeleton } from "./States";
import { Switch } from "./Switch";
import { usePagedList } from "./usePagedList";

/** How often the accounts are read again, in ms. */
const POLL = 15000;

/** The accounts, as a search counts them. */
const noun = { one: "conta", many: "contas", feminine: true };

/** The class of a status chip of tone. */
function chip(label: AccountLabel): string {
  return `status-chip ${label.tone === "error" ? "stopped" : label.tone === "off" ? "" : label.tone}`.trim();
}

/** How the last test of an account stood: confirmed, failed with why, or never tested. */
function checkLabel(account: ExnessAccountInfo): AccountLabel {
  if (!account.checked_at) return { tone: "off", text: "Não testada" };
  if (account.check_error) return { tone: "error", text: "Falha no último teste" };
  return { tone: "on", text: "Leitura confirmada" };
}

/** A field of the form of an account. */
function Field({
  id,
  label,
  value,
  onChange,
  error,
  hint,
  mono = false,
  inputMode,
  placeholder,
  disabled,
}: {
  id: string;
  label: string;
  value: string;
  onChange: (value: string) => void;
  error?: string;
  hint?: string;
  mono?: boolean;
  inputMode?: "numeric" | "url";
  placeholder?: string;
  disabled?: boolean;
}) {
  return (
    <div className="field" data-invalid={error ? "" : undefined}>
      <label className="field-label" htmlFor={id}>
        {label}
      </label>
      <input
        id={id}
        className={mono ? "input mono" : "input"}
        value={value}
        inputMode={inputMode}
        placeholder={placeholder}
        disabled={disabled}
        autoComplete="off"
        spellCheck={false}
        aria-invalid={error ? true : undefined}
        onChange={(e) => onChange(e.target.value)}
      />
      {(error || hint) && (
        <span className={error ? "field-error" : "field-hint"}>{error ?? hint}</span>
      )}
    </div>
  );
}

/**
 * The form of an account of the Exness API, new or changed: its nickname, its
 * trading account, the Gateway, the identifier of its API Key and its private
 * key (written only: empty on a change, it is kept), whether it is read-only
 * and whether a real account is allowed.
 */
function ExnessEditor({
  account,
  onDone,
  onCancel,
}: {
  account?: ExnessAccountInfo;
  onDone: (account: ExnessAccountInfo) => void;
  onCancel: () => void;
}) {
  const id = useId();
  const creating = !account;
  const [initial] = useState(() => exnessForm(account));
  const [form, setForm] = useState(initial);
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const errors = exnessErrors(form, creating);
  const set = <K extends ExnessField>(key: K, value: ExnessForm[K]) =>
    setForm((f) => ({ ...f, [key]: value }));
  const shown = (field: ExnessField) => (touched ? errors[field] : undefined);
  const update = account ? exnessUpdateRequest(initial, form) : null;
  const inUse = account && account.agents.length > 0 && update !== null && changesAccess(update);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    setTouched(true);
    if (Object.keys(errors).length > 0) return;
    const request = account ? update : exnessCreateRequest(form);
    if (!request) {
      onCancel();
      return;
    }
    setBusy(true);
    setError(null);
    (account ? updateExnessAccount(account.id, request) : createExnessAccount(request))
      .then((saved) => {
        setForm((f) => ({ ...f, privateKey: "" })); // never kept on the page
        onDone(saved);
      })
      .catch((err) => setError(err instanceof Error ? err.message : String(err)))
      .finally(() => setBusy(false));
  };

  return (
    <form className="mt5-editor" onSubmit={submit} noValidate>
      {error && <Alert tone="error">{error}</Alert>}
      <div className="form-grid">
        <Field
          id={`${id}-name`}
          label="Apelido"
          value={form.name}
          onChange={(v) => set("name", v)}
          error={shown("name")}
          placeholder="ex.: Exness demo"
          disabled={busy}
        />
        <Field
          id={`${id}-number`}
          label="Número da conta de negociação"
          value={form.accountNumber}
          onChange={(v) => set("accountNumber", v)}
          error={shown("accountNumber")}
          mono
          inputMode="numeric"
          placeholder="ex.: 12345678"
          disabled={busy}
        />
        <Field
          id={`${id}-gateway`}
          label="Gateway"
          value={form.gateway}
          onChange={(v) => set("gateway", v)}
          error={shown("gateway")}
          hint="Um dos DNS Hostnames da API Management da Exness, em https://."
          mono
          inputMode="url"
          placeholder="https://…"
          disabled={busy}
        />
        <Field
          id={`${id}-apikey`}
          label="Identificador da API Key"
          value={form.apiKey}
          onChange={(v) => set("apiKey", v)}
          error={shown("apiKey")}
          hint="O exnsk-… da key; não é segredo."
          mono
          placeholder="exnsk-…"
          disabled={busy}
        />
      </div>
      <div className="field" data-invalid={shown("privateKey") ? "" : undefined}>
        <label className="field-label" htmlFor={`${id}-key`}>
          Chave privada Ed25519
        </label>
        <textarea
          id={`${id}-key`}
          className="input mono secret-text"
          rows={3}
          value={form.privateKey}
          placeholder={
            creating
              ? "128 caracteres hexadecimais da Exness, ou um PEM PKCS#8"
              : account?.private_key_set
                ? "definida: deixe em branco para manter"
                : "não definida"
          }
          disabled={busy}
          autoComplete="off"
          spellCheck={false}
          aria-invalid={shown("privateKey") ? true : undefined}
          onChange={(e) => set("privateKey", e.target.value)}
        />
        <span className={shown("privateKey") ? "field-error" : "field-hint"}>
          {shown("privateKey") ??
            "Guardada cifrada e nunca exibida nem enviada ao navegador; a parte pública é conferida com a semente."}
        </span>
      </div>
      <div className="mt5-switches">
        <Switch
          label="Somente leitura"
          checked={form.readOnly}
          onChange={(v) => set("readOnly", v)}
          disabled={busy}
        />
        <p className="field-hint">
          Ligado, os agentes e o controller só leem a conta: nenhuma ordem é enviada (os agentes
          dela só rodam em paper).
        </p>
        <div className={form.allowReal ? "agent-real on" : "agent-real"}>
          <Switch
            label="Permitir conta real"
            checked={form.allowReal}
            onChange={(v) => set("allowReal", v)}
            disabled={busy}
          />
          <p className="field-hint">
            {form.allowReal
              ? "Atenção: uma conta real poderá ser operada, com dinheiro de verdade, e só pelos agentes que também tiverem “Permitir conta real”."
              : "Desligado, uma conta real é só lida: nenhuma ordem é enviada a ela."}
          </p>
        </div>
      </div>
      <Field
        id={`${id}-reason`}
        label="Motivo (registrado)"
        value={form.reason}
        onChange={(v) => set("reason", v)}
        placeholder="opcional"
        disabled={busy}
      />
      {inUse && (
        <Alert tone="warn" title="Conta em uso">
          Mudar o acesso, a chave ou as permissões de uma conta com agentes é recusado enquanto
          algum deles estiver em execução: pare-os antes.
        </Alert>
      )}
      <div className="daily-actions">
        <button type="button" className="btn" disabled={busy} onClick={onCancel}>
          Cancelar
        </button>
        <button type="submit" className="btn btn-primary" disabled={busy}>
          {busy ? "Salvando…" : creating ? "Adicionar conta" : "Salvar"}
        </button>
      </div>
    </form>
  );
}

/** The result of a test of an account: its steps, the first failing one with what to check. */
function TestResult({ test }: { test: ExnessAccountTest }) {
  return (
    <Alert tone={test.ok ? "info" : "error"} title={exnessTestTitle(test)}>
      <ol className="exness-steps">
        {test.steps.map((step) => (
          <li key={step.step} className={step.ok ? "ok" : "failed"}>
            <Icon name={step.ok ? "success" : "error"} size={14} />
            <span>
              <strong>{exnessStepLabels[step.step] ?? step.step}</strong>
              {step.detail ? ` — ${step.detail}` : ""}
            </span>
          </li>
        ))}
      </ol>
      {test.guidance && <p>{test.guidance}</p>}
      <p className="field-hint">{test.note}</p>
    </Alert>
  );
}

/** The last events of an account, never a secret. */
function Events({ events }: { events: MT5AccountEventInfo[] }) {
  if (events.length === 0) return <p className="field-hint">Nenhum evento.</p>;
  return (
    <ul className="exness-events">
      {events.map((e) => (
        <li key={`${e.at}-${e.kind}-${e.agent ?? ""}-${e.by}-${e.reason}`}>
          <span className="mono">{formatTime(e.at)}</span> · {eventLabels[e.kind] ?? e.kind}
          {e.agent ? ` · ${e.agent}` : ""}
          {e.by ? ` · por ${e.by}` : ""}
          {e.reason ? ` · ${e.reason}` : ""}
        </li>
      ))}
    </ul>
  );
}

/** The card of an account of the Exness API: how it stands, its agents and its actions. */
function ExnessCard({ account, onChange }: { account: ExnessAccountInfo; onChange: () => void }) {
  const manage = useCan(PermMT5AccountsManage);
  const [editing, setEditing] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [test, setTest] = useState<ExnessAccountTest | null>(null);
  const [events, setEvents] = useState<MT5AccountEventInfo[] | null>(null);
  const kind = kindLabel(account.kind);
  const check = checkLabel(account);
  const tone = check.tone === "on" ? "on" : check.tone === "error" ? "warn" : "";

  const run = (action: () => Promise<unknown>) => {
    setBusy(true);
    setError(null);
    action()
      .then(onChange)
      .catch((err) => setError(err instanceof Error ? err.message : String(err)))
      .finally(() => setBusy(false));
  };

  return (
    <article className={`card mt5-card ${tone}`.trim()} aria-label={`Conta Exness ${account.name}`}>
      <header className="mt5-card-head">
        <div className="mt5-card-title">
          <h3 className="card-title">{account.name}</h3>
          <span className="mono field-hint">conta {account.account_number} · Exness API</span>
        </div>
        <div className="mt5-card-chips">
          <span className={chip(kind)}>{kind.text}</span>
          {account.read_only && <span className="status-chip">Somente leitura</span>}
          <span className={chip(check)} title={account.check_error || check.text}>
            {check.text}
          </span>
        </div>
      </header>
      {error && <Alert tone="error">{error}</Alert>}
      {test && <TestResult test={test} />}
      {editing ? (
        <ExnessEditor
          account={account}
          onCancel={() => setEditing(false)}
          onDone={() => {
            setEditing(false);
            onChange();
          }}
        />
      ) : (
        <>
          <dl className="mt5-facts">
            <div>
              <dt>Gateway</dt>
              <dd className="mono">{account.gateway}</dd>
            </div>
            <div>
              <dt>API Key</dt>
              <dd className="mono">{account.api_key}</dd>
            </div>
            <div>
              <dt>Chave privada</dt>
              <dd>{account.private_key_set ? "definida (nunca exibida)" : "não definida"}</dd>
            </div>
            <div>
              <dt>Opções</dt>
              <dd>
                {[
                  account.allow_real ? "permite conta real" : "recusa conta real",
                  account.read_only ? "somente leitura" : "",
                ]
                  .filter(Boolean)
                  .join(" · ")}
              </dd>
            </div>
            <div>
              <dt>Agentes</dt>
              <dd>
                {account.agents.length > 0
                  ? `${agentsLabel(account.agents.length)}: ${account.agents.join(", ")}`
                  : agentsLabel(0)}
              </dd>
            </div>
            <div>
              <dt>Testada</dt>
              <dd>
                {account.checked_at
                  ? `${formatTime(account.checked_at)}${account.currency ? ` · ${account.currency}` : ""}`
                  : "ainda não testada"}
                {account.check_error ? ` · ${account.check_error}` : ""}
              </dd>
            </div>
          </dl>
          {events && <Events events={events} />}
          <div className="mt5-actions">
            {manage && (
              <button
                type="button"
                className="btn btn-sm"
                disabled={busy}
                title="Só leituras: descoberta do Access Point, identidade da conta e ambiente. Nenhuma ordem."
                onClick={() => {
                  setBusy(true);
                  setError(null);
                  testExnessAccount(account.id)
                    .then((result) => {
                      setTest(result);
                      onChange();
                    })
                    .catch((err) => setError(err instanceof Error ? err.message : String(err)))
                    .finally(() => setBusy(false));
                }}
              >
                <Icon name="success" size={14} /> Testar conexão
              </button>
            )}
            <button
              type="button"
              className="btn btn-sm"
              disabled={busy}
              aria-expanded={events !== null}
              onClick={() => {
                if (events) {
                  setEvents(null);
                  return;
                }
                fetchExnessAccountEvents(account.id)
                  .then((r) => setEvents(r.events))
                  .catch((err) => setError(err instanceof Error ? err.message : String(err)));
              }}
            >
              {events ? "Ocultar histórico" : "Histórico"}
            </button>
            {manage && (
              <>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={busy}
                  onClick={() => setEditing(true)}
                >
                  <Icon name="edit" size={14} /> Editar
                </button>
                <ConfirmButton
                  label="Excluir"
                  question="Excluir a conta? O histórico dela é mantido."
                  disabled={busy || account.agents.length > 0}
                  title={
                    account.agents.length > 0 ? "Associe os agentes a outra conta antes" : undefined
                  }
                  onConfirm={() => run(() => deleteExnessAccount(account.id))}
                />
              </>
            )}
          </div>
        </>
      )}
    </article>
  );
}

/**
 * The accounts of the Exness API: each with its trading account, Gateway, API
 * Key and private key (encrypted, never shown), reached directly by the
 * controller and the agents, without MetaTrader 5; tested with reads only.
 */
export function ExnessAccountsSettings({ headingId }: { headingId: string }) {
  const manage = useCan(PermMT5AccountsManage);
  const [adding, setAdding] = useState(false);
  const list = usePagedList(
    (params, signal) =>
      fetchExnessAccountsPage(params, signal).then((r) => ({ rows: r.accounts, page: r })),
    { poll: POLL },
  );
  const listID = useId();
  const load = list.reload;

  return (
    <>
      <AccountsGroupHead
        id={headingId}
        title="Exness API"
        description="Conexão direta com a API da Exness, sem MT5, Wine nem Python: os agentes desta conta assinam as requisições com a chave dela. Testar conexão só faz leituras."
        actions={
          manage &&
          !adding && (
            <button type="button" className="btn btn-primary" onClick={() => setAdding(true)}>
              <Icon name="plus" size={16} /> Nova conta Exness
            </button>
          )
        }
      />
      {list.error && <Alert tone="error">Não foi possível carregar as contas: {list.error}</Alert>}
      {adding && (
        <section className="card" aria-label="Nova conta Exness">
          <h2 className="card-title">Nova conta Exness</h2>
          <ExnessEditor
            onCancel={() => setAdding(false)}
            onDone={() => {
              setAdding(false);
              load();
            }}
          />
        </section>
      )}
      {!list.rows || !list.info ? (
        list.error ? null : (
          <Loading label="Carregando…">
            <Skeleton height={120} />
          </Loading>
        )
      ) : list.info.total === 0 && list.search === "" ? (
        <EmptyState icon="key" title="Nenhuma conta Exness ainda">
          Adicione uma conta com a API Key (escopo Trading) e associe os agentes a ela.
        </EmptyState>
      ) : (
        <div className="list-stack">
          <SearchField
            value={list.query}
            onChange={list.setQuery}
            label="Buscar contas Exness"
            placeholder="Buscar por apelido, número ou agente"
            controls={listID}
            note={searchNote(list.info.total, list.search, noun)}
          />
          {list.rows.length > 0 && (
            <div className="mt5-list" id={listID}>
              {list.rows.map((account) => (
                <ExnessCard key={account.id} account={account} onChange={load} />
              ))}
            </div>
          )}
          <ListPages info={list.info} onPage={list.setPage} />
        </div>
      )}
    </>
  );
}
