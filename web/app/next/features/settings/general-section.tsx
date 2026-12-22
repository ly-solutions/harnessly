// «General»: the window, how the field sends, the work of the machine, and the account. The look (theme, palette, text
// size) is «Оформление» (appearance-section.tsx); the Enter key is the person's setting and follows them to every
// device.
import { PANE_AUTO_KINDS, type TPaneAutoKind, type TPaneAutoKinds } from '@/next/features/pane/intents';
import { markOf, type TChangedMarks } from '@/next/features/settings/changed-mark';
import { LANGUAGE_NAMES, parseLanguage, type TLanguage } from '@/platform/languages';
import { useEffect, useState, type ReactNode } from 'react';
import { Group, LinkRow, MenuRow, SegRow, SwitchRow } from '@/next/features/settings/rows';
import FeedLookRows from '@/next/features/settings/feed-look-rows';
import FoldersGroup from '@/next/features/settings/folders-group';
import { t } from '@/next/i18n';
import type { PersonSettings } from '@/next/stores/me';
import type { TShownKind, TShownKinds } from '@/next/features/chat/outputs';
import {
  DELEGATION_ANSWERS,
  DELEGATION_DELIVERY,
  DELEGATION_MAX_CHILDREN,
  IDLE_STOPS,
  type DelegationSettings,
  type IdleStop,
  type OnOff,
} from '@/next/protocol/v2';

/** The kinds of «Что показывать в ленте», in the order the rows go. */
export const FEED_ROWS = [
  'artifact',
  'design',
  'doc',
  'mr',
  'commit',
  'task',
  'stand',
  'file',
] as const satisfies readonly TShownKind[];

export const THEMES = ['light', 'dark', 'system'] as const;
export type ThemeChoice = (typeof THEMES)[number];
export const TEXT_SIZES = ['s', 'm', 'l'] as const satisfies readonly PersonSettings['textSize'][];
/** The hours a day may start at, Moscow time. */
export const DAY_START_HOURS = Array.from({ length: 24 }, (_, hour) => hour);
const hourLabel = (hour: number): string => `${String(hour).padStart(2, '0')}:00`;

/** «Really sign out?» stands this long, then goes back to the plain link. */
const ASK_MS = 3000;

export interface IGeneralSectionProps {
  enterSends: boolean;
  sendImmediately?: boolean;
  onSendImmediately?: (on: boolean) => void;
  /** The Moscow hour the person's day starts at: «today» of the agent's spend. */
  dayStartHour: number;
  /** The tabs over the window are on (this browser's, as the theme). */
  topTabs: boolean;
  /** The pane opens by itself what the agent works on: a design, a document, a board (this browser's). */
  paneAuto: boolean;
  /** Which kinds the pane opens by itself, under «Открывать то, над чем работает агент». */
  paneAutoKinds: TPaneAutoKinds;
  /** Which things a turn made get a card under its answer (this browser's). */
  feedKinds: TShownKinds;
  /** The language of the page: the one chosen in this browser, else the installation's. */
  language: TLanguage;
  /** The languages offered: Russian and English, and with the `languages` feature the nine others. */
  languages: readonly TLanguage[];
  onLanguage: (language: TLanguage) => void;
  account: {
    name: string;
    /** The line under the name: the e-mail, or how the person gets in. */
    hint: string | null;
    /** The runtime signs the person in with a password, so there is a session to end. */
    canSignOut: boolean;
  };
  /** When the runtime stops a terminal that stands idle; null when the machine cannot, so the row is not there. */
  /** The rows an agent has just changed, by the setting's catalog key. */
  marks: TChangedMarks;
  idleStop: IdleStop | null;
  /** Whether a chat held on its usage limit goes on by itself at the reset; null when the runtime has no such switch. */
  limitContinue: OnOff | null;
  /** Whether a chat a restart cut short goes on by itself; null when the runtime has no such switch. */
  restartContinue: OnOff | null;
  /** What the machine's agents may delegate; null when the machine cannot say, so the group is not there. */
  delegation: DelegationSettings | null;
  /** The keys of the rows waiting for the machine. */
  busy: ReadonlySet<string>;
  onEnterSends: (on: boolean) => void;
  onDayStartHour: (hour: number) => void;
  onTopTabs: (on: boolean) => void;
  onPaneAuto: (on: boolean) => void;
  onPaneAutoKind: (kind: TPaneAutoKind, on: boolean) => void;
  onFeedKind: (kind: TShownKind, on: boolean) => void;
  onIdleStop: (value: IdleStop) => void;
  onLimitContinue: (on: boolean) => void;
  onRestartContinue: (on: boolean) => void;
  onDelegation: (value: DelegationSettings) => void;
  onSignOut: () => void;
  /** «Обновления» of a machine a hub carries (update-group.tsx); null on any other machine. */
  updates?: ReactNode;
  /** «Проверка машины» (checks-group.tsx): what is not in order on the machine; null when all is. */
  checks?: ReactNode;
  /** «Ссылки» (pane-sites-group.tsx): which sites the chat's links open in the pane. */
  links?: ReactNode;
}

