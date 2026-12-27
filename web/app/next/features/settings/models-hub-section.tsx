// Redesigned «Модели» overview page from Sinopia board #139:
// «Подключено», «Добавить модель» (compact tiles across Providers / Voice & media / Own),
// «Сброс лимитов» (Day / Week / Month with icons & clean 24h HH:MM inputs, persisted in Hub PersonSettings),
// and «Кто делает фоновую работу» (inline quick summary of active background features + link to all).
import { useRef, useState } from 'react';
import { Group, SetButton } from '@/next/features/settings/rows';
import { locale, plural, t } from '@/next/i18n';
import type { MachineAgent, Provider } from '@/next/protocol/v2';
import { DEFAULT_LIMIT_RESET, type LimitResetSettings } from '@/next/stores/me';
import Icon from '@/next/ui/icon';

export interface IModelCatalogTile {
  id: string;
  label: string;
  category: 'providers' | 'media' | 'own';
  agent?: string;
  icon?: string;
  connected?: boolean;
  onOpen: () => void;
}

export interface IConnectedModelRow {
  id: string;
  label: string;
  summary: string;
  tone: 'ok' | 'warn' | 'off';
  status: string;
  agent?: string;
  icon?: string;
  installing?: boolean;
  onInstall?: () => void;
  onOpen: () => void;
}

export interface IQuickBgFeature {
  id: string;
  title: string;
  description: string;
  assigned: string;
}

export interface IModelsHubProps {
  connected: readonly IConnectedModelRow[];
  tiles: readonly IModelCatalogTile[];
  dayStartHour: number;
  dayStartBusy?: boolean;
  limitReset?: LimitResetSettings;
  limitResetBusy?: boolean;
  bgFeatures?: readonly IQuickBgFeature[];
  onDayStartHour: (hour: number) => void;
  onLimitReset: (next: LimitResetSettings) => void;
  onOpenSmart: () => void;
}

/** «Mon»…«Sun» in the page's language; 1 January 2024 was a Monday. */
const weekdays = (): string[] => {
  const name = new Intl.DateTimeFormat(locale(), { weekday: 'short', timeZone: 'UTC' });
  return Array.from({ length: 7 }, (_, day) => name.format(Date.UTC(2024, 0, 1 + day)));
};

const pad2 = (n: number) => String(n).padStart(2, '0');

const normalizeTime24 = (raw: string, fallback: string, hourOnly = false): string => {
  const m = raw.trim().match(/^(\d{1,2})(?::(\d{1,2}))?$/);
  if (!m) return fallback;
  const h = Number(m[1]);
  const min = hourOnly ? 0 : Number(m[2] ?? '0');
  if (!Number.isFinite(h) || h < 0 || h > 23 || !Number.isFinite(min) || min < 0 || min > 59) {
    return fallback;
  }
  return `${pad2(h)}:${pad2(min)}`;
};

/** Clean 24-hour HH:MM input (never renders browser 12-hour AM/PM pickers). */
const Time24Input = ({
  value,
  disabled,
  ariaLabel,
  hourOnly = false,
  onCommit,
}: {
  value: string;
  disabled?: boolean;
  ariaLabel: string;
  hourOnly?: boolean;
  onCommit: (next: string) => void;
}) => {
  const [draft, setDraft] = useState(value);
  const [focused, setFocused] = useState(false);
  const shown = focused ? draft : value;

  const dropped = useRef(false);

  const commit = () => {
    setFocused(false);
    if (dropped.current) {
      dropped.current = false;
      return;
    }
    const clean = normalizeTime24(draft, value, hourOnly);
    setDraft(clean);
    if (clean !== value) onCommit(clean);
  };

  return (
    <input
      type="text"
      inputMode="numeric"
      maxLength={5}
      className="hx-set__rs-time"
      value={shown}
      disabled={disabled}
      aria-label={ariaLabel}
      placeholder="03:00"
      onFocus={() => {
        setDraft(value);
        setFocused(true);
      }}
      onChange={(e) => setDraft(e.target.value.replace(/[^\d:]/g, '').slice(0, 5))}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === 'Enter') {
          e.currentTarget.blur();
        } else if (e.key === 'Escape') {
          // The blur comes at once, with what was typed still in hand: it must not be saved.
          dropped.current = true;
          e.currentTarget.blur();
        }
      }}
    />
  );
};

export const agentSummary = (agent: MachineAgent | undefined, provider: Provider) => {
  const name = provider === 'claude' ? 'Claude Code' : provider === 'codex' ? 'Codex' : 'Antigravity';
  if (!agent) {
    return { label: name, summary: t('next.settings.models.connect'), tone: 'off' as const, status: '' };
  }
  if (agent.status === 'ready') {
    const count = agent.models.length;
    return {
      label: name,
      summary: count > 0 ? plural(count, 'next.extProviders.models') : t('next.settings.models.connected'),
      tone: 'ok' as const,
      status: t('next.settings.models.online'),
    };
  }
  if (agent.status === 'login-required') {
    return {
      label: name,
      summary: t('next.settings.models.connect'),
      tone: 'warn' as const,
      status: t('next.settings.hosts.needAuth'),
    };
  }
  return {
    label: name,
    summary: t('next.settings.models.connect'),
    tone: 'off' as const,
    status: t('next.settings.hosts.notInstalled'),
  };
};

