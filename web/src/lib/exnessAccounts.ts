// The accounts of the Exness Trader API on the dashboard (Configurações ›
// Contas de negociação), the form that sets one and what a test of reads only
// told; and the venue of an agent (Ponte): MetaTrader 5 or the Exness API, the
// account it trades and how its connection stood.

import type {
  AgentVenue,
  ExnessAccountInfo,
  ExnessAccountRequest,
  ExnessAccountTest,
} from "../api/types";
import {
  ExchangeExness,
  ExchangeMT5,
  ExnessStepAccount,
  ExnessStepDiscovery,
  ExnessStepEnviron,
  ExnessStepKey,
  VenueConnectionFailed,
  VenueConnectionOK,
} from "../api/types";
import type { AccountLabel } from "./mt5Accounts";

/** The bridges an agent trades through, in the order the form offers them. */
export const exchanges = [ExchangeMT5, ExchangeExness] as const;

/** The name of a bridge on the dashboard. */
export function exchangeLabel(exchange: string | undefined): string {
  return exchange === ExchangeExness ? "Exness API" : "MetaTrader 5";
}

/** The form of an account of Exness, as typed: its private key written only. */
export interface ExnessForm {
  name: string;
  accountNumber: string;
  gateway: string;
  apiKey: string;
  privateKey: string;
  allowReal: boolean;
  readOnly: boolean;
  reason: string;
}

/** The fields of the form of an account of Exness. */
export type ExnessField = keyof ExnessForm;

/** The form of account, or of a new one: read-only until unchecked, as a safe start. */
export function exnessForm(account?: ExnessAccountInfo): ExnessForm {
  return {
    name: account?.name ?? "",
    accountNumber: account?.account_number ?? "",
    gateway: account?.gateway ?? "",
    apiKey: account?.api_key ?? "",
    privateKey: "",
    allowReal: account?.allow_real ?? false,
    readOnly: account?.read_only ?? true,
    reason: "",
  };
}

/** The Gateway as the controller keeps it: trimmed, without a trailing slash. */
export function gatewayOf(text: string): string {
  return text.trim().replace(/\/+$/, "");
}

/**
 * Why a private key is refused, null when its shape is taken: the 128
 * hexadecimal characters Exness generates (the seed, then the public half, the
 * controller checking that they match) or an unencrypted PKCS#8 PEM. Never
 * echoed in the message.
 */
export function privateKeyError(text: string): string | null {
  const key = text.trim();
  if (/^[0-9a-fA-F]{128}$/.test(key)) return null;
  if (/^-----BEGIN PRIVATE KEY-----[\s\S]+-----END PRIVATE KEY-----$/.test(key)) return null;
  if (/ENCRYPTED/.test(key)) return "Use a chave sem senha (PKCS#8 não cifrado).";
  return "Cole os 128 caracteres hexadecimais da chave Ed25519 gerada pela Exness, ou um PEM PKCS#8 (-----BEGIN PRIVATE KEY-----).";
}

