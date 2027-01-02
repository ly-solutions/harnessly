// The same closed set of operations for Desktop, quick speech and untrusted model plans.
// Never forward an action's key as a patch path, storage key, or native operation.
import Router from '@/platform/router';
import { goTo, parseRoute, ROUTE, SETTINGS_SECTIONS } from '@/next/routes/routes';
import type { FeedKind } from '@/next/stores/feed-kinds';
import type { TPalette } from '@/platform/theme';
import type { MachineId } from '@/next/protocol/v2';
import type { PersonSettings } from '@/next/stores/me';
import type { IRouteAction } from './voice-router';

const switches = ['on', 'off'];
export const palettes = [
  'graphite',
  'midnight',
  'forest',
  'sand',
  'rose',
  'lagoon',
  'contrast',
] satisfies TPalette[];
const themes = ['light', 'dark', 'system'];
export const feedRows = [
  ['artifact', 'артефакты', 'artifacts'],
  ['design', 'дизайны', 'designs'],
  ['doc', 'документацию', 'documentation'],
  ['mr', 'мердж реквесты', 'merge requests'],
  ['commit', 'коммиты', 'commits'],
  ['task', 'задачи', 'tasks'],
  ['stand', 'стенды', 'stands'],
  ['file', 'файлы', 'files'],
] as const satisfies readonly [FeedKind, string, string][];
const choices = [
  ...feedRows.map(([key, ru, en]) => ({
    key,
    label: 'Карточки в ленте / feed cards — ' + ru + ' / ' + en,
    values: switches,
  })),
  {
    key: 'voiceDelivery',
    label: 'Рассказ по ходу или только результат / default voice narration',
    values: ['narrate', 'result'],
  },
  { key: 'voiceText', label: 'Текст голосового разговора в поле / show voice transcript', values: switches },
  { key: 'enterSends', label: 'Отправка по Enter / Enter sends', values: switches },
  { key: 'voiceMascot', label: 'Маскот голоса / voice mascot', values: ['h', 'face'] },
  { key: 'textSize', label: 'Размер текста / text size', values: ['s', 'm', 'l'] },
  { key: 'density', label: 'Вид ленты / feed density', values: ['compact', 'full'] },
  {
    key: 'dayStartHour',
    label: 'Начало дня по Москве / day start MSK',
    values: Array.from({ length: 24 }, (_, i) => String(i)),
  },
  { key: 'palette', label: 'Палитра / palette', values: palettes },
  { key: 'notificationSound', label: 'Звук уведомлений / notification sounds', values: switches },
  { key: 'topTabs', label: 'Верхние вкладки / top tabs', values: switches },
  { key: 'paneAuto', label: 'Автооткрытие панели / auto-open pane', values: switches },
  { key: 'preview', label: 'Превью в ленте / feed previews', values: switches },
  { key: 'bigShots', label: 'Крупные скриншоты / large screenshots', values: switches },
  { key: 'made', label: 'Сделано за ход / turn outputs', values: switches },
] as const;

export const settingCatalog = (s: PersonSettings | null) =>
  choices.map(({ key, label, values }) => {
    let now = '';
    if (s) {
      if (key === 'enterSends') now = s.enterSends ? 'on' : 'off';
      if (key === 'textSize' || key === 'voiceMascot' || key === 'density' || key === 'dayStartHour')
        now = String(s[key]);
    }
    return { key, label, values, now };
  });

export const settingFailure = 'Не удалось подтвердить изменение настройки. Проверьте её в приложении.';
export const manualSetting = 'Эту настройку нужно изменить вручную в приложении.';

// The model's proposed success line can name a different value. Say only what the store confirmed.
export function preferenceStatus(a: IRouteAction): string {
  if (a.do === 'theme')
    return a.value === 'dark'
      ? 'Тёмная тема.'
      : a.value === 'light'
        ? 'Светлая тема.'
        : 'Тема как в системе.';
  if (a.key === 'voice' || a.key === 'voiceText' || a.key === 'voiceDelivery')
    return 'Настройка сохранена для следующих звонков.';
  if (a.key === 'dayStartHour') return 'Начало дня в ' + a.value + ':00 по Москве.';
  if (a.key === 'textSize')
    return a.value === 's' ? 'Мелкий текст.' : a.value === 'l' ? 'Крупный текст.' : 'Средний размер текста.';
  if (a.key === 'density') return a.value === 'compact' ? 'Компактный вид ленты.' : 'Полный вид ленты.';
  if (a.key === 'voiceMascot') return a.value === 'face' ? 'Маскот с лицом.' : 'Маскот с буквой H.';
  if (a.key === 'enterSends')
    return a.value === 'on' ? 'Отправка по Enter включена.' : 'Отправка по Enter выключена.';
  return 'Настройка применена в этом окне.';
}