const ModelsHubSection = ({
  connected,
  tiles,
  dayStartHour,
  dayStartBusy = false,
  limitReset = DEFAULT_LIMIT_RESET,
  limitResetBusy = false,
  bgFeatures = [],
  onDayStartHour,
  onLimitReset,
  onOpenSmart,
}: IModelsHubProps) => {
  const prefs = limitReset;
  const patchPrefs = (patch: Partial<LimitResetSettings>) => {
    onLimitReset({ ...prefs, ...patch });
  };

  const dayTime = `${pad2(dayStartHour)}:00`;
  const anyChanged =
    dayStartHour !== 3 ||
    prefs.weekDay !== DEFAULT_LIMIT_RESET.weekDay ||
    prefs.weekTime !== DEFAULT_LIMIT_RESET.weekTime ||
    prefs.monthDay !== DEFAULT_LIMIT_RESET.monthDay ||
    prefs.monthTime !== DEFAULT_LIMIT_RESET.monthTime;

  const topBg = bgFeatures.slice(0, 2);
  const moreBgCount = Math.max(0, bgFeatures.length - topBg.length);
  const bgIconOf = (id: string): string => {
    if (id === 'summaries' || id.includes('summary')) return 'message-square-text';
    if (id.includes('settings') || id.includes('helper')) return 'sparkles';
    return 'zap';
  };

  const resetFoot = (
    <>
      {t('next.settings.models.limitResetNote')}
      {anyChanged && (
        <>
          {' · '}
          <button
            type="button"
            className="hx-set__rs-reset"
            onClick={() => {
              if (dayStartHour !== 3) onDayStartHour(3);
              onLimitReset(DEFAULT_LIMIT_RESET);
            }}
          >
            {t('next.settings.models.resetRestore')}
          </button>
        </>
      )}
    </>
  );

  return (
    <>
      <Group title={t('next.settings.models.connected')}>
        {connected.map((row) => {
          const inner = (
            <>
              <span className="hx-set__pm2-lg">
                {row.agent ? (
                  <i className="hx-agent" data-agent={row.agent} aria-hidden="true" />
                ) : (
                  <Icon name={row.icon ?? 'cpu'} size="sm" />
                )}
              </span>
              <div className="hx-set__row-text">
                <span className="hx-set__row-label">{row.label}</span>
                <span className="hx-set__row-hint">{row.summary}</span>
              </div>
              <span className="hx-set__rowgo-meta">
                {row.onInstall ? (
                  <span onClick={(e) => e.stopPropagation()} onKeyDown={(e) => e.stopPropagation()}>
                    <SetButton
                      tone="primary"
                      icon="download"
                      busy={row.installing}
                      onClick={() => row.onInstall?.()}
                    >
                      {row.installing ? t('next.settings.installing') : t('next.settings.install')}
                    </SetButton>
                  </span>
                ) : (
                  row.status && (
                    <span className="hx-set__st" data-tone={row.tone}>
                      <i />
                      {row.status}
                    </span>
                  )
                )}
                <Icon name="chevron-right" size="sm" />
              </span>
            </>
          );
          if (row.onInstall) {
            return (
              <div
                key={row.id}
                role="button"
                tabIndex={0}
                className="hx-set__row hx-set__rowgo"
                onClick={row.onOpen}
                onKeyDown={(e) => {
                  if (e.key === 'Enter' || e.key === ' ') {
                    e.preventDefault();
                    row.onOpen();
                  }
                }}
              >
                {inner}
              </div>
            );
          }
          return (
            <button key={row.id} type="button" className="hx-set__row hx-set__rowgo" onClick={row.onOpen}>
              {inner}
            </button>
          );
        })}
      </Group>

      <div className="hx-set__group" id="hx-settings-add-model">
        <div className="hx-set__group-title">{t('next.settings.models.addTitle')}</div>
        <div className="hx-set__pgrid">
          {tiles.map((tile) => (
            <button key={tile.id} type="button" className="hx-set__pm2" onClick={tile.onOpen}>
              <span className="hx-set__pm2-lg">
                {tile.agent ? (
                  <i className="hx-agent" data-agent={tile.agent} aria-hidden="true" />
                ) : (
                  <Icon name={tile.icon ?? 'sparkles'} size="sm" />
                )}
              </span>
              <span className="hx-set__pm2-n">{tile.label}</span>
              {tile.connected && <span className="hx-set__pm2-on" aria-hidden="true" />}
              <span className="hx-set__pm2-sp" />
              <Icon name="arrow-right" size="sm" className="hx-set__pm2-go" />
            </button>
          ))}
        </div>
      </div>

      <Group title={t('next.settings.models.limitReset')} foot={resetFoot}>
        <div className="hx-set__row hx-set__rsr">
          <span className="hx-set__pm2-lg">
            <Icon name="clock" size="sm" />
          </span>
          <div className="hx-set__row-text">
            <span className="hx-set__row-label">{t('next.settings.models.resetDay')}</span>
            <span className="hx-set__row-hint">
              {t('next.settings.models.everyDayAt', { time: dayTime })}
            </span>
          </div>
          <div className="hx-set__rs-ctl">
            <span className="hx-set__rs-at">{t('next.settings.models.resetAt')}</span>
            <Time24Input
              value={dayTime}
              disabled={dayStartBusy}
              hourOnly
              ariaLabel={t('next.settings.models.resetDay')}
              onCommit={(next) => {
                const h = Number(next.split(':')[0]);
                if (Number.isFinite(h) && h >= 0 && h <= 23 && h !== dayStartHour) onDayStartHour(h);
              }}
            />
          </div>
        </div>

        <div className="hx-set__row hx-set__rsr">
          <span className="hx-set__pm2-lg">
            <Icon name="history" size="sm" />
          </span>
          <div className="hx-set__row-text">
            <span className="hx-set__row-label">{t('next.settings.models.resetWeek')}</span>
            <span className="hx-set__row-hint">
              {t('next.settings.models.weekdayAt', { day: weekdays()[prefs.weekDay], time: prefs.weekTime })}
            </span>
          </div>
          <div className="hx-set__rs-ctl">
            <div
              className="hx-set__seg hx-set__rs-wd"
              role="radiogroup"
              aria-label={t('next.settings.models.resetWeek')}
            >
              {weekdays().map((day, idx) => (
                <button
                  key={day}
                  type="button"
                  role="radio"
                  className="hx-set__seg-item"
                  aria-checked={prefs.weekDay === idx}
                  disabled={limitResetBusy}
                  onClick={() => patchPrefs({ weekDay: idx })}
                >
                  {day}
                </button>
              ))}
            </div>
            <span className="hx-set__rs-at">{t('next.settings.models.resetAt')}</span>
            <Time24Input
              value={prefs.weekTime}
              disabled={limitResetBusy}
              ariaLabel={t('next.settings.models.resetWeek')}
              onCommit={(weekTime) => patchPrefs({ weekTime })}
            />
          </div>
        </div>

        <div className="hx-set__row hx-set__rsr">
          <span className="hx-set__pm2-lg">
            <Icon name="rotate-ccw" size="sm" />
          </span>
          <div className="hx-set__row-text">
            <span className="hx-set__row-label">{t('next.settings.models.resetMonth')}</span>
            <span className="hx-set__row-hint">
              {t('next.settings.models.monthDayAt', { day: prefs.monthDay, time: prefs.monthTime })}
            </span>
          </div>
          <div className="hx-set__rs-ctl">
            <div className="hx-set__rs-stp">
              <button
                type="button"
                aria-label="-"
                disabled={limitResetBusy}
                onClick={() => patchPrefs({ monthDay: prefs.monthDay <= 1 ? 31 : prefs.monthDay - 1 })}
              >
                <Icon name="minus" size="sm" />
              </button>
              <b>{prefs.monthDay}</b>
              <button
                type="button"
                aria-label="+"
                disabled={limitResetBusy}
                onClick={() => patchPrefs({ monthDay: prefs.monthDay >= 31 ? 1 : prefs.monthDay + 1 })}
              >
                <Icon name="plus" size="sm" />
              </button>
            </div>
            <span className="hx-set__rs-at">{t('next.settings.models.resetDayOfMonthAt')}</span>
            <Time24Input
              value={prefs.monthTime}
              disabled={limitResetBusy}
              ariaLabel={t('next.settings.models.resetMonth')}
              onCommit={(monthTime) => patchPrefs({ monthTime })}
            />
          </div>
        </div>
      </Group>

      <Group title={t('next.settings.models.bgWork')} foot={t('next.settings.models.bgWorkFoot')}>
        {topBg.map((f) => (
          <button key={f.id} type="button" className="hx-set__row hx-set__rowgo" onClick={onOpenSmart}>
            <span className="hx-set__pm2-lg">
              <Icon name={bgIconOf(f.id)} size="sm" />
            </span>
            <div className="hx-set__row-text">
              <span className="hx-set__row-label">{f.title}</span>
              <span className="hx-set__row-hint">{f.description}</span>
            </div>
            <span className="hx-set__rowgo-meta">
              <span className="hx-set__bg-val">{f.assigned}</span>
              <Icon name="chevron-right" size="sm" />
            </span>
          </button>
        ))}
        <button type="button" className="hx-set__row hx-set__rowgo" onClick={onOpenSmart}>
          <span className="hx-set__pm2-lg">
            <Icon name="zap" size="sm" />
          </span>
          <div className="hx-set__row-text">
            <span className="hx-set__row-label">
              {moreBgCount > 0
                ? plural(moreBgCount, 'next.settings.models.moreBg')
                : t('next.settings.section.smart')}
            </span>
            <span className="hx-set__row-hint">{t('next.settings.models.moreBg')}</span>
          </div>
          <span className="hx-set__rowgo-meta">
            <Icon name="chevron-right" size="sm" />
          </span>
        </button>
      </Group>
    </>
  );
};

export default ModelsHubSection;