/** Why the form of an account of Exness is refused, by field, as the controller checks it; {} when taken. */
export function exnessErrors(
  form: ExnessForm,
  creating: boolean,
): Partial<Record<ExnessField, string>> {
  const errors: Partial<Record<ExnessField, string>> = {};
  const name = form.name.trim();
  if (name === "" || [...name].length > 64 || /[\r\n]/.test(name)) {
    errors.name = "Use de 1 a 64 caracteres, numa linha só.";
  }
  if (!/^[1-9]\d{0,19}$/.test(form.accountNumber.trim())) {
    errors.accountNumber = "Use o número da conta de negociação, sem zeros à esquerda.";
  }
  if (!/^https:\/\/[^/?#@\s]+$/.test(gatewayOf(form.gateway))) {
    errors.gateway = "Use https://<host>, um dos DNS Hostnames da API Management da Exness.";
  }
  if (!/^exnsk-\S+$/.test(form.apiKey.trim())) {
    errors.apiKey = "Use o identificador da API Key como a Exness o mostra (exnsk-...).";
  }
  const key = form.privateKey.trim();
  if (creating && key === "") errors.privateKey = "Informe a chave privada da API Key.";
  else if (key !== "") {
    const error = privateKeyError(key);
    if (error) errors.privateKey = error;
  }
  return errors;
}

/** The request creating the account of the form, taken. */
export function exnessCreateRequest(form: ExnessForm): ExnessAccountRequest {
  return {
    name: form.name.trim(),
    account_number: form.accountNumber.trim(),
    gateway: gatewayOf(form.gateway),
    api_key: form.apiKey.trim(),
    private_key: form.privateKey.trim(),
    allow_real: form.allowReal,
    read_only: form.readOnly,
    reason: form.reason.trim() || undefined,
  };
}

/**
 * The request changing the account of the form from initial: the fields
 * changed only, the private key only when typed (empty, it is kept); null
 * for none.
 */
export function exnessUpdateRequest(
  initial: ExnessForm,
  form: ExnessForm,
): ExnessAccountRequest | null {
  const request: ExnessAccountRequest = {};
  if (form.name.trim() !== initial.name.trim()) request.name = form.name.trim();
  if (form.accountNumber.trim() !== initial.accountNumber.trim())
    request.account_number = form.accountNumber.trim();
  if (gatewayOf(form.gateway) !== gatewayOf(initial.gateway))
    request.gateway = gatewayOf(form.gateway);
  if (form.apiKey.trim() !== initial.apiKey.trim()) request.api_key = form.apiKey.trim();
  if (form.privateKey.trim() !== "") request.private_key = form.privateKey.trim();
  if (form.allowReal !== initial.allowReal) request.allow_real = form.allowReal;
  if (form.readOnly !== initial.readOnly) request.read_only = form.readOnly;
  if (Object.keys(request).length === 0) return null;
  if (form.reason.trim()) request.reason = form.reason.trim();
  return request;
}

/** Whether a change of request touches the access of an account: refused while one of its agents runs. */
export function changesAccess(request: ExnessAccountRequest): boolean {
  return (
    request.gateway !== undefined ||
    request.api_key !== undefined ||
    request.private_key !== undefined ||
    request.read_only !== undefined ||
    request.allow_real !== undefined ||
    request.account_number !== undefined
  );
}

/** The steps of a test of an account of Exness in words. */
export const exnessStepLabels: Record<string, string> = {
  [ExnessStepKey]: "Chave privada",
  [ExnessStepDiscovery]: "Descoberta do Access Point",
  [ExnessStepAccount]: "Identidade da conta",
  [ExnessStepEnviron]: "Ambiente (demo ou real)",
};

/** The title of the result of a test of an account of Exness. */
export function exnessTestTitle(test: ExnessAccountTest): string {
  if (test.ok) return "Leitura confirmada";
  const step = test.failed ? (exnessStepLabels[test.failed] ?? test.failed) : "";
  return step ? `O teste falhou em: ${step}` : "O teste falhou";
}

/**
 * How the connection of a venue stood when last checked (the test of an
 * account of Exness, the session of the terminal of an account of MT5):
 * confirmed, failed with why, or not tested yet.
 */
export function connectionLabel(venue: AgentVenue | undefined): AccountLabel {
  switch (venue?.connection) {
    case VenueConnectionOK:
      return { tone: "on", text: "Conexão confirmada" };
    case VenueConnectionFailed:
      return { tone: "error", text: venue.detail ? `Falha: ${venue.detail}` : "Falha na conexão" };
  }
  return { tone: "off", text: "Conexão não testada" };
}

/**
 * Where an agent trades, in a line: its bridge, the nickname of its account
 * ("sem conta" without one), its mode, and the account demo or real when
 * known, eg: "Exness API · Exness demo · live · demo".
 */
export function venueSummary(venue: AgentVenue | undefined): string {
  if (!venue) return "";
  const environment =
    venue.environment === "real" ? "conta real" : venue.environment === "demo" ? "demo" : "";
  return [exchangeLabel(venue.exchange), venue.account || "sem conta", venue.mode, environment]
    .filter(Boolean)
    .join(" · ");
}
