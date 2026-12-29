import { ExnessAccountsSettings } from "./ExnessAccountsSettings";
import { MT5AccountsSettings } from "./MT5AccountsSettings";
import { PageHeader } from "./PageHeader";
import type { SectionIntro } from "./SettingsPage";

interface Props {
  intro: SectionIntro;
}

/**
 * The accounts the agents trade, of both bridges: the accounts of MetaTrader
 * 5, each served by a terminal through its bridge, and the accounts of the
 * Exness API, reached by the controller and the agents directly, without MT5.
 * An agent trades one account, its bridge (Ponte) the one of the account.
 */
export function TradingAccountsSettings({ intro }: Props) {
  return (
    <>
      <PageHeader eyebrow="Configurações" title={intro.title} description={intro.description} />
      <section className="accounts-group" aria-labelledby="accounts-mt5">
        <MT5AccountsSettings intro={intro} embedded headingId="accounts-mt5" />
      </section>
      <section className="accounts-group" aria-labelledby="accounts-exness">
        <ExnessAccountsSettings headingId="accounts-exness" />
      </section>
    </>
  );
}
