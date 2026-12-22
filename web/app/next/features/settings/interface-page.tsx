// Redesigned «Интерфейс» page and «Темы и фоны» sub-page (Sinopia board #139):
// Theme miniatures (Light / Dark / System), 7 Accent circles, 5 Live background cards + «All themes & backgrounds →»,
// Text size live preview cards, Window & chat with elbow-nested sub-rows, Work (Enter sends / Day start),
// Links from chat, collapsible «What to show in feed», Left menu, Voice mode + sub-page rows (Voice input / Takes / Shortcuts).
import { useState, type MouseEvent, type ReactNode } from 'react';
import { PANE_AUTO_KINDS, type TPaneAutoKind, type TPaneAutoKinds } from '@/next/features/pane/intents';
import { FEED_ROWS, TEXT_SIZES, THEMES, type ThemeChoice } from '@/next/features/settings/general-section';
import FeedLookRows from '@/next/features/settings/feed-look-rows';
import { Group, MenuRow, SwitchRow } from '@/next/features/settings/rows';
import LookPanel from '@/next/features/looks/look-panel';
import { putLook, useLooks } from '@/next/features/looks/store';
import { PRESETS, scopeLook, type TLookScope } from '@/next/features/looks/types';
import type { TShownKind, TShownKinds } from '@/next/features/chat/outputs';
import { locale, t } from '@/next/i18n';
import { LANGUAGE_NAMES, parseLanguage, type TLanguage } from '@/platform/languages';
import { PALETTES, type IChangeOrigin, type TPalette } from '@/platform/theme';
import { isDesktopPage } from '@/next/stores/desktop-appearance';
import type { PersonSettings } from '@/next/stores/me';
import Icon from '@/next/ui/icon';

const ALL_SCOPE: TLookScope = { k: 'all' };
const QUICK_SCENES = [
  { id: 'none', labelRu: 'Без фона', labelEn: 'No background', presetId: null },
  { id: 'matrix', labelRu: 'Матрица', labelEn: 'Matrix', presetId: 'matrix' },
  { id: 'stars', labelRu: 'Звёзды', labelEn: 'Stars', presetId: 'stars' },
  { id: 'aurora', labelRu: 'Северное сияние', labelEn: 'Aurora', presetId: 'aurora' },
  { id: 'rain', labelRu: 'Дождь на стекле', labelEn: 'Rain', presetId: 'rain' },
] as const;

const SIZE_PX: Record<PersonSettings['textSize'], number> = { s: 12, m: 14, l: 16 };

const originOf = (event: MouseEvent<HTMLElement>): IChangeOrigin => {
  const box = event.currentTarget.getBoundingClientRect();
  return { x: box.left + box.width / 2, y: box.top + box.height / 2 };
};

export interface IInterfacePageProps {
  theme: ThemeChoice;
  palette: TPalette;
  textSize: PersonSettings['textSize'];
  textBusy: boolean;
  topTabs: boolean;
  paneAuto: boolean;
  paneAutoKinds: TPaneAutoKinds;
  language: TLanguage;
  languages: readonly TLanguage[];
  enterSends: boolean;
  sendImmediately?: boolean;
  onSendImmediately?: (on: boolean) => void;
  busy: ReadonlySet<string>;
  feedKinds: TShownKinds;
  links: ReactNode;
  navMenu: ReactNode;
  voiceLive: ReactNode;
  onTheme: (theme: ThemeChoice, from: IChangeOrigin) => void;
  onPalette: (palette: TPalette, from: IChangeOrigin) => void;
  onTextSize: (size: PersonSettings['textSize']) => void;
  onTopTabs: (on: boolean) => void;
  onPaneAuto: (on: boolean) => void;
  onPaneAutoKind: (kind: TPaneAutoKind, on: boolean) => void;
  onLanguage: (lang: TLanguage) => void;
  onEnterSends: (on: boolean) => void;
  onFeedKind: (kind: TShownKind, on: boolean) => void;
  onOpenSub: (sub: 'themes' | 'voice' | 'takes' | 'keys') => void;
  onOpenChatGpt?: () => void;
}

