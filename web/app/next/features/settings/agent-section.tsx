// The page of one agent CLI (Claude Code, Codex): the options of its settings file as the design groups them. Each row
// shows what the file says (or what the CLI does while it says nothing) and changes it on the machine, then waits.
import { useState, type ReactNode } from 'react';
import {
  CHOICES,
  choicesOf,
  groupsOf,
  ROW_KIND,
  shownValue,
  type IOptionRow,
} from '@/next/features/settings/options';
import { Group, MenuRow, SegRow, SwitchRow, SetButton } from '@/next/features/settings/rows';
import { t } from '@/next/i18n';
import type { AgentModel, AgentOptionKey, AgentOptionValue, AgentSettings } from '@/next/protocol/v2';
import Icon from '@/next/ui/icon';

/** Options kept on top in «Как работает» per HRN-1874; everything else folds under «Для опытных». */
const PRIMARY_KEYS = new Set<string>(['model', 'effort', 'permissionMode', 'approval', 'memory']);

const PRIMARY_ICON: Readonly<Record<string, string>> = {
  model: 'cpu',
  effort: 'lightbulb',
  permissionMode: 'shield-check',
  approval: 'shield-check',
  memory: 'bookmark-plus',
};

export interface IAgentSectionProps {
  settings: AgentSettings;
  models: readonly AgentModel[];
  /** The keys of the rows waiting for the machine. */
  busy: ReadonlySet<string>;
  onOption: (key: AgentOptionKey, value: AgentOptionValue) => void;
  /** Optional rows placed in «Как работает» (e.g. Codex «GPT в Claude Code»). */
  primaryExtra?: ReactNode;
  /** Advanced blocks placed inside the collapsible «Для опытных» panel (proxy, rules, env, vendors). */
  extra?: ReactNode;
}

interface IOptionRowViewProps {
  row: IOptionRow;
  settings: AgentSettings;
  models: readonly AgentModel[];
  busy: boolean;
  primary?: boolean;
  onOption: IAgentSectionProps['onOption'];
}

const OptionRowView = ({ row, settings, models, busy, primary = false, onOption }: IOptionRowViewProps) => {
  const label = t(`next.settings.opt.${settings.provider}.${row.key}`);
  const hintKey = `next.settings.opt.${settings.provider}.${row.key}.hint`;
  const rawHint = t(hintKey) === hintKey ? null : t(hintKey);
  const icon = primary ? PRIMARY_ICON[row.key] : undefined;
  // On «Как работает» primary rows, keep rows crisp with a compact «?» tooltip (board #139).
  const hint = primary ? null : rawHint;
  const tip = primary ? rawHint : null;
  const value = shownValue(row, settings);
  if (row.kind === ROW_KIND.switch)
    return (
      <SwitchRow
        label={label}
        hint={hint}
        icon={icon}
        tip={tip}
        on={value === true}
        busy={busy}
        onChange={(on) => onOption(row.key, on)}
      />
    );
  const choices = choicesOf(settings.provider, row, models, value);
  if (row.kind === ROW_KIND.seg)
    return (
      <SegRow
        label={label}
        hint={hint}
        icon={icon}
        tip={tip}
        value={typeof value === 'boolean' ? null : value}
        choices={
          choices.filter((choice) => choice.value !== null) as { value: string | number; label: string }[]
        }
        busy={busy}
        onPick={(next) => onOption(row.key, next)}
      />
    );
  const missing =
    row.choices === CHOICES.models &&
    typeof value === 'string' &&
    value !== '' &&
    !choices.some((c) => c.value === value);
  return (
    <>
      <MenuRow
        placeholder={missing ? t('next.settings.model.choose') : undefined}
        label={label}
        hint={hint}
        icon={icon}
        tip={tip}
        value={typeof value === 'boolean' ? null : value}
        choices={choices}
        busy={busy}
        onPick={(next) => onOption(row.key, next)}
      />
      {missing && (
        <div className="hx-set__missing-model" role="status">
          <Icon name="triangle-alert" />
          <div>
            <strong>
              {t(models.length ? 'next.settings.model.missing' : 'next.settings.model.noCatalog')}
            </strong>
            <code dir="auto">{value}</code>
          </div>
          <SetButton tone="ghost" disabled={busy} onClick={() => onOption(row.key, null)}>
            {t('next.settings.model.reset')}
          </SetButton>
        </div>
      )}
    </>
  );
};

const AgentSection = ({ settings, models, busy, onOption, primaryExtra, extra }: IAgentSectionProps) => {
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const groups = groupsOf(settings.provider);
  const primaryRows: IOptionRow[] = [];
  const advancedGroups: { id: string; rows: IOptionRow[] }[] = [];

  for (const group of groups) {
    const adv: IOptionRow[] = [];
    for (const row of group.rows) {
      if (PRIMARY_KEYS.has(row.key)) primaryRows.push(row);
      else adv.push(row);
    }
    if (adv.length > 0) advancedGroups.push({ id: group.id, rows: adv });
  }

  const hasAdvanced = advancedGroups.length > 0 || Boolean(extra);

  return (
    <>
      {(primaryRows.length > 0 || primaryExtra) && (
        <Group title={t('next.settings.agent.howItWorks')}>
          {primaryRows.map((row) => (
            <OptionRowView
              key={row.key}
              row={row}
              settings={settings}
              models={models}
              busy={busy.has(row.key)}
              primary
              onOption={onOption}
            />
          ))}
          {primaryExtra}
        </Group>
      )}
      {hasAdvanced && (
        <>
          <button
            type="button"
            className="hx-set__advt"
            data-open={advancedOpen || undefined}
            aria-expanded={advancedOpen}
            onClick={() => setAdvancedOpen((v) => !v)}
          >
            <Icon name="chevron-right" size="sm" />
            <span>{t('next.settings.agent.advanced')}</span>
            <em>{t('next.settings.agent.advancedSub')}</em>
          </button>
          {advancedOpen && (
            <div>
              {advancedGroups.map((group) => {
                const footKey = `next.settings.foot.${settings.provider}.${group.id}`;
                return (
                  <Group
                    key={group.id}
                    title={t(`next.settings.group.${settings.provider}.${group.id}`)}
                    foot={t(footKey) === footKey ? undefined : t(footKey)}
                  >
                    {group.rows.map((row) => (
                      <OptionRowView
                        key={row.key}
                        row={row}
                        settings={settings}
                        models={models}
                        busy={busy.has(row.key)}
                        onOption={onOption}
                      />
                    ))}
                  </Group>
                );
              })}
              {extra}
            </div>
          )}
        </>
      )}
    </>
  );
};

export default AgentSection;
