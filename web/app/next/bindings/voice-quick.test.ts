import { describe, expect, it } from 'vitest';
import { chatByName, quickPlan, type IQuickContext } from '@/next/bindings/voice-quick';

const ctx: IQuickContext = {
  chats: [
    { id: 'c1', title: 'Простая доска с примерными карточками' },
    { id: 'c2', title: 'Голосовой режим: роутер' },
    { id: 'c3', title: 'Тарифы и оплата' },
    { id: 'c4', title: 'Доска для тарифов' },
  ],
  readingPaused: false,
  overBoard: false,
};

const first = (text: string, c: IQuickContext = ctx) => quickPlan(text, c)?.actions[0] ?? null;

describe('quickPlan', () => {
  it('switches the theme', () => {
    expect(first('Включи тёмную тему')).toEqual({ do: 'theme', value: 'dark' });
    expect(first('светлая тема, пожалуйста')).toEqual({ do: 'theme', value: 'light' });
    expect(first('давай ночной режим')).toEqual({ do: 'theme', value: 'dark' });
    expect(first('тема как в системе')).toEqual({ do: 'theme', value: 'system' });
  });

  it('leaves a board its own theme unless the interface is named', () => {
    const board = { ...ctx, overBoard: true };
    expect(first('сделай тёмную тему', board)).toBeNull();
    expect(first('включи тёмную тему интерфейса', board)).toEqual({ do: 'theme', value: 'dark' });
  });

  it('does not take a task about a theme', () => {
    expect(first('сделай тёмную тему для лендинга')).toBeNull();
    expect(first('напиши статью про тёмную тему в интерфейсах')).toBeNull();
  });

  it('folds and opens the sidebar and the pane', () => {
    expect(first('скрой боковую панель')).toEqual({ do: 'sidebar', open: false });
    expect(first('покажи сайдбар')).toEqual({ do: 'sidebar', open: true });
    expect(first('закрой правую панель')).toEqual({ do: 'pane', open: false });
    expect(first('открой терминал')).toEqual({ do: 'pane', open: true, tab: 'terminal' });
  });

  it('opens settings and their sections', () => {
    expect(first('открой настройки')).toEqual({ do: 'open', page: 'settings' });
    expect(first('настройки голоса')).toEqual({ do: 'open', page: 'settings', section: 'voice' });
    expect(first('открой сейф в настройках')).toEqual({ do: 'open', page: 'settings', section: 'env' });
    expect(first('сделай настройки удобнее')).toBeNull();
  });

  it('opens pages', () => {
    expect(first('открой задачи')).toEqual({ do: 'open', page: 'tasks' });
    expect(first('на главную')).toEqual({ do: 'open', page: 'home' });
    expect(first('перейди в дизайн')).toEqual({ do: 'open', page: 'designly' });
    expect(first('задачи')).toBeNull();
  });

  it('opens a chat by a name only it has', () => {
    expect(first('открой чат про голосовой режим')).toEqual({ do: 'open_chat', chat: 'c2' });
    expect(first('перейди в чат тарифы и оплата')).toEqual({ do: 'open_chat', chat: 'c3' });
    // Two chats about a board: the router asks which.
    expect(first('открой чат доска')).toBeNull();
    expect(first('открой чат про космос')).toBeNull();
  });

  it('goes on with a paused reading only', () => {
    expect(first('продолжи')).toBeNull();
    expect(first('продолжи читать', { ...ctx, readingPaused: true })).toEqual({
      do: 'read_aloud',
      source: 'resume',
    });
  });

  it('ends the talk', () => {
    expect(first('заверши разговор')).toEqual({ do: 'stop' });
    expect(first('отбой')).toEqual({ do: 'stop' });
  });

  it('leaves long and compound phrases to the router', () => {
    expect(first('открой настройки и переключи модель на опус в этом чате')).toBeNull();
    expect(first('создай новый чат и сделай там синопию')).toBeNull();
    expect(first('переключи на опус')).toBeNull();
  });
});

describe('chatByName', () => {
  it('matches word forms', () => {
    expect(chatByName('доской с карточками', ctx.chats)?.id).toBe('c1');
    expect(chatByName('доска', ctx.chats)).toBeNull();
  });
});

describe('settings commands', () => {
  it.each([
    ['models', 'моделей', 'models'],
    ['claude', 'Клода', 'Claude Code'],
    ['codex', 'Кодекса', 'Codex'],
    ['antigravity', 'Антигравити', 'Antigravity'],
    ['smart', 'фоновых задач', 'background tasks'],
    ['connections', 'подключений', 'connections'],
    ['env', 'окружения', 'environment'],
    ['look', 'интерфейса', 'interface'],
    ['themes', 'тем и фонов', 'themes & backgrounds'],
    ['voice', 'голосового ввода', 'voice input'],
    ['takes', 'записей диктовки', 'recordings'],
    ['keys', 'горячих клавиш', 'keyboard shortcuts'],
    ['notifications', 'уведомлений', 'notifications'],
    ['desktop', 'приложения', 'desktop app'],
    ['hosts', 'виртуальных машин', 'virtual machines'],
    ['more', 'дополнительно', 'advanced'],
  ])('opens %s by its Russian and English titles', (section, ru, en) => {
    const target = { do: 'open', page: 'settings', section };
    expect(first('открой настройки ' + ru)).toEqual(target);
    expect(first('please open ' + en + ' settings')).toEqual(target);
    expect(first('settings ' + section)).toEqual(target);
  });
  it.each([
    ['Поставь крупный шрифт', 'textSize', 'l'],
    ['Set font size to small', 'textSize', 's'],
    ['Выключи отправку по Enter', 'enterSends', 'off'],
    ['Enable send on enter', 'enterSends', 'on'],
    ['Выбери маскота лицо', 'voiceMascot', 'face'],
    ['Set assistant voice to Alloy', 'voice', 'alloy'],
    ['Установи начало дня в 8:00', 'dayStartHour', '8'],
    ['Поставь палитру Лес', 'palette', 'forest'],
    ['Use compact feed', 'density', 'compact'],
    ['Turn off notification sounds', 'notificationSound', 'off'],
    ['Включи вкладки сверху', 'topTabs', 'on'],
    ['Disable auto-open pane', 'paneAuto', 'off'],
    ['Включи превью в ленте', 'preview', 'on'],
    ['Включи коммиты в ленте', 'commit', 'on'],
    ['Disable files in the feed', 'file', 'off'],
    ['Включи текст голосового разговора', 'voiceText', 'on'],
    ['Set voice delivery to result only', 'voiceDelivery', 'result'],
    ['Disable large screenshots', 'bigShots', 'off'],
    ['Включи блок «Сделано за ход»', 'made', 'on'],
  ])('%s', (phrase, key, value) => {
    expect(first(phrase)).toEqual({ do: 'setting', key, value });
  });
  it('keeps task and board words out of the preference path', () => {
    expect(first('сделай крупный текст', { ...ctx, overBoard: true })).toBeNull();
    expect(first('установи начало дня в 24')).toBeNull();
    expect(first('открой настройки голоса и отправь сообщение')).toBeNull();
    expect(first('switch to dark mode')).toEqual({ do: 'theme', value: 'dark' });
    expect(first('switch to dark mode; reboot')).toBeNull();
    expect(first('enable microphone')).toBeNull();
    expect(first('включи автоподтверждение')).toBeNull();
  });
});
