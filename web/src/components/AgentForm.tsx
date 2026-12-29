import { type FormEvent, type ReactNode, useEffect, useId, useRef, useState } from "react";
import {
  createAgent,
  fetchExnessAccounts,
  fetchMT5Accounts,
  updateAgentSettings,
} from "../api/client";
import type { AgentSettings, ExnessAccountInfo, MT5AccountInfo, PromptInfo } from "../api/types";
import { ExchangeExness } from "../api/types";
import { exchangeLabel, exchanges } from "../lib/exnessAccounts";
import { kindLabel } from "../lib/mt5Accounts";
import {
  type AgentFormField,
  type AgentFormValues,
  agentCreateRequest,
  agentFormErrors,
  agentFormValues,
  agentKindLabel,
  agentKinds,
  agentUpdateRequest,
  llmProviders,
  maxComment,
  type ParamRow,
  reanalysisHint,
  reasoningEfforts,
  tradePanelHint,
  withExchange,
} from "../lib/settings";
import { DialogHeader } from "./Dialog";
import { Icon } from "./Icon";
import { Select, type SelectOption } from "./Select";
import { Alert } from "./States";
import { Switch } from "./Switch";

interface Props {
  /** The agent edited, null for a new one. */
  agent: AgentSettings | null;
  prompts: PromptInfo[];
  /** Called with the agent saved, created or changed. */
  onSaved: (agent: AgentSettings) => void;
  onClose: () => void;
}

/** A field of the form typed as text. */
type TextFieldName = {
  [K in AgentFormField]: AgentFormValues[K] extends string ? K : never;
}[AgentFormField];

const kindOptions: SelectOption[] = agentKinds.map((kind) => ({
  value: kind,
  label: agentKindLabel(kind),
  hint: kind,
}));

const modeOptions: SelectOption[] = [
  { value: "live", label: "live", hint: "na conta da ponte" },
  { value: "paper", label: "paper", hint: "carteira simulada" },
];

const exchangeOptions: SelectOption[] = exchanges.map((exchange) => ({
  value: exchange,
  label: exchangeLabel(exchange),
  hint: exchange === ExchangeExness ? "direto pela API" : "pela bridge do terminal",
}));

const providerLabels: Record<string, string> = { openai: "OpenAI", anthropic: "Anthropic" };

const providerOptions: SelectOption[] = llmProviders.map((provider) => ({
  value: provider,
  label: providerLabels[provider] ?? provider,
}));

const effortOptions: SelectOption[] = [
  { value: "", label: "—", hint: "padrão do modelo" },
  ...reasoningEfforts.map((effort) =>
    effort === "none"
      ? { value: effort, label: effort, hint: "sem raciocínio" }
      : { value: effort, label: effort },
  ),
];

/** A model of each provider, the example of the field of the model. */
const modelExamples: Record<string, string> = { openai: "gpt-5", anthropic: "claude-sonnet-5" };

/**
 * Creates or edits an agent in a modal dialog: its settings, its MT5 account,
 * the language model of an LLM agent and its params, and for a new one its
 * switches, its prompt and its secrets, which its card changes afterwards.
 * The form is checked as the controller checks it before it is sent, the
 * refusals of the controller shown; an edit sends the fields changed only,
 * and applies to a running agent once it is restarted.
 */
