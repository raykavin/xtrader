import { describe, expect, it } from "vitest";
import type { AgentVenue, ExnessAccountInfo, ExnessAccountTest } from "../api/types";
import {
  changesAccess,
  connectionLabel,
  exchangeLabel,
  exnessCreateRequest,
  exnessErrors,
  exnessForm,
  exnessTestTitle,
  exnessUpdateRequest,
  gatewayOf,
  privateKeyError,
  venueSummary,
} from "./exnessAccounts";

const hexKey =
  "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60" +
  "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a";

const account: ExnessAccountInfo = {
  id: 7,
  name: "Exness demo",
  account_number: "123456",
  gateway: "https://gateway.exness.test",
  api_key: "exnsk-synthetic-example",
  allow_real: false,
  read_only: true,
  private_key_set: true,
  agents: [],
  updated_at: 0,
};

describe("the form of an account of Exness", () => {
  const typed = {
    ...exnessForm(),
    name: "Exness demo",
    accountNumber: "123456",
    gateway: "https://gateway.exness.test/",
    apiKey: "exnsk-synthetic-example",
    privateKey: hexKey,
  };

  it("starts a new account read-only, a safe start", () => {
    expect(exnessForm().readOnly).toBe(true);
    expect(exnessForm({ ...account, read_only: false }).readOnly).toBe(false);
  });

  it("checks every field as the controller does, the private key required for a new one", () => {
    expect(exnessErrors(typed, true)).toEqual({});
    const errors = exnessErrors(
      {
        ...typed,
        name: "",
        accountNumber: "0123",
        gateway: "http://x",
        apiKey: "key",
        privateKey: "",
      },
      true,
    );
    expect(Object.keys(errors).sort()).toEqual(
      ["accountNumber", "apiKey", "gateway", "name", "privateKey"].sort(),
    );
    expect(exnessErrors({ ...typed, privateKey: "" }, false).privateKey).toBeUndefined();
    expect(exnessErrors({ ...typed, gateway: "https://host/path" }, true).gateway).toBeDefined();
  });

  it("takes the private key of Exness or a PKCS#8 PEM, never echoing it", () => {
    expect(privateKeyError(hexKey)).toBeNull();
    expect(
      privateKeyError(
        "-----BEGIN PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEIJ1hsZ3v/VpguoRK9JLsLMREScVpezJpGXA7rAMcrn9g\n-----END PRIVATE KEY-----",
      ),
    ).toBeNull();
    const refused = privateKeyError(hexKey.slice(0, 64));
    expect(refused).not.toBeNull();
    expect(refused).not.toContain(hexKey.slice(0, 16));
    expect(privateKeyError("-----BEGIN ENCRYPTED PRIVATE KEY-----")).toContain("sem senha");
  });

  it("creates an account with its key, the Gateway without a trailing slash", () => {
    expect(exnessCreateRequest(typed)).toEqual({
      name: "Exness demo",
      account_number: "123456",
      gateway: "https://gateway.exness.test",
      api_key: "exnsk-synthetic-example",
      private_key: hexKey,
      allow_real: false,
      read_only: true,
      reason: undefined,
    });
    expect(gatewayOf(" https://a.b// ")).toBe("https://a.b");
  });

  it("changes the fields changed only, the private key kept when left empty", () => {
    const initial = exnessForm(account);
    expect(initial.privateKey).toBe("");
    expect(exnessUpdateRequest(initial, initial)).toBeNull();
    expect(exnessUpdateRequest(initial, { ...initial, name: "Demo" })).toEqual({ name: "Demo" });
    const keyed = exnessUpdateRequest(initial, { ...initial, privateKey: ` ${hexKey} ` });
    expect(keyed).toEqual({ private_key: hexKey });
    expect(changesAccess({ name: "Demo" })).toBe(false);
    expect(changesAccess(keyed ?? {})).toBe(true);
    expect(changesAccess({ read_only: false })).toBe(true);
    expect(
      exnessUpdateRequest(initial, { ...initial, readOnly: false, reason: "teste demo" }),
    ).toEqual({ read_only: false, reason: "teste demo" });
  });
});

describe("the test of an account of Exness", () => {
  it("names the step that failed", () => {
    const test: ExnessAccountTest = { ok: false, steps: [], failed: "discovery", note: "", at: 0 };
    expect(exnessTestTitle(test)).toBe("O teste falhou em: Descoberta do Access Point");
    expect(exnessTestTitle({ ...test, ok: true })).toBe("Leitura confirmada");
    expect(exnessTestTitle({ ...test, failed: undefined })).toBe("O teste falhou");
  });
});

describe("the venue of an agent", () => {
  const venue: AgentVenue = {
    exchange: "exness",
    account: "Exness demo",
    mode: "live",
    environment: "demo",
    connection: "ok",
  };

  it("tells its bridge, account, mode and environment in a line", () => {
    expect(exchangeLabel("exness")).toBe("Exness API");
    expect(exchangeLabel("mt5")).toBe("MetaTrader 5");
    expect(exchangeLabel(undefined)).toBe("MetaTrader 5");
    expect(venueSummary(venue)).toBe("Exness API · Exness demo · live · demo");
    expect(venueSummary({ ...venue, account: "", environment: "real" })).toBe(
      "Exness API · sem conta · live · conta real",
    );
    expect(venueSummary(undefined)).toBe("");
  });

  it("tells how its connection stood, a failure with why, never a gap as ok", () => {
    expect(connectionLabel(venue)).toEqual({ tone: "on", text: "Conexão confirmada" });
    expect(connectionLabel({ ...venue, connection: "failed", detail: "1002" })).toEqual({
      tone: "error",
      text: "Falha: 1002",
    });
    expect(connectionLabel({ ...venue, connection: "unknown" }).tone).toBe("off");
    expect(connectionLabel(undefined).tone).toBe("off");
  });
});
