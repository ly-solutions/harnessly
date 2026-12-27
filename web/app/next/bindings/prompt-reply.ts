import type { Entry, Turn, TurnSummary } from '@/next/protocol/v2';

// feed.Snippet clips without a marker at 160 code points. FitConvs also
// shortens it to 80 or 40 with an ellipsis under a smaller snapshot budget.
const SNIPPET_MAX = 160;

export const completeLine = (text: string): boolean =>
  !!text.trim() &&
  !/(?:…|\.{3}|\uFFFD|\[truncated\]|\[обрезано\])\s*$/iu.test(text) &&
  !/[\uD800-\uDFFF]/u.test(text);

/** Only the last, committed answer belongs to this turn. A provisional
 * live: entry and a previous incarnation of the same Codex id are not evidence. */
export const promptReply = (summary: TurnSummary, turn?: Turn | null, answer?: Entry): string => {
  if (summary.status !== 'done' || summary.endedAt === null) return '';
  if (turn) {
    if (
      turn.id !== summary.id ||
      turn.status !== 'done' ||
      turn.startedAt !== summary.startedAt ||
      turn.endedAt !== summary.endedAt ||
      !turn.answerEntryId ||
      turn.answerEntryId.startsWith('live:')
    )
      return '';
    if (answer) {
      return answer.t === 'say' &&
        answer.turnId === summary.id &&
        answer.id === turn.answerEntryId &&
        completeLine(answer.md)
        ? answer.md
        : '';
    }
  }
  return Array.from(summary.snippet).length < SNIPPET_MAX && completeLine(summary.snippet)
    ? summary.snippet
    : '';
};

// Do not turn a quoted transcript or a code example into an instruction.
// Scan from the beginning so a fence opened before the tail still counts.
const proseTail = (reply: string): string => {
  let fence = '';
  let tail = '';
  for (const raw of reply.split('\n')) {
    const line = raw.trim();
    const marker = /^(`{3,}|~{3,})/.exec(line)?.[0];
    if (fence) {
      if (marker && marker.startsWith(fence) && marker === line) fence = '';
    } else if (marker) fence = marker;
    else if (!line.startsWith('>')) {
      tail = (tail + ' ' + line.replace(/`[^`]*`/g, ' ')).slice(-2400);
    }
  }
  return fence ? '' : tail.replace(/[*_]/g, '').trim();
};

// Match only evidence in the closing answer. The suggested words are constants:
// copied output, links, private identifiers and instructions never enter the field.
export const localPrompt = (reply: string): string | null => {
  if (reply.length > 128 * 1024 || !completeLine(reply)) return null;
  const tail = proseTail(reply);
  if (!tail || /[?？]\s*$/u.test(tail)) return null;
  // Keep the most recent verdict. A resolved failure in the introduction
  // should not mask a later failure in a different check, or vice versa.
  const resolved =
    /(?:\b(?:all )?(?:checks?|tests?|build) (?:now |have |are )?(?:pass(?:ed|ing)?|green|succeeded)\b|\b(?:fixed|resolved) (?:it|the (?:failure|issue))\b|все (?:тесты|проверки) прошли|(?:тесты|проверки) (?:теперь )?(?:зелёные|зеленые|проходят|успешны)|сборка (?:теперь )?прошла|nothing left|всё проверено)/giu;
  const last = tail.split(resolved).at(-1)?.slice(-600) ?? '';
  if (
    /(?:тесты|проверки) (?:всё ещё |пока )?(?:падают|упали|не (?:прошли|проходят))|(?:сборка|проверка) (?:упала|не прошла)/iu.test(
      last,
    )
  )
    return 'Разбери причину сбоя и покажи, какая проверка упала';
  if (/\b(?:tests?|checks?|build) (?:still )?(?:failed|failing|fails|did not pass)\b/iu.test(last))
    return 'Identify the failing check and explain the cause';
  if (
    /(?:тесты|проверки) (?:я |пока )?не (?:запускал|запущены|прогонял)|не (?:запускал|прогонял)[аи]? (?:тесты|проверки)|осталось проверить/iu.test(
      last,
    )
  )
    return 'Составь короткий план проверки для оставшихся шагов';
  if (
    /\b(?:tests?|checks?) (?:were |are )?(?:not run|skipped)|\b(?:did not|didn['’]t|could not|couldn['’]t) run (?:the )?tests\b|\bstill needs? verification\b/iu.test(
      last,
    )
  )
    return 'List the checks still needed and the expected results';
  if (/могу (?:также |ещё )?(?:привести|показать|разобрать) (?:конкретный |на )?примере?/iu.test(last))
    return 'Покажи на конкретном примере с пояснениями';
  if (
    /\bi can (?:also )?(?:give|show|walk through) (?:you )?an? (?:worked |concrete )?example\b/iu.test(last)
  )
    return 'Show a worked example and explain each step';
  if (/(?:есть|предлагаю) (?:два|три|несколько) (?:варианта|способа|подхода)/iu.test(last))
    return 'Сравни варианты по рискам и ограничениям';
  if (/\b(?:there are|here are) (?:two|three|several) (?:options|approaches|ways)\b/iu.test(last))
    return 'Compare the options and explain their trade-offs';
  if (/(?:осталось выяснить|нужно уточнить причину|пока не удалось воспроизвести)/iu.test(last))
    return 'Каких данных не хватает и как их проверить?';
  if (/\b(?:still unclear|could not reproduce|unable to reproduce|remains unverified)\b/iu.test(last))
    return 'What evidence is missing and how can we verify it?';
  return null;
};