const SignOutRow = ({ account, onSignOut }: Pick<IGeneralSectionProps, 'account' | 'onSignOut'>) => {
  const [asking, setAsking] = useState(false);
  useEffect(() => {
    if (!asking) return;
    const timer = setTimeout(() => setAsking(false), ASK_MS);
    return () => clearTimeout(timer);
  }, [asking]);
  if (!account.canSignOut)
    return (
      <div className="hx-set__row" data-type="link">
        <div className="hx-set__row-text">
          <span className="hx-set__row-label">{account.name}</span>
          {account.hint && <span className="hx-set__row-hint">{account.hint}</span>}
        </div>
      </div>
    );
  return (
    <LinkRow
      label={account.name}
      hint={account.hint}
      action={asking ? t('next.settings.general.signOutSure') : t('next.settings.general.signOut')}
      onAction={() => (asking ? onSignOut() : setAsking(true))}
    />
  );
};

const GeneralSection = ({
  enterSends,
  sendImmediately = false,
  onSendImmediately,
  dayStartHour,
  topTabs,
  paneAuto,
  paneAutoKinds,
  feedKinds,
  language,
  languages,
  onLanguage,
  account,
  marks,
  idleStop,
  limitContinue,
  restartContinue,
  busy,
  onEnterSends,
  onDayStartHour,
  onTopTabs,
  onPaneAuto,
  onPaneAutoKind,
  onFeedKind,
  onIdleStop,
  onLimitContinue,
  onRestartContinue,
  delegation,
  onDelegation,
  onSignOut,
  updates = null,
  checks = null,
  links = null,
}: IGeneralSectionProps) => (
  <>
    {checks}
    <Group title={t('next.settings.general.look')}>
      <SwitchRow
        label={t('next.settings.general.topTabs')}
        hint={t('next.settings.general.topTabs.hint')}
        on={topTabs}
        onChange={onTopTabs}
      />
      <SwitchRow
        label={t('next.settings.general.paneAuto')}
        hint={t('next.settings.general.paneAuto.hint')}
        on={paneAuto}
        onChange={onPaneAuto}
      />
      {paneAuto &&
        PANE_AUTO_KINDS.map((kind) => (
          <SwitchRow
            key={kind}
            label={t(`next.settings.general.paneAuto.${kind}`)}
            hint={t(`next.settings.general.paneAuto.${kind}.hint`)}
            on={paneAutoKinds[kind]}
            onChange={(on) => onPaneAutoKind(kind, on)}
          />
        ))}
      <MenuRow
        label={t('next.settings.general.language')}
        hint={t('next.settings.general.language.hint')}
        value={language}
        choices={languages.map((lang) => ({ value: lang, label: LANGUAGE_NAMES[lang], sub: null }))}
        onPick={(value) => onLanguage(parseLanguage(value, true) ?? 'en')}
      />
    </Group>
    <Group title={t('next.settings.general.work')}>
      <MenuRow
        label={t('next.settings.general.editor')}
        hint={t('next.settings.general.editor.hint')}
        value={null}
        choices={[]}
        off
        onPick={() => undefined}
      />
      {onSendImmediately && (
        <SwitchRow
          label={t('next.settings.general.sendImmediately')}
          hint={t('next.settings.general.sendImmediately.hint')}
          on={sendImmediately}
          busy={busy.has('sendImmediately')}
          onChange={onSendImmediately}
        />
      )}
      <SwitchRow
        label={t('next.settings.general.enter')}
        hint={t('next.settings.general.enter.hint')}
        on={enterSends}
        busy={busy.has('enterSends')}
        onChange={onEnterSends}
      />
      <MenuRow
        label={t('next.settings.general.dayStart')}
        hint={t('next.settings.general.dayStart.hint')}
        value={dayStartHour}
        choices={DAY_START_HOURS.map((hour) => ({ value: hour, label: hourLabel(hour), sub: null }))}
        busy={busy.has('dayStartHour')}
        onPick={(value) => {
          if (typeof value === 'number') onDayStartHour(value);
        }}
      />
      {idleStop !== null && (
        <SegRow
          label={t('next.settings.general.idleStop')}
          hint={t('next.settings.general.idleStop.hint')}
          value={idleStop}
          choices={IDLE_STOPS.map((value) => ({
            value,
            label: t(`next.settings.general.idleStop.${value}`),
          }))}
          busy={busy.has('idleStop')}
          mark={markOf(marks, 'runtime.idleStop')}
          setting="runtime.idleStop"
          onPick={onIdleStop}
        />
      )}
      {limitContinue !== null && (
        <SwitchRow
          label={t('next.settings.general.limitContinue')}
          hint={t('next.settings.general.limitContinue.hint')}
          on={limitContinue === 'on'}
          busy={busy.has('limitContinue')}
          mark={markOf(marks, 'runtime.limitContinue')}
          setting="runtime.limitContinue"
          onChange={onLimitContinue}
        />
      )}
      {restartContinue !== null && (
        <SwitchRow
          label={t('next.settings.general.restartContinue')}
          hint={t('next.settings.general.restartContinue.hint')}
          on={restartContinue === 'on'}
          busy={busy.has('restartContinue')}
          mark={markOf(marks, 'runtime.restartContinue')}
          setting="runtime.restartContinue"
          onChange={onRestartContinue}
        />
      )}
    </Group>
    {links}
    {delegation !== null && (
      <Group title={t('next.settings.delegation.title')}>
        <SegRow
          label={t('next.settings.delegation.maxChildren')}
          hint={t('next.settings.delegation.hint')}
          value={delegation.maxChildren}
          choices={DELEGATION_MAX_CHILDREN.map((value) => ({ value, label: String(value) }))}
          busy={busy.has('delegation')}
          mark={markOf(marks, 'runtime.delegation.maxChildren')}
          setting="runtime.delegation.maxChildren"
          onPick={(maxChildren) => onDelegation({ ...delegation, maxChildren })}
        />
        <SwitchRow
          label={t('next.settings.delegation.anyChat')}
          hint={t('next.settings.delegation.anyChatHint')}
          on={delegation.anyChat}
          busy={busy.has('delegation')}
          mark={markOf(marks, 'runtime.delegation.anyChat')}
          setting="runtime.delegation.anyChat"
          onChange={(anyChat) => onDelegation({ ...delegation, anyChat })}
        />
        <SegRow
          label={t('next.settings.delegation.delivery')}
          hint={t('next.settings.delegation.deliveryHint')}
          value={delegation.delivery ?? 'step'}
          choices={DELEGATION_DELIVERY.map((value) => ({
            value,
            label: t(`next.settings.delegation.delivery.${value}`),
          }))}
          busy={busy.has('delegation')}
          mark={markOf(marks, 'runtime.delegation.delivery')}
          setting="runtime.delegation.delivery"
          onPick={(delivery) => onDelegation({ ...delegation, delivery })}
        />
        <SegRow
          label={t('next.settings.delegation.answers')}
          hint={t('next.settings.delegation.answersHint')}
          value={delegation.answers ?? 'person'}
          choices={DELEGATION_ANSWERS.map((value) => ({
            value,
            label: t(`next.settings.delegation.answers.${value}`),
          }))}
          busy={busy.has('delegation')}
          mark={markOf(marks, 'runtime.delegation.answers')}
          setting="runtime.delegation.answers"
          onPick={(answers) => onDelegation({ ...delegation, answers })}
        />
      </Group>
    )}
    <FoldersGroup />
    <Group title={t('next.settings.general.feed')}>
      {FEED_ROWS.map((kind) => (
        <SwitchRow
          key={kind}
          label={t(`next.settings.general.feed.${kind}`)}
          hint={t(`next.settings.general.feed.${kind}.hint`)}
          on={feedKinds[kind]}
          onChange={(on) => onFeedKind(kind, on)}
        />
      ))}
      <FeedLookRows feedKinds={feedKinds} onFeedKind={onFeedKind} />
    </Group>
    {updates}
    <Group title={t('next.settings.general.account')}>
      <SignOutRow account={account} onSignOut={onSignOut} />
    </Group>
  </>
);

export default GeneralSection;
