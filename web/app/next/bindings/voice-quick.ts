// Simple commands without the router («простые команды без задержки»): the theme, the sidebar, the right pane,
// a page or a settings section, a chat by its name, «продолжи» a paused reading, «заверши разговор» — the person's whole
// phrase matched here and carried out at once, without the 2–5 s of the model. Anything longer, unclear or with a second
// part goes to the router (voice-router.ts) as before: a miss here costs only the router's time, a wrong hit costs the
// person's trust, so the patterns are narrow and the phrase must be short.
import type { IRoutePlan } from '@/next/bindings/voice-router';
import { feedRows, manualSetting, palettes, preferenceStatus } from './control-settings';
import type { SettingsSection } from '@/next/routes/routes';

export interface IQuickChat {
  id: string;
  title: string;
}

export interface IQuickContext {
  chats: readonly IQuickChat[];
  /** A long reading waits, paused («продолжи» goes on with it). */
  readingPaused: boolean;
  /** A board or a file is open for quick edits: «тёмная тема» may be the board's, not the app's. */
  overBoard: boolean;
}

/** Longer phrases carry more than one command, or a task: the router takes them. */
const MAX_WORDS = 7;

/** Lower case, «ё» as «е», no punctuation, single spaces. */
export const norm = (text: string): string =>
  text
    .toLowerCase()
    .replace(/ё/g, 'е')
    .replace(/[^\p{L}\p{N}\s-]/gu, ' ')
    .replace(/\s+/g, ' ')
    .trim();

const plan = (say: string, actions: IRoutePlan['actions']): IRoutePlan => ({ say, actions, ms: 0 });

// Courtesy around a command: «пожалуйста, открой настройки», «давай включи тёмную тему».
const POLITE = /^(?:(?:please|пожалуйста|давай|ну|так|а|слушай|можешь|можно)\s+)+|\s+(?:пожалуйста|please)$/u;

const OPEN = '(?:открой|откройте|покажи|перейди|переходи|зайди|иди|вернись|переключись|go to|open|show)';
const IN = '(?:\\s+(?:в|во|на|к|to))?';

const SECTION_WORDS: Record<SettingsSection, RegExp> = {
  models: /^(модел(?:и|ей)|аккаунт[аы]?|аккаунтов|подписки|провайдеров|accounts?|subscriptions?|providers?)$/,
  claude: /^(клод[а]?|claude)( code)?$/,
  codex: /^(кодекс[а]?|codex)$/,
  antigravity: /^(антигравити|антигравитации|anti ?gravity)$/,
  smart: /^(фонов(ые задачи|ых задач)|background tasks?)$/,
  connections: /^(подключени[яй]|трекеры|трекеров|приложения и подключения|приложений|apps|trackers?)$/,
  env: /^(окружени[ея]|сейф[а]?|секреты|секретов|скиллы?( и mcp)?|скиллов|навыки|браузер[а]?|safe|secrets?|skills?( and mcp)?|browser|environment|mcp)$/,
  look: /^(общие|основные|интерфейс[а]?|внешн(ий вид|его вида)|оформлени[ея]|языка|general|appearance|interface|language)$/,
  themes: /^(тем[аыу]?( и фоны)?|тем и фонов|фоны|фонов|themes?( and backgrounds)?|backgrounds?)$/,
  voice: /^(голос[а]?|голосов(ой ввод|ого ввода|ой режим|ого режима)|voice( input| mode)?)$/,
  takes: /^(записи|записей|записи диктовки|записей диктовки|диктовки|(dictation )?recordings?)$/,
  keys: /^((горячие |горячих |сочетания )?клавиш[и]?|клавиатуры|hotkeys?|keyboard( shortcuts?)?|shortcuts?)$/,
  notifications: /^(уведомлени[яй]|оповещени[яй]|notifications?)$/,
  desktop: /^(десктоп[а]?|настольного приложения|приложени[ея]|desktop( app)?|app)$/,
  hosts:
    /^((виртуальные |виртуальных )?машин[ы]?|серверы|серверов|дизайн[а]?|(virtual )?machines?|servers?|design)$/,
  more: /^(дополнительно|дополнительные|плагины|плагинов|обновления|обновлений|расширения|разработчика|бета|advanced|plugins?|beta|extensions?|developer|updates?)$/,
};

