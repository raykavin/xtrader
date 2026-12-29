import type { ReactNode } from "react";

/**
 * The head of a group of accounts of a bridge on the tab Contas de negociação:
 * its name, what it is, and its action (a new account).
 */
export function AccountsGroupHead({
  id,
  title,
  description,
  actions,
}: {
  id: string;
  title: string;
  description: ReactNode;
  actions?: ReactNode;
}) {
  return (
    <div className="accounts-group-head">
      <div className="accounts-group-heading">
        <h3 id={id} className="accounts-group-title">
          {title}
        </h3>
        <p className="field-hint">{description}</p>
      </div>
      {actions && <div className="page-actions">{actions}</div>}
    </div>
  );
}
