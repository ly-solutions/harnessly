// Deliberately narrow phrases. A longer task stays intact for the voice router.
export type ControlCommand =
  | { kind: 'window' | 'chat'; name: string }
  | { kind: 'browser'; url: string }
  | { kind: 'scroll'; direction: 'up' | 'down' }
  | { kind: 'page'; action: 'top' | 'bottom' | 'back' | 'forward' | 'reload' | 'next' | 'previous' | 'clear' }
  | { kind: 'locate'; text: string }
  | { kind: 'design'; name: string; page: string; edit: boolean }
  | { kind: 'edit'; words: string }
  | { kind: 'computer'; words: string }
  | { kind: 'server-browser'; words: string }
  | { kind: 'guest-browser'; words: string }
  | {
      kind: 'pane';
      tab: 'files' | 'changes' | 'artifacts' | 'subagents' | 'plan' | 'tools' | 'terminal' | 'close';
    }
  | { kind: 'console' }
  | { kind: 'undo' }
  | { kind: 'stop' };

export const controlCommand = (input: string): ControlCommand | null => {
  const words = input
    .trim()
    .replace(/^(?:привет[, ]+(?:harnessly|харнесли|хар несли)[,!. ]+|пожалуйста[, ]+)/iu, '');
  // Reserve even empty or oversized requests. A rejected server task must never become a local prompt.
  const server =
    /^(?:(?:hey|hello)[, ]+harnessly[,!. ]+)?(?:(?:please|пожалуйста)[, ]+)?(?:в\s+серверном\s+браузере|in\s+(?:the\s+)?server\s+browser)(?=$|[\s,:.!?+—–-])[\s,:+—–-]*/iu.exec(
      words,
    );
  if (server) return { kind: 'server-browser', words: words.slice(server[0].length).trim() };
  const guest =
    /^(?:(?:hey|hello)[, ]+harnessly[,!. ]+)?(?:(?:please|пожалуйста)[, ]+)?(?:в\s+(?:чистом|изолированном)\s+браузере|in\s+(?:the\s+)?(?:guest|isolated)\s+browser)(?=$|[\s,:.!?+—–-])[\s,:+—–-]*/iu.exec(
      words,
    );
  if (guest) return { kind: 'guest-browser', words: words.slice(guest[0].length).trim() };
  if (!words || words.length > 2000) return null;
  const task =
    /^(?:пожалуйста[, ]+)?(?:на\s+(?:мо[её]м\s+)?(?:компьютере|маке)|через\s+компьютер|управляй\s+компьютером)(?=$|[\s,:.!?—–-])[\s,:.!?—–-]*(?:пожалуйста(?:$|[\s,:.!?—–-]+))?(.*)$/iu.exec(
      words,
    );
  if (task) return { kind: 'computer', words: task[1]?.trim() ?? '' };
  const edit = /^(?:на (?:этой )?доске|в синопии|на макете)[,: ]+(.+)$/iu.exec(words);
  if (edit?.[1])
    return /^(?:отмени|верни|отмени правку)[.!]?$/iu.test(edit[1])
      ? { kind: 'undo' }
      : { kind: 'edit', words: edit[1] };
  const clean = words.replace(/[.!?]+$/, '').trim();
  if (
    /^(?:закрой|скрой|сверни|close|hide)\s+(?:правую панель|панель справа|(?:the )?right pane)$/iu.test(clean)
  )
    return { kind: 'pane', tab: 'close' };
  if (/^(?:стоп|останови управление|stop)$/iu.test(clean)) return { kind: 'stop' };
  const phrase =
    /^(?:(?:найди|покажи|подсвети)(?: мне)? на (?:этой )?странице|find on (?:this )?page)[,: ]+(.+)$/iu.exec(
      clean,
    );
  if (phrase?.[1]) {
    const text = phrase[1].trim().replace(/^(?:«(.+)»|“(.+)”|"(.+)")$/u, '$1$2$3');
    return { kind: 'locate', text };
  }
  if (
    /^(?:(?:прокрути|пролистай|перейди) (?:в |к )?начал[оу] страницы|в начало страницы|scroll to (?:the )?top)$/iu.test(
      clean,
    )
  )
    return { kind: 'page', action: 'top' };
  if (
    /^(?:(?:прокрути|пролистай|перейди) (?:в |до )?кон(?:ец|ца) страницы|в конец страницы|scroll to (?:the )?bottom)$/iu.test(
      clean,
    )
  )
    return { kind: 'page', action: 'bottom' };
  if (/^(?:назад в браузере|в браузере назад|browser back)$/iu.test(clean))
    return { kind: 'page', action: 'back' };
  if (/^(?:впер[её]д в браузере|в браузере впер[её]д|browser forward)$/iu.test(clean))
    return { kind: 'page', action: 'forward' };
  if (/^(?:обнови страницу(?: в браузере)?|reload (?:the )?page)$/iu.test(clean))
    return { kind: 'page', action: 'reload' };
  if (/^(?:следующее совпадение|next match)$/iu.test(clean)) return { kind: 'page', action: 'next' };
  if (/^(?:предыдущее совпадение|previous match)$/iu.test(clean)) return { kind: 'page', action: 'previous' };
  if (/^(?:закрой поиск на странице|clear page search)$/iu.test(clean))
    return { kind: 'page', action: 'clear' };
  const scroll =
    /^(?:прокрути|пролистай|листай|проскролль|scroll)(?: страницу| в браузере)? (вверх|вниз|up|down)$/iu.exec(
      clean,
    );
  if (scroll) return { kind: 'scroll', direction: /^(вверх|up)$/iu.test(scroll[1]!) ? 'up' : 'down' };
  const open = /^(?:покажи|открой|перейди|переключись|open|show)(?: мне)?(?: в| на| к)? (.+)$/iu.exec(
    words,
  )?.[1];
  if (!open) return null;
  const tool = open
    .replace(/[.!?]+$/, '')
    .replace(/^the\s+/iu, '')
    .trim();
  if (
    /^(?:(?:терминал|консоль)(?: этого)? проекта|проектн(?:ый терминал|ую консоль)|project (?:terminal|shell))$/iu.test(
      tool,
    )
  )
    return { kind: 'console' };
  if (/^(?:терминал(?: агента)?|(?:agent )?terminal)$/iu.test(tool)) return { kind: 'pane', tab: 'terminal' };
  if (/^(?:файлы(?: проекта)?|(?:project )?files)$/iu.test(tool)) return { kind: 'pane', tab: 'files' };
  if (/^(?:изменения(?: проекта)?|дифф?|changes|diff)$/iu.test(tool)) return { kind: 'pane', tab: 'changes' };
  if (/^(?:артефакты|документы чата|artifacts)$/iu.test(tool)) return { kind: 'pane', tab: 'artifacts' };
  if (/^(?:сабчаты|подчаты|дочерние чаты|subagents|subchats)$/iu.test(tool))
    return { kind: 'pane', tab: 'subagents' };
  if (/^(?:план|plan)$/iu.test(tool)) return { kind: 'pane', tab: 'plan' };
  if (/^(?:инструменты|правую панель|панель справа|tools|right pane)$/iu.test(tool))
    return { kind: 'pane', tab: 'tools' };
  if (/^(?:браузер|браузере|browser)[.!]?$/iu.test(open)) return { kind: 'browser', url: '' };
  const address =
    /^(?:(?:сайт|страницу|странице|браузер|в браузере|website)\s+)?((?:https?:\/\/|(?:[\p{L}0-9-]+\.)+[\p{L}]{2,})[^\s]*)$/iu.exec(
      open,
    )?.[1];
  if (address) {
    try {
      const url = new URL(/^https?:\/\//i.test(address) ? address : 'https://' + address);
      if (url.username || url.password || !url.hostname) return null;
      return { kind: 'browser', url: url.href };
    } catch {
      return null;
    }
  }
  const short = open.replace(/[.!?]+$/, '').trim();
  if (
    /(?: и (?:затем |потом )?(?:сделай|нажми|открой|покажи|напиши|измени|найди)| затем | потом )/iu.test(
      short,
    )
  )
    return null;
  const chat = /^(?:(?:этот|текущий) )?(?:чат|chat)(?: (.+))?$/iu.exec(short);
  if (chat) {
    const name = chat[1] ?? '';
    const trimmed = name.replace(/(?:^| )в (?:новом|отдельном) окне$/iu, '');
    if (name !== trimmed) return { kind: 'window', name: trimmed };
    return { kind: 'chat', name: name.replace(/^про /iu, '') };
  }
  if (
    /^в (?:новом|отдельном) окне (?:этот )?чат$/iu.test(short) ||
    /^(?:новом|отдельном) окне (?:этот )?чат$/iu.test(short)
  )
    return { kind: 'window', name: '' };
  const design =
    /^(?:синопи[юи]|sinopia|дизайн|макет|проект синопии|доску)(?: (.+?))?(?:[, ]+страниц[ау] (.+?))?( в редакторе| для редактирования)?$/iu.exec(
      short,
    );
  if (design) return { kind: 'design', name: design[1] ?? '', page: design[2] ?? '', edit: !!design[3] };
  return null;
};

const nameOf = (s: string) =>
  s
    .toLowerCase()
    .replaceAll('ё', 'е')
    .replace(/[^\p{L}\d]+/gu, ' ')
    .trim();
export function uniqueTitle<T extends { title: string }>(items: readonly T[], name: string): T | undefined {
  const needle = nameOf(name);
  if (!needle) return;
  const exact = items.filter((c) => nameOf(c.title) === needle);
  const hits = exact.length
    ? exact
    : items.filter((c) => (' ' + nameOf(c.title) + ' ').includes(' ' + needle + ' '));
  return hits.length === 1 ? hits[0] : undefined;
}