function settingsPage(s: string): IRoutePlan | null {
  const match =
    new RegExp(
      '^(?:' +
        OPEN +
        IN +
        '\\s+)?(?:мне )?(?:настройк(?:и|ах)|settings|preferences)(?: (?:для |for )?(.+))?$',
      'u',
    ).exec(s) ??
    new RegExp(
      '^(?:' + OPEN + IN + '\\s+)?(.+?)(?: в| in)? (?:настройк(?:и|ах)|settings|preferences)$',
      'u',
    ).exec(s);
  if (!match) return null;
  const name = match[1];
  const section = (Object.keys(SECTION_WORDS) as SettingsSection[]).find(
    (id) => id === name || SECTION_WORDS[id].test(name ?? ''),
  );
  if (name && !section) return null;
  return plan('Открываю настройки.', [{ do: 'open', page: 'settings', ...(section ? { section } : {}) }]);
}

const toggles: readonly [RegExp, string][] = [
  [
    /^(отправку (?:сообщений )?(по|через) (enter|энтер|вводу)|enter sends|send (on|with) enter)$/,
    'enterSends',
  ],
  [/^(звуки? уведомлений|звук оповещений|notification sounds?)$/, 'notificationSound'],
  [/^(верхние вкладки|вкладки сверху|top tabs)$/, 'topTabs'],
  [
    /^(автооткрытие (правой )?панели|автоматическое открытие (правой )?панели|auto[- ]open (right )?pane)$/,
    'paneAuto',
  ],
  [/^(превью (в ленте|документов)|предпросмотр в ленте|feed previews?)$/, 'preview'],
  [/^(крупные скриншоты|скриншоты крупно|большие скриншоты|large screenshots)$/, 'bigShots'],
  [/^(текст голосового разговора|текст звонка|voice transcript)$/, 'voiceText'],
  [/^(блок )?(сделано за ход|turn outputs)$/, 'made'],
];

const setting = (key: string, value: string) => {
  const action = { do: 'setting', key, value };
  return plan(preferenceStatus(action), [action]);
};

