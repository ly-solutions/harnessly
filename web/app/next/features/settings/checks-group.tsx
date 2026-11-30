// «Проверка машины» of «General»: only what is not in order on the machine, each with what was seen, the command that
// puts it right and a button that copies it; «Исправить» where the runtime can do it itself without root. Nothing is
// drawn while everything is in order.
import { Group, SetButton, Spin } from '@/next/features/settings/rows';
import { isKnownCheck, type IMachineCheck } from '@/next/features/settings/machine-checks';
import { t } from '@/next/i18n';

export interface IChecksGroupProps {
  checks: readonly IMachineCheck[];
  /** The check whose fix runs now. */
  fixing: string | null;
  onCopy: (command: string) => void;
  onFix: (id: string, author?: { name: string; email: string }) => void;
}

const label = (c: IMachineCheck) => (isKnownCheck(c.id) ? t(`next.settings.checks.${c.id}`) : c.title);
const hint = (c: IMachineCheck) => (isKnownCheck(c.id) ? t(`next.settings.checks.${c.id}.hint`) : null);

const CheckRow = ({
  check,
  fixing,
  onCopy,
  onFix,
}: { check: IMachineCheck } & Omit<IChecksGroupProps, 'checks'>) => {
  const busy = fixing === check.id;
  const why = hint(check);
  const enterAuthor =
    check.id === 'git_identity' && !check.fixable && (check.missingName || check.missingEmail);
  const command = check.fixable || enterAuthor || check.id === 'launch_env_reserved' ? '' : check.fixCommand;
  return (
    <div className="hx-set__row hx-check" data-busy={busy || undefined} aria-busy={busy || undefined}>
      <div className="hx-set__row-text">
        <span className="hx-set__row-label">{label(check)}</span>
        {why && <span className="hx-set__row-hint">{why}</span>}
        {check.detail && <span className="hx-set__row-hint hx-check__seen">{check.detail}</span>}
        {command && <code className="hx-check__cmd">{check.fixCommand}</code>}
      </div>
      {enterAuthor && (
        <form
          className="hx-check__author"
          onSubmit={(event) => {
            event.preventDefault();
            const data = new FormData(event.currentTarget);
            onFix(check.id, { name: String(data.get('name') ?? ''), email: String(data.get('email') ?? '') });
          }}
        >
          {check.missingName && (
            <label>
              {t('next.check.authorName')} <input name="name" required maxLength={150} />
            </label>
          )}
          {check.missingEmail && (
            <label>
              {t('next.check.authorEmail')} <input name="email" type="email" required maxLength={254} />
            </label>
          )}
          <button className="hx-btn" type="submit" disabled={fixing !== null}>
            {t('next.check.save')}
          </button>
        </form>
      )}
      <Spin />
      <div className="hx-check__acts">
        {check.fixable && (
          <SetButton tone="primary" busy={busy} disabled={fixing !== null} onClick={() => onFix(check.id)}>
            {t('next.settings.checks.fix')}
          </SetButton>
        )}
        {command && (
          <SetButton tone="ghost" icon="copy" onClick={() => onCopy(check.fixCommand)}>
            {t('next.settings.checks.copy')}
          </SetButton>
        )}
      </div>
    </div>
  );
};

const ChecksGroup = ({ checks, fixing, onCopy, onFix }: IChecksGroupProps) => {
  const failing = checks.filter((c) => !c.ok);
  if (failing.length === 0) return null;
  const deployment = failing.filter((c) => c.id === 'apps_boundary' || c.id === 'launch_env_reserved');
  const personal = failing.filter((c) => !deployment.includes(c));
  const row = (check: IMachineCheck) => (
    <CheckRow key={check.id} check={check} fixing={fixing} onCopy={onCopy} onFix={onFix} />
  );
  return (
    <>
      {personal.length > 0 && (
        <Group title={t('next.settings.checks.title')} foot={t('next.settings.checks.foot')}>
          {personal.map(row)}
        </Group>
      )}
      {deployment.length > 0 && (
        <details>
          <summary>{t('next.check.deployment')}</summary>
          <Group>{deployment.map(row)}</Group>
        </details>
      )}
    </>
  );
};

export default ChecksGroup;