export function AgentForm({ agent, prompts, onSaved, onClose }: Props) {
  const dialog = useRef<HTMLDialogElement>(null);
  const formId = useId();
  const creating = agent === null;
  const [initial] = useState(() => agentFormValues(agent ?? undefined));
  const [values, setValues] = useState(initial);
  const [touched, setTouched] = useState<ReadonlySet<string>>(() => new Set());
  const [tried, setTried] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // the accounts an agent may trade, of each bridge, see Configurações > Contas de negociação
  const [mt5Accounts, setMT5Accounts] = useState<MT5AccountInfo[]>([]);
  const [exnessAccounts, setExnessAccounts] = useState<ExnessAccountInfo[]>([]);
  useEffect(() => {
    const controller = new AbortController();
    fetchMT5Accounts(controller.signal)
      .then((response) => setMT5Accounts(response.accounts))
      .catch(() => {
        // without them, the agent keeps the bridge of its own settings
      });
    fetchExnessAccounts(controller.signal)
      .then((response) => setExnessAccounts(response.accounts))
      .catch(() => {
        // without them, no account of Exness offered
      });
    return () => controller.abort();
  }, []);
  const nextRow = useRef(initial.params.length);

  useEffect(() => {
    const element = dialog.current;
    if (!element || element.open) return;
    element.showModal();
    // a new agent starts by its name; an edit by the close button, as the dialog does
    if (creating) element.querySelector("input")?.focus();
  }, [creating]);

  const close = () => dialog.current?.close();
  const errors = agentFormErrors(values, creating);
  const invalid = Object.keys(errors).length > 0;
  const llm = values.kind === "llm";
  const paper = values.mode === "paper";
  const onExness = values.exchange === ExchangeExness;
  const exnessAccount = exnessAccounts.find((a) => String(a.id) === values.exnessAccountID);
  const venueMoved =
    !creating &&
    (values.exchange !== initial.exchange ||
      values.mt5AccountID !== initial.mt5AccountID ||
      values.exnessAccountID !== initial.exnessAccountID);

  const set = <K extends keyof AgentFormValues>(field: K, value: AgentFormValues[K]) =>
    setValues((v) => ({ ...v, [field]: value }));
  // a press in progress: the field it leaves shows its error once the press
  // ends, as the layout moving under the pointer would lose its click, eg: of a
  // select below the field, or of the submit button
  const pressing = useRef(false);
  useEffect(() => {
    const down = () => {
      pressing.current = true;
    };
    const up = () => {
      pressing.current = false;
    };
    document.addEventListener("pointerdown", down, true);
    document.addEventListener("pointerup", up, true);
    document.addEventListener("pointercancel", up, true);
    return () => {
      document.removeEventListener("pointerdown", down, true);
      document.removeEventListener("pointerup", up, true);
      document.removeEventListener("pointercancel", up, true);
    };
  }, []);
  const touch = (name: string) => () => {
    const mark = () => setTouched((t) => (t.has(name) ? t : new Set(t).add(name)));
    if (!pressing.current) {
      mark();
      return;
    }
    // after the click of the press, which follows its pointerup
    const ended = new AbortController();
    const later = () => {
      ended.abort();
      window.setTimeout(mark, 0);
    };
    document.addEventListener("pointerup", later, { signal: ended.signal });
    document.addEventListener("pointercancel", later, { signal: ended.signal });
  };
  /** The error of a field, shown once it is left or the form sent. */
  const errorOf = (field: AgentFormField) =>
    tried || touched.has(field) ? errors[field] : undefined;
  /** The props of the text field of field. */
  const text = (field: TextFieldName) => ({
    value: values[field],
    error: errorOf(field),
    onChange: (value: string) => set(field, value),
    onBlur: touch(field),
  });

  const paramId = (row: ParamRow) => `${formId}-param-${row.id}`;
  const setRow = (id: number, change: Partial<ParamRow>) =>
    setValues((v) => ({
      ...v,
      params: v.params.map((row) => (row.id === id ? { ...row, ...change } : row)),
    }));
  const addRow = () => {
    const row = { id: nextRow.current++, key: "", value: "" };
    setValues((v) => ({ ...v, params: [...v.params, row] }));
    requestAnimationFrame(() => document.getElementById(paramId(row))?.focus());
  };
  const removeRow = (id: number) =>
    setValues((v) => ({ ...v, params: v.params.filter((row) => row.id !== id) }));

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (busy) return;
    setError(null);
    if (invalid) {
      setTried(true);
      const form = event.currentTarget;
      // the first field refused, once its error is shown
      requestAnimationFrame(() =>
        form.querySelector<HTMLElement>("[data-invalid] input, [data-invalid] button")?.focus(),
      );
      return;
    }
    const update = agent ? agentUpdateRequest(initial, values) : null;
    if (agent && update === null) {
      close(); // nothing changed
      return;
    }
    setBusy(true);
    try {
      const saved =
        agent && update
          ? await updateAgentSettings(agent.name, update)
          : await createAgent(agentCreateRequest(values));
      onSaved(saved);
      close();
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setBusy(false);
    }
  };

  const promptOptions: SelectOption[] = [
    { value: "", label: "default (embutido)" },
    ...prompts.map((p) => ({ value: String(p.id), label: p.name, hint: `v${p.version}` })),
  ];
  const channelsTitle = paper ? "Em paper, fica sempre ligado" : undefined;
  const addressMoved = agent?.running && values.apiAddress.trim() !== initial.apiAddress.trim();
  const action = creating ? "Criar agente" : "Salvar";

  return (
    // biome-ignore lint/a11y/useKeyWithClickEvents: Esc closes the dialog natively
    <dialog
      ref={dialog}
      className="dialog dialog-lg"
      aria-labelledby={`${formId}-title`}
      onClose={onClose}
      onCancel={(e) => {
        if (busy) e.preventDefault(); // Esc waits for the answer
      }}
      onClick={(e) => {
        // the backdrop, unless something was typed
        if (e.target !== dialog.current || busy) return;
        if (JSON.stringify(values) === JSON.stringify(initial)) close();
      }}
    >
      <DialogHeader
        id={`${formId}-title`}
        title={agent ? `Editar ${agent.name}` : "Novo agente"}
        subtitle={agent ? agentKindLabel(agent.kind) : undefined}
        onClose={close}
        disabled={busy}
      />
      <form className="dialog-form" onSubmit={submit} noValidate>
        <div className="dialog-body">
          {agent?.running && (
            <Alert tone="warn">
              O agente está em execução: as alterações valem depois de reiniciá-lo (botão Reiniciar
              do card). Desligar “Iniciado pelo controller” o para na hora.
            </Alert>
          )}

          <Section title="Geral" disabled={busy}>
            <div className="form-grid">
              {creating && (
                <>
                  <TextField
                    label="Nome"
                    {...text("name")}
                    onChange={(name) => set("name", name.trim())}
                    mono
                    placeholder="ex.: gold-trend"
                    hint="Não muda depois de criado."
                  />
                  <SelectField
                    label="Tipo"
                    value={values.kind}
                    options={kindOptions}
                    error={errorOf("kind")}
                    hint="Não muda depois de criado."
                    onChange={(kind) => set("kind", kind)}
                  />
                </>
              )}
              <SelectField
                label="Modo"
                value={values.mode}
                options={modeOptions}
                error={errorOf("mode")}
                onChange={(mode) => set("mode", mode)}
              />
              <TextField
                label="Endereço da API"
                {...text("apiAddress")}
                mono
                placeholder="ex.: localhost:5580"
                hint={
                  addressMoved ? (
                    <span className="msg msg-warn">
                      O painel passa a usar o novo endereço na hora; o agente, só depois de
                      reiniciado.
                    </span>
                  ) : (
                    "host:porta da API do agente, único por agente e no loopback (localhost, 127.0.0.1 ou [::1])."
                  )
                }
              />
            </div>
            <div className="switch-list">
              {creating && (
                <Switch
                  label="Ligado"
                  checked={values.enabled}
                  title="O controller inicia o agente assim que ele for criado"
                  onChange={(enabled) => set("enabled", enabled)}
                />
              )}
              <Switch
                label="Iniciado pelo controller"
                checked={values.launched}
                title="Ligado, o controller roda o processo do agente; desligado, ele roda à parte"
                onChange={(launched) => set("launched", launched)}
              />
              <Switch
                label="Reiniciar se cair"
                checked={values.restart}
                title="Ligado, o controller inicia o agente de novo quando o processo sai, com as configurações da última inicialização e os segredos atuais; desligado, o agente fica parado até ser reiniciado (ou até o controller reiniciar)"
                onChange={(restart) => set("restart", restart)}
              />
              {creating && (
                <>
                  <Switch
                    label="Painel de trading"
                    checked={paper || values.tradePanel}
                    disabled={paper}
                    title={channelsTitle ?? tradePanelHint}
                    onChange={(tradePanel) => set("tradePanel", tradePanel)}
                  />
                  <Switch
                    label="Controle via Telegram"
                    checked={paper || values.telegramControl}
                    disabled={paper}
                    title={channelsTitle}
                    onChange={(telegramControl) => set("telegramControl", telegramControl)}
                  />
                  {llm && (
                    <Switch
                      label="Permitir reanálise"
                      checked={values.reanalysis}
                      title={reanalysisHint}
                      onChange={(reanalysis) => set("reanalysis", reanalysis)}
                    />
                  )}
                </>
              )}
            </div>
            {creating &&
              values.enabled &&
              values.launched &&
              (paper ? (
                <p className="field-hint">O agente inicia assim que for criado.</p>
              ) : (
                <Alert tone="warn">
                  Em live, o agente inicia assim que for criado e já opera a conta da ponte
                  escolhida.
                </Alert>
              ))}
          </Section>

          <Section
            title="Ponte e conta"
            disabled={busy}
            hint={
              onExness
                ? "Na Exness API as posições não trazem magic: o XTrader registra as de cada agente e só opera as dele. Dois agentes ligados em live no mesmo ativo da mesma conta são recusados."
                : "Agentes da mesma conta precisam de comentários (ou magics) diferentes: cada um só opera as posições do próprio magic. Dois agentes ligados em live na mesma bridge, com o mesmo magic e um ativo em comum, são recusados."
            }
          >
            {venueMoved && (
              <Alert tone="warn">
                Trocar a ponte ou a conta exige o agente parado e sem posições, ordens pendentes ou
                operações de resultado incerto na conta atual. Nada é fechado nem transferido: o
                histórico fica na conta de origem.
              </Alert>
            )}
            <div className="form-grid">
              <SelectField
                label="Ponte"
                value={values.exchange}
                options={exchangeOptions}
                onChange={(exchange) => setValues((v) => withExchange(v, exchange))}
                hint="Trocar a ponte limpa a conta escolhida da outra ponte."
              />
              {onExness ? (
                <SelectField
                  label="Conta"
                  value={values.exnessAccountID}
                  error={errorOf("exnessAccountID")}
                  options={[
                    { value: "", label: "Escolha a conta Exness" },
                    ...exnessAccounts.map((account) => ({
                      value: String(account.id),
                      label: account.name,
                      hint: [
                        account.account_number,
                        kindLabel(account.kind).text,
                        account.read_only ? "somente leitura" : "",
                      ]
                        .filter(Boolean)
                        .join(" · "),
                    })),
                  ]}
                  onChange={(value) => set("exnessAccountID", value)}
                  hint={
                    exnessAccounts.length === 0
                      ? "Nenhuma conta Exness: adicione em Configurações › Contas de negociação."
                      : "O acesso e a chave vêm da conta (Configurações › Contas de negociação)."
                  }
                />
              ) : (
                <SelectField
                  label="Conta"
                  value={values.mt5AccountID}
                  options={[
                    { value: "", label: "Nenhuma: bridge informada no agente" },
                    ...mt5Accounts.map((account) => ({
                      value: String(account.id),
                      label: account.name,
                      hint: `${account.login}${account.active ? "" : " · inativa"}`,
                    })),
                  ]}
                  onChange={(value) => set("mt5AccountID", value)}
                  hint="A bridge e o token vêm da conta (Configurações › Contas de negociação)."
                />
              )}
              {!onExness && values.mt5AccountID === "" && (
                <TextField
                  label="URL da bridge"
                  {...text("bridgeURL")}
                  mono
                  inputMode="url"
                  placeholder="http://mt5:18812"
                />
              )}
              {!onExness && creating && values.mt5AccountID === "" && (
                <TextField
                  label="Token da bridge"
                  {...text("bridgeToken")}
                  type="password"
                  placeholder="opcional"
                  hint="Dá para definir depois, no card."
                />
              )}
              {!onExness && (
                <>
                  <TextField
                    label="Magic"
                    {...text("magic")}
                    mono
                    inputMode="numeric"
                    placeholder="opcional"
                    hint="Em branco, um hash do comentário."
                  />
                  <TextField
                    label="Comentário"
                    {...text("comment")}
                    mono
                    maxLength={maxComment}
                    placeholder="opcional"
                    hint={`Até ${maxComment} caracteres; em branco, nb: e a estratégia (ex.: nb:llm).`}
                  />
                </>
              )}
            </div>
            {onExness && exnessAccount?.read_only && (
              <p className="field-hint">
                A conta é somente leitura: o agente só roda em paper (dados da Exness, execução
                simulada).
              </p>
            )}
            {onExness ? (
              <div className={values.exnessRealAllowed ? "agent-real on" : "agent-real"}>
                <Switch
                  label="Permitir conta real"
                  checked={values.exnessRealAllowed}
                  onChange={(real) => set("exnessRealAllowed", real)}
                />
                <p className="field-hint">
                  {values.exnessRealAllowed
                    ? exnessAccount && !exnessAccount.allow_real
                      ? "A conta não permite conta real: as duas autorizações são necessárias, então o agente continua só em demo."
                      : "Atenção: com a conta também autorizada, o agente poderá operar uma conta real, com dinheiro de verdade."
                    : "Desligado, o agente só opera conta demo: numa conta real, ele se recusa a operar."}
                </p>
              </div>
            ) : (
              <div className={values.realAllowed ? "agent-real on" : "agent-real"}>
                <Switch
                  label="Permitir conta real"
                  checked={values.realAllowed}
                  onChange={(realAllowed) => set("realAllowed", realAllowed)}
                />
                <p className="field-hint">
                  {values.realAllowed
                    ? "Atenção: o agente poderá operar uma conta real, com dinheiro de verdade."
                    : "Desligado, o agente só opera conta demo: numa conta real, ele se recusa a iniciar."}
                </p>
              </div>
            )}
          </Section>

          {llm && (
            <Section title="Modelo" disabled={busy}>
              <div className="form-grid">
                <SelectField
                  label="Provedor"
                  value={values.provider}
                  options={providerOptions}
                  error={errorOf("provider")}
                  onChange={(provider) => set("provider", provider)}
                />
                <TextField
                  label="Modelo"
                  {...text("model")}
                  mono
                  placeholder={`ex.: ${modelExamples[values.provider] ?? modelExamples.openai}`}
                />
                <TextField
                  label="URL base"
                  {...text("baseURL")}
                  mono
                  inputMode="url"
                  placeholder="opcional"
                  hint="Ex.: um proxy; em branco, a API do provedor."
                />
                <SelectField
                  label="Esforço de raciocínio"
                  value={values.reasoningEffort}
                  options={effortOptions}
                  hint={values.provider === "anthropic" ? "Ignorado pela Anthropic." : undefined}
                  onChange={(effort) => set("reasoningEffort", effort)}
                />
                <TextField
                  label="Máximo de tokens"
                  {...text("maxTokens")}
                  mono
                  inputMode="numeric"
                  placeholder="opcional"
                  hint="Por resposta, contando o raciocínio; em branco, 4096."
                />
                {creating && (
                  <>
                    <SelectField
                      label="Prompt"
                      value={values.promptID}
                      options={promptOptions}
                      hint="Dá para trocar depois, no card, sem reiniciar."
                      onChange={(promptID) => set("promptID", promptID)}
                    />
                    <TextField
                      label="Chave da API do LLM"
                      {...text("llmAPIKey")}
                      type="password"
                      placeholder="opcional"
                      hint="Dá para definir depois, no card."
                    />
                  </>
                )}
              </div>
            </Section>
          )}

          <Section
            title="Parâmetros"
            disabled={busy}
            hint={
              <>
                Flags do agente sem campo próprio, pelo nome sem o traço, ex.:{" "}
                <code>pair = XAUUSDm</code>, <code>lot = 0.01</code>, <code>timeframe = 15m</code>.
                Nas listas, separe os itens com <code>;</code>, ex.:{" "}
                <code>pair = BTCUSDm;XAUUSDm</code> e o lote de cada ativo,{" "}
                <code>lot = BTCUSDm=0.01;XAUUSDm=0.02</code>. Decimais com ponto (
                <code>lot = 0.05</code>): um lote com vírgula, como <code>1,5</code>, é recusado. No
                agente LLM, o lote e os mercados correlacionados vão sempre por ativo, ex.:{" "}
                <code>llm-correlated = BTCUSDm=DXYm+XAUUSDm;XAUUSDm=DXYm+USTECm</code>, e o
                intervalo entre as consultas ao LLM é obrigatório, ex.:{" "}
                <code>llm-consult-interval = 5m</code> (pelo relógio, nunca no fechamento do
                candle); não confundir com <code>llm-timeout</code>, o tempo máximo de uma resposta.
              </>
            }
          >
            {values.params.length > 0 && (
              <div className="agent-params">
                {values.params.map((row, index) => {
                  const rowError =
                    tried || touched.has(paramId(row)) ? errors.params?.[row.id] : undefined;
                  return (
                    <div
                      key={row.id}
                      className="agent-param"
                      data-invalid={rowError ? "" : undefined}
                    >
                      <input
                        id={paramId(row)}
                        className="input mono"
                        aria-label={`Nome do parâmetro ${index + 1}`}
                        aria-invalid={rowError ? true : undefined}
                        aria-describedby={rowError ? `${paramId(row)}-error` : undefined}
                        placeholder="nome"
                        value={row.key}
                        autoCapitalize="none"
                        autoComplete="off"
                        spellCheck={false}
                        onChange={(e) => setRow(row.id, { key: e.target.value })}
                        onBlur={touch(paramId(row))}
                      />
                      <span className="agent-param-eq" aria-hidden="true">
                        =
                      </span>
                      <input
                        className="input mono"
                        aria-label={`Valor do parâmetro ${index + 1}`}
                        aria-invalid={rowError ? true : undefined}
                        aria-describedby={rowError ? `${paramId(row)}-error` : undefined}
                        placeholder="valor"
                        value={row.value}
                        autoCapitalize="none"
                        autoComplete="off"
                        spellCheck={false}
                        onChange={(e) => setRow(row.id, { value: e.target.value })}
                        onBlur={touch(paramId(row))}
                      />
                      <button
                        type="button"
                        className="btn btn-sm btn-ghost btn-icon"
                        aria-label={`Remover o parâmetro ${row.key.trim() || index + 1}`}
                        title="Remover"
                        onClick={() => removeRow(row.id)}
                      >
                        <Icon name="trash" size={15} />
                      </button>
                      {rowError && (
                        <span id={`${paramId(row)}-error`} className="field-error">
                          {rowError}
                        </span>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
            <div>
              <button type="button" className="btn btn-sm" onClick={addRow}>
                <Icon name="plus" size={14} />
                Adicionar parâmetro
              </button>
            </div>
          </Section>

          {error && (
            <Alert tone="error" title="Não foi possível salvar o agente">
              {error}
            </Alert>
          )}
        </div>
        <div className="dialog-foot">
          {tried && invalid && (
            <p className="msg msg-error dialog-foot-hint" role="alert">
              Corrija os campos destacados.
            </p>
          )}
          <button type="button" className="btn" onClick={close} disabled={busy}>
            Cancelar
          </button>
          <button type="submit" className="btn btn-primary" disabled={busy}>
            {busy ? "Salvando…" : action}
          </button>
        </div>
      </form>
    </dialog>
  );
}

/** A section of the form, disabled while it is sent. */
function Section({
  title,
  hint,
  disabled,
  children,
}: {
  title: string;
  hint?: ReactNode;
  disabled: boolean;
  children: ReactNode;
}) {
  return (
    <fieldset className="form-section" disabled={disabled}>
      <legend>{title}</legend>
      {hint && <p className="field-hint">{hint}</p>}
      {children}
    </fieldset>
  );
}

interface TextFieldProps {
  label: string;
  value: string;
  onChange: (value: string) => void;
  onBlur?: () => void;
  /** Why the value is refused, shown below it. */
  error?: string;
  /** Below the field, eg: what it means left blank. */
  hint?: ReactNode;
  mono?: boolean;
  type?: "text" | "password";
  placeholder?: string;
  inputMode?: "text" | "numeric" | "url";
  maxLength?: number;
}

/** A field of text with its label, its hint and its error, which describe it. */
function TextField({
  label,
  value,
  onChange,
  onBlur,
  error,
  hint,
  mono = false,
  type = "text",
  placeholder,
  inputMode,
  maxLength,
}: TextFieldProps) {
  const id = useId();
  const described = [hint ? `${id}-hint` : "", error ? `${id}-error` : ""].filter(Boolean);
  return (
    <div className="field" data-invalid={error ? "" : undefined}>
      <label className="field-label" htmlFor={id}>
        {label}
      </label>
      <input
        id={id}
        type={type}
        className={mono ? "input mono" : "input"}
        value={value}
        placeholder={placeholder}
        inputMode={inputMode}
        maxLength={maxLength}
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
        aria-invalid={error ? true : undefined}
        aria-describedby={described.length > 0 ? described.join(" ") : undefined}
        onChange={(e) => onChange(e.target.value)}
        onBlur={onBlur}
      />
      {hint && (
        <span id={`${id}-hint`} className="field-hint">
          {hint}
        </span>
      )}
      {error && (
        <span id={`${id}-error`} className="field-error">
          {error}
        </span>
      )}
    </div>
  );
}

/** A select with its label, its hint and its error. */
function SelectField({
  label,
  value,
  options,
  onChange,
  error,
  hint,
}: {
  label: string;
  value: string;
  options: SelectOption[];
  onChange: (value: string) => void;
  error?: string;
  hint?: ReactNode;
}) {
  return (
    <div className="field" data-invalid={error ? "" : undefined}>
      <span className="field-label">{label}</span>
      <Select
        caption={label}
        value={value}
        options={options}
        placeholder="Escolha"
        onChange={onChange}
      />
      {hint && <span className="field-hint">{hint}</span>}
      {error && <span className="field-error">{error}</span>}
    </div>
  );
}