export function openSettings(name?: string): boolean {
  const section = SETTINGS_SECTIONS.find((id) => id === name) ?? null;
  if (name && !section) return false;
  goTo({ kind: ROUTE.settings, section });
  const route = parseRoute(Router.asPath);
  return route.kind === ROUTE.settings && route.section === section;
}

async function save(patch: Partial<PersonSettings>) {
  const { patchSettings, meStore } = await import('@/next/stores/me');
  const result = await patchSettings(patch);
  const current = meStore.get();
  if (result.r !== 'accepted' || current.k !== 'ready') return false;
  return (Object.keys(patch) as (keyof PersonSettings)[]).every(
    (key) => result.me.settings[key] === patch[key] && current.me.settings[key] === patch[key],
  );
}

async function appearance(key: 'hl-theme' | 'hl-palette', value: string, setTheme?: (value: string) => void) {
  const { nativeShellNow } = await import('@/next/lib/native/native');
  const { readLocal, writeLocal } = await import('@/next/stores/synced-prefs');
  const shell = nativeShellNow();
  if (shell?.has('desktop.control')) {
    const { readAppearance } = await import('@/next/stores/desktop-appearance');
    await shell.call('desktop.call', { op: 'appearance.set', args: { values: { [key]: value } } });
    const saved = readAppearance(await shell.call('desktop.call', { op: 'appearance', args: {} }));
    if (saved?.[key] !== value) return false;
    writeLocal(key, value);
  } else if (key === 'hl-theme' && setTheme) {
    setTheme(value);
  } else {
    const { notePrefWrite } = await import('@/next/core/pref-write');
    writeLocal(key, value);
    if (readLocal(key) !== value) return false;
    notePrefWrite(key);
  }
  return readLocal(key) === value;
}

export async function applyPreference(
  a: IRouteAction,
  machine: MachineId | null,
  setTheme?: (value: string) => void,
): Promise<boolean> {
  const { key, value } = a;
  if (typeof value !== 'string' || !value) return false;
  if (a.do === 'theme') return themes.includes(value) && appearance('hl-theme', value, setTheme);
  if (a.do !== 'setting') return false;
  if (key !== 'voice' && !choices.some((c) => c.key === key && c.values.some((v) => v === value)))
    return false;
  const on = value === 'on';
  if (key === 'voice' || key === 'voiceDelivery' || key === 'voiceText') {
    if (!machine || !/^[\p{L}\p{N}_.-]{1,64}$/u.test(value)) return false;
    const { loadVoiceState, saveVoiceSettings, settingsOf } = await import('@/next/features/voice-live/api');
    const st = await loadVoiceState(machine);
    if (!st.ready) return false;
    if (key === 'voiceDelivery') {
      return (await saveVoiceSettings(machine, { ...settingsOf(st), delivery: value })).delivery === value;
    }
    if (key === 'voiceText') {
      const talk = on ? 'text' : 'voice';
      return (await saveVoiceSettings(machine, { ...settingsOf(st), talk })).talk === talk;
    }
    const matches = st.voices.filter((v) => v.toLowerCase() === value.toLowerCase());
    const voice = matches[0];
    if (!voice || matches.length !== 1) return false;
    return (await saveVoiceSettings(machine, { ...settingsOf(st), voice })).voice === voice;
  }
  const feed =
    key === 'made' || key === 'preview' || key === 'bigShots'
      ? key
      : feedRows.find(([id]) => id === key)?.[0];
  if (feed) {
    const { setFeedKind, feedKindsSnapshot } = await import('@/next/stores/feed-kinds');
    setFeedKind(feed, on);
    return feedKindsSnapshot()[feed] === on;
  }
  switch (key) {
    case 'enterSends':
      return save({ enterSends: on });
    case 'textSize':
      return (value === 's' || value === 'm' || value === 'l') && save({ textSize: value });
    case 'voiceMascot':
      return (value === 'h' || value === 'face') && save({ voiceMascot: value });
    case 'density':
      return (value === 'compact' || value === 'full') && save({ density: value });
    case 'dayStartHour':
      return save({ dayStartHour: Number(value) });
    case 'palette':
      return appearance('hl-palette', value);
    case 'notificationSound': {
      const { setNotify, notifySnapshot } = await import('@/next/stores/notices');
      setNotify({ sound: on });
      return notifySnapshot().sound === on;
    }
    case 'topTabs': {
      const { setTopTabs, TOP_TABS_KEY } = await import('@/next/stores/tabs');
      setTopTabs(on);
      return window.localStorage.getItem(TOP_TABS_KEY) === (on ? '1' : '0');
    }
    case 'paneAuto': {
      const { setPaneAuto, paneAutoStateSnapshot } = await import('@/next/stores/pane-auto');
      setPaneAuto(on);
      return paneAutoStateSnapshot().on === on;
    }
    default:
      return false;
  }
}