const InterfacePage = ({
  theme,
  palette,
  textSize,
  textBusy,
  topTabs,
  paneAuto,
  paneAutoKinds,
  language,
  languages,
  enterSends,
  sendImmediately = false,
  onSendImmediately,
  busy,
  feedKinds,
  links,
  navMenu,
  voiceLive,
  onTheme,
  onPalette,
  onTextSize,
  onTopTabs,
  onPaneAuto,
  onPaneAutoKind,
  onLanguage,
  onEnterSends,
  onFeedKind,
  onOpenSub,
  onOpenChatGpt,
}: IInterfacePageProps) => {
  const [feedOpen, setFeedOpen] = useState(false);
  const looks = useLooks();
  const ownLook = scopeLook(looks, ALL_SCOPE);
  const isRu = locale() === 'ru';

  const activeSceneId = (() => {
    if (!ownLook) return 'none';
    for (const s of QUICK_SCENES) {
      if (!s.presetId) continue;
      const preset = PRESETS.find((p) => p.id === s.presetId);
      if (preset && JSON.stringify(preset.look.bg) === JSON.stringify(ownLook.bg)) return s.id;
    }
    return 'custom';
  })();

  const feedEnabledCount = FEED_ROWS.filter((k) => feedKinds[k]).length;

  return (
    <>
      {/* Theme: 3 window miniatures */}
      <div className="hx-set__group">
        <div className="hx-set__group-title">{t('next.settings.look.theme')}</div>
        {isDesktopPage() && <p className="hx-set__row-hint">{t('next.settings.look.desktopOwn')}</p>}
        <div className="hx-set__thm" role="radiogroup" aria-label={t('next.settings.look.theme')}>
          {THEMES.map((val) => (
            <button
              key={val}
              type="button"
              role="radio"
              aria-checked={val === theme}
              data-on={val === theme || undefined}
              onClick={(e) => val !== theme && onTheme(val, originOf(e))}
            >
              <span className="hx-set__mini" data-k={val} aria-hidden="true">
                <span className="hx-set__mini-s">
                  <i />
                  <i />
                  <i />
                </span>
                <span className="hx-set__mini-m">
                  <i />
                  <i />
                </span>
              </span>
              <span>{t(`next.settings.general.theme.${val}`)}</span>
            </button>
          ))}
        </div>
      </div>

      {/* Accent: 7 circles */}
      <div className="hx-set__group">
        <div className="hx-set__group-title">{t('next.settings.look.accent')}</div>
        <div className="hx-set__sw" role="radiogroup" aria-label={t('next.settings.look.accent')}>
          {PALETTES.map((val) => (
            <button
              key={val}
              type="button"
              role="radio"
              aria-checked={val === palette}
              data-p={val}
              data-on={val === palette || undefined}
              onClick={(e) => val !== palette && onPalette(val, originOf(e))}
            >
              <i aria-hidden="true" />
              <span>{t(`next.settings.look.palette.${val}`)}</span>
            </button>
          ))}
        </div>
      </div>

      {/* Live background: 5 previews + 6th tile to All themes & backgrounds */}
      <div className="hx-set__group">
        <div className="hx-set__group-title">{t('next.settings.look.liveBg')}</div>
        <div className="hx-set__scn">
          {QUICK_SCENES.map((s) => {
            const on = activeSceneId === s.id;
            return (
              <button
                key={s.id}
                type="button"
                data-on={on || undefined}
                onClick={() => {
                  if (!s.presetId) {
                    putLook(ALL_SCOPE, null);
                    return;
                  }
                  const preset = PRESETS.find((p) => p.id === s.presetId);
                  if (preset) putLook(ALL_SCOPE, preset.look);
                }}
              >
                <span className="hx-set__sv" data-s={s.id} aria-hidden="true">
                  {s.id === 'none' && (isRu ? 'Обычный' : 'Plain')}
                </span>
                <span>{isRu ? s.labelRu : s.labelEn}</span>
              </button>
            );
          })}
          <button
            type="button"
            data-on={activeSceneId === 'custom' || undefined}
            onClick={() => onOpenSub('themes')}
          >
            <span className="hx-set__sv" data-s="more" aria-hidden="true">
              <Icon name="palette" size="sm" />
              <span>{`+${Math.max(1, PRESETS.length - 4)}`}</span>
            </span>
            <span>{t('next.settings.look.allThemes')}</span>
          </button>
        </div>
      </div>

      {/* Text size: live chat preview cards */}
      <div className="hx-set__group">
        <div className="hx-set__group-title">{t('next.settings.look.textSize')}</div>
        <div className="hx-set__szs" role="radiogroup" aria-label={t('next.settings.look.textSize')}>
          {TEXT_SIZES.map((val) => (
            <button
              key={val}
              type="button"
              role="radio"
              aria-checked={val === textSize}
              data-on={val === textSize || undefined}
              disabled={textBusy}
              onClick={() => val !== textSize && onTextSize(val)}
            >
              <span className="hx-set__szp" style={{ fontSize: `${SIZE_PX[val]}px` }} aria-hidden="true">
                <em>{isRu ? 'Собери релиз' : 'Ship release'}</em>
                <i>{isRu ? 'Готово, проверяю тесты' : 'Done, running tests'}</i>
              </span>
              <span>{t(`next.settings.general.textSize.${val}`)}</span>
            </button>
          ))}
        </div>
      </div>

      {/* Section divider: Window & chat (board #139) */}
      <h2 className="hx-set__sech">{t('next.settings.general.look')}</h2>

      {/* Window & chat with elbow-nested sub-rows */}
      <Group>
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
            <div key={kind} className="hx-set__row is-nest">
              <div className="hx-set__row-text">
                <span className="hx-set__row-label">{t(`next.settings.general.paneAuto.${kind}`)}</span>
              </div>
              <button
                type="button"
                role="switch"
                className="hx-switch"
                aria-checked={paneAutoKinds[kind]}
                aria-label={t(`next.settings.general.paneAuto.${kind}`)}
                onClick={() => onPaneAutoKind(kind, !paneAutoKinds[kind])}
              />
            </div>
          ))}
        <MenuRow
          label={t('next.settings.general.language')}
          hint={t('next.settings.general.language.hint')}
          value={language}
          choices={languages.map((lang) => ({ value: lang, label: LANGUAGE_NAMES[lang], sub: null }))}
          onPick={(value) => onLanguage(parseLanguage(value, true) ?? 'en')}
        />
      </Group>

      {/* Work (Enter sends — Day start lives in Models -> Limit reset per board #139) */}
      <Group title={t('next.settings.general.work')}>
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
      </Group>

      {/* Links from chat */}
      {links}

      {/* Collapsible «What to show in feed» */}
      <Group title={t('next.settings.general.feed')}>
        <button
          type="button"
          className="hx-set__row hx-set__rowgo"
          aria-expanded={feedOpen}
          onClick={() => setFeedOpen((v) => !v)}
        >
          <div className="hx-set__row-text">
            <span className="hx-set__row-label">{t('next.settings.look.feedShow')}</span>
            <span className="hx-set__row-hint">
              {t('next.settings.look.feedCount', { on: feedEnabledCount, total: FEED_ROWS.length })}
            </span>
          </div>
          <span className="hx-set__rowgo-meta">
            <Icon name={feedOpen ? 'chevron-up' : 'chevron-down'} size="sm" />
          </span>
        </button>
        {feedOpen && (
          <>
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
          </>
        )}
      </Group>

      {/* Left menu customization */}
      {navMenu}

      {/* Section divider: Voice & keys (board #139) */}
      <h2 className="hx-set__sech">{t('next.settings.look.voiceKeys')}</h2>

      {/* Voice mode + sub-pages (Voice input, Takes, Shortcuts) */}
      {voiceLive}
      <Group>
        {onOpenChatGpt && (
          <button type="button" className="hx-set__row hx-set__rowgo" onClick={onOpenChatGpt}>
            <span className="hx-set__pm2-lg">
              <i className="hx-agent" data-agent="codex" aria-hidden="true" />
            </span>
            <div className="hx-set__row-text">
              <span className="hx-set__row-label">{t('next.settings.look.voiceMode')}</span>
              <span className="hx-set__row-hint">ChatGPT</span>
            </div>
            <span className="hx-set__rowgo-meta">
              <Icon name="chevron-right" size="sm" />
            </span>
          </button>
        )}
        {(
          [
            { id: 'voice', icon: 'mic' },
            { id: 'takes', icon: 'audio-lines' },
            { id: 'keys', icon: 'keyboard' },
          ] as const
        ).map((row) => (
          <button
            key={row.id}
            type="button"
            className="hx-set__row hx-set__rowgo"
            onClick={() => onOpenSub(row.id)}
          >
            <span className="hx-set__pm2-lg">
              <Icon name={row.icon} size="sm" />
            </span>
            <div className="hx-set__row-text">
              <span className="hx-set__row-label">{t(`next.settings.section.${row.id}`)}</span>
            </div>
            <span className="hx-set__rowgo-meta">
              <Icon name="chevron-right" size="sm" />
            </span>
          </button>
        ))}
      </Group>
    </>
  );
};

export const ThemesSubPage = ({ onBack }: { onBack: () => void }) => (
  <>
    <button type="button" className="hx-set__subback" onClick={onBack}>
      <Icon name="chevron-left" size="sm" />
      <span>{t('next.settings.section.look')}</span>
    </button>
    <LookPanel scope={ALL_SCOPE} />
  </>
);

export default InterfacePage;