/** Only entire commands. Keep board edits and names of chats out of the preferences path. */
export function quickSettings(spoken: string, overBoard = false): IRoutePlan | null {
  if (spoken.length > 200 || /[;&|$<>#=\r\n]/u.test(spoken.replace(/ & /g, ' and '))) return null;
  let s = norm(spoken.replace(/ & /g, ' and ')).replace(
    /^(?:привет|hey|hello) (?:харнесли|хар несли|harnessly) /,
    '',
  );
  for (let i = 0; i < 3; i++) s = s.replace(POLITE, '').trim();
  const page = settingsPage(s);
  if (page) return page;
  // Do not hand a request for sensitive switches to a chat as a fallback.
  if (
    /^(?:включи|активируй|разреши|выдай|дай|enable|allow|grant|turn on|activate) (?:микрофон|голосовую активацию|автоматическое подтверждение|все разрешения|все доступы|автоподтверждение|автосогласие|доступ|разрешения|автоотправку|отправку сразу|(?:the )?(?:mic|microphone|voice activation|microphone permissions|all permissions|permissions?|auto[- ]?approve|auto[- ]?send|bypass permissions))(?: |$)/u.test(
      s,
    )
  )
    return plan(manualSetting, []);
  if (overBoard && !/(?:интерфейса|приложения|в приложении|app|interface|harnessly)/.test(s)) return null;
  s = s
    .replace(/ (?:интерфейса|приложения|в приложении|in the app|for the app|harnessly)$/, '')
    .replace(/^(?:в приложении |in the app )/, '');
  const toggle = /^(включи|выключи|отключи|enable|disable|turn on|turn off) (.+)$/.exec(s);
  if (toggle?.[1] && toggle[2]) {
    const what = toggle[2];
    const key =
      toggles.find(([pattern]) => pattern.test(what))?.[1] ??
      feedRows.find(
        ([, ru, en]) => what === ru + ' в ленте' || what === en + ' in the feed' || what === en + ' in feed',
      )?.[0];
    if (key) return setting(key, /^(включи|enable|turn on)$/.test(toggle[1]) ? 'on' : 'off');
  }
  const clean = s.replace(
    /^(?:(?:включи|поставь|установи|верни|переключи|смени|сделай|выбери)(?: (?:на|мне))?|set|use|switch to|enable|turn on) /,
    '',
  );
  const theme =
    /^(темн(?:ая|ую|ый)|светл(?:ая|ую|ый)|ночн(?:ая|ую|ой)|дневн(?:ая|ую|ой)|системн(?:ая|ую|ый)|dark|light|system)(?: (?:тему|тема|режим|оформление|mode|theme))?$/.exec(
      clean,
    ) ??
    /^(?:тема|тему|оформление|theme) (?:на |to )?(как в системе|системная|системную|dark|light|system)$/.exec(
      clean,
    );
  if (theme) {
    const value = /^(темн|ночн|dark)/.test(theme[1]!)
      ? 'dark'
      : /^(светл|дневн|light)/.test(theme[1]!)
        ? 'light'
        : 'system';
    const action = { do: 'theme', value };
    return plan(preferenceStatus(action), [action]);
  }
  const size =
    /^(мелкий|маленький|средний|обычный|крупный|большой|small|medium|normal|large) (?:текст|шрифт|text|font)$/.exec(
      clean,
    ) ??
    /^(?:размер (?:шрифта|текста)|текст|шрифт|(?:text|font) size) (?:на |to )?(мелкий|маленький|средний|обычный|крупный|большой|small|medium|normal|large)$/.exec(
      clean,
    );
  if (size)
    return setting(
      'textSize',
      /^(мелкий|маленький|small)$/.test(size[1]!)
        ? 's'
        : /^(большой|крупный|large)$/.test(size[1]!)
          ? 'l'
          : 'm',
    );
  if (/^(компактный вид( ленты)?|компактную ленту|compact feed)$/.test(clean))
    return setting('density', 'compact');
  if (/^(полный вид( ленты)?|полную ленту|full feed)$/.test(clean)) return setting('density', 'full');
  const palette = /^(?:палитру|палитра|palette) (?:на |to )?(\S+)$/.exec(clean)?.[1];
  if (palette) {
    const index = ['графит', 'полночь', 'лес', 'песок', 'роза', 'лагуна', 'контраст'].indexOf(palette);
    const value = palettes[index] ?? palettes.find((p) => p === palette);
    if (value) return setting('palette', value);
  }
  const day = /^(?:начало дня|day start) (?:в |на |to |at )?([01]?\d|2[0-3])(?: часа| часов| час| 00)?$/.exec(
    clean,
  );
  if (day) return setting('dayStartHour', String(Number(day[1])));
  const mascot =
    /^(?:маскот[а]?(?: голоса)?|(?:voice )?mascot) (?:на |to )?(лицо|человечек|буква h|h|face)$/.exec(clean);
  if (mascot) return setting('voiceMascot', mascot[1]?.endsWith('h') ? 'h' : 'face');
  if (/^(?:голос по умолчанию|voice delivery) (?:только результат|result only|to result only)$/.test(clean))
    return setting('voiceDelivery', 'result');
  if (/^(?:голос по умолчанию|voice delivery) (?:по ходу|narrate|to narrate)$/.test(clean))
    return setting('voiceDelivery', 'narrate');
  const voice = /^(?:голос ассистента|голос|assistant voice|voice) (?:на |to )?([a-z][a-z0-9-]{0,40})$/.exec(
    clean,
  );
  if (voice && clean !== s && !/^(?:enable|turn on|включи) /.test(s)) return setting('voice', voice[1]!);
  return null;
}

const PAGE_WORDS: readonly [RegExp, string, string][] = [
  [/^(?:главн\S*|домой|home|начал\S*|стартов\S*)(?:\s+(?:страниц\S*|экран\S*|page))?$/, 'home', 'Главная'],
  [/^(?:задач\S*|мр\S*|merge requests?|tasks?)$/, 'tasks', 'Задачи'],
  [/^(?:приложени\S*|apps?)$/, 'apps', 'Приложения'],
  [/^(?:дизайн\S*|синопи\S*|sinopia|design)$/, 'designly', 'Дизайн'],
  [/^(?:статистик\S*|stats)$/, 'stats', 'Статистика'],
  [/^(?:эффективност\S*)$/, 'efficiency', 'Эффективность'],
  [/^(?:ревью|review)$/, 'review', 'Ревью'],
  [/^(?:обучени\S*|уроки|learn)$/, 'learn', 'Обучение'],
  [/^(?:помощ\S*|справк\S*|help)$/, 'help', 'Помощь'],
  [/^(?:управлени\S*|manage)$/, 'manage', 'Управление'],
];

const PANE_TABS: readonly [RegExp, string, string][] = [
  [/^(?:терминал\S*|terminal)$/, 'terminal', 'Терминал'],
  [/^(?:браузер\S*|browser)$/, 'browser', 'Браузер'],
  [/^(?:файл\S*|files)$/, 'files', 'Файлы'],
  [/^(?:изменени\S*|дифф?\S*|changes|diff)$/, 'changes', 'Изменения'],
  [/^(?:план|plan)$/, 'plan', 'План'],
];

/** Two forms of one word: «доску», «доска», «доской» share all but their last two letters. */
const sameWord = (a: string, b: string) => {
  let n = 0;
  while (n < a.length && n < b.length && a[n] === b[n]) n++;
  return n >= Math.max(3, Math.min(a.length, b.length) - 2);
};
const STOP = new Set([
  'чат',
  'чата',
  'чате',
  'про',
  'где',
  'тот',
  'там',
  'который',
  'наш',
  'мой',
  'с',
  'в',
  'на',
  'по',
  'и',
]);

/** The one chat whose title holds every word of `name`; null when none or several do. */
export const chatByName = (name: string, chats: readonly IQuickChat[]): IQuickChat | null => {
  const words = norm(name)
    .split(' ')
    .filter((w) => w.length >= 2 && !STOP.has(w));
  if (words.length === 0) return null;
  const hits = chats.filter((c) => {
    const title = norm(c.title).split(' ');
    return words.every((w) => title.some((x) => sameWord(w, x)));
  });
  return hits.length === 1 ? (hits[0] ?? null) : null;
};

/** The plan for a simple command, or null when it is not one (the router takes it). */
export const quickPlan = (spoken: string, ctx: IQuickContext): IRoutePlan | null => {
  const preference = quickSettings(spoken, ctx.overBoard);
  if (preference) return preference;
  let s = norm(spoken);
  for (let i = 0; i < 3; i++) s = s.replace(POLITE, '').trim();
  if (!s || s.split(' ').length > MAX_WORDS) return null;

  // The sidebar: «скрой боковую панель», «покажи сайдбар», «сверни список чатов».
  const side =
    /^(скрой|спрячь|закрой|сверни|убери|покажи|открой|разверни|верни|hide|show)\s+(?:боков\S*\s+(?:панел\S*|меню)|сайдбар\S*|sidebar|список чатов|левую панель|панель слева)$/u.exec(
      s,
    );
  if (side) {
    const open = /^(покажи|открой|разверни|верни|show)/.test(side[1] ?? '');
    return plan(open ? 'Боковая панель открыта.' : 'Боковая панель скрыта.', [{ do: 'sidebar', open }]);
  }

  // The right pane: «закрой правую панель», «открой терминал».
  const pane = /^(закрой|скрой|спрячь|убери|открой|покажи)\s+(?:правую панель|панель справа)$/u.exec(s);
  if (pane) {
    const open = /^(открой|покажи)/.test(pane[1] ?? '');
    return plan(open ? 'Открыл панель.' : 'Закрыл панель.', [{ do: 'pane', open }]);
  }
  const tabWords = new RegExp(`^(?:открой|покажи)\\s+(?:мне\\s+)?(.+)$`, 'u').exec(s)?.[1];
  const tab = tabWords ? PANE_TABS.find(([re]) => re.test(tabWords)) : undefined;
  if (tab) return plan(`${tab[2]} открыт.`, [{ do: 'pane', open: true, tab: tab[1] }]);

  // A chat by its name: «открой чат про доску», «перейди в чат синопия».
  const chat = new RegExp(
    `^${OPEN}${IN}\\s+(?:чат\\S*|разговор\\S*|chat)\\s+(?:про\\s+|с\\s+|about\\s+)?(.+)$`,
    'u',
  ).exec(s);
  if (chat?.[1]) {
    const c = chatByName(chat[1], ctx.chats);
    if (!c) return null;
    return plan(`Открываю «${c.title}».`, [{ do: 'open_chat', chat: c.id }]);
  }

  // Pages: «открой задачи», «на главную», «домой».
  const page = new RegExp(`^(?:${OPEN}${IN}\\s+)?(.+)$`, 'u').exec(s);
  const pageWords = page?.[1]?.replace(/^(?:на|в|во)\s+/, '').replace(/\s+(?:страниц\S*|раздел\S*)$/u, '');
  const hasVerb = page?.[1] !== s;
  const target = pageWords ? PAGE_WORDS.find(([re]) => re.test(pageWords)) : undefined;
  // Without a verb only «домой» and «на главную»: a bare «задачи» may be the start of another phrase.
  if (target && (hasVerb || target[1] === 'home'))
    return plan(`${target[2]}.`, [{ do: 'open', page: target[1] }]);

  // A paused reading goes on.
  if (
    ctx.readingPaused &&
    /^(?:продолж\S*|дальше|читай дальше|continue|go on)(?:\s+(?:читать|чтение))?$/u.test(s)
  )
    return plan('Продолжаю.', [{ do: 'read_aloud', source: 'resume' }]);

  // The end of the talk.
  if (
    /^(?:(?:заверши|закончи|выключи|останови|прекрати)\s+(?:разговор|звонок|голос\S*(?:\s+режим)?|беседу)|отбой|end call|hang up)$/u.test(
      s,
    )
  )
    return plan('До связи.', [{ do: 'stop' }]);

  return null;
};
