/// <reference lib="dom" />
import { expect, test, type Page, type TestInfo } from '@playwright/test';
import { SEEN_ALL } from '../app/next/features/whats-new/seen';
import { startRuntime, type Runtime } from './runtime';

const chat = 'tab-automation';
const models = [
  { provider: 'antigravity', model: 'Neon', effort: 'high' },
  { provider: 'antigravity', model: 'Neon', effort: 'medium' },
  { provider: 'antigravity', model: 'Gemini Pro' },
  { provider: 'qwen', model: 'Qwen Coder' },
];
const now = Date.UTC(2026, 11, 15, 9, 30);
const date = (hours = 0) => new Date(now + hours * 3600000).toISOString();
const name = 'Утренняя сводка';
const scriptName = 'Статус релиза';
const rule = (id: string, title: string) => ({
  id,
  name: title,
  enabled: true,
  model: '',
  updatedAt: date(-5),
  createdAt: date(-100),
  next: [date(21)],
  trigger: { schedule: { cron: '0 9 * * *', tz: 'Europe/Moscow' } },
  promptTemplate: 'Подготовь краткий план дня по календарю.',
  routine: {
    chatId: id === 'digest' ? chat : undefined,
    words: 'Каждое утро в 09:00',
    delivery: { channels: ['notice'] },
    modelChain: models.slice(0, 2),
    workflow: {
      version: 1,
      description: 'Собирает из почты и календаря краткий план дня. Отправляет сводку только вам.',
      steps: [
        { title: 'Собрать встречи', detail: 'Прочитать **календарь**.' },
        { title: 'Подготовить отчёт', detail: 'Упорядочить встречи по времени.' },
      ],
      format: 'Список встреч',
      example: 'В 10:30 — планирование.',
      onFailure: 'Не отправлять неполный отчёт.',
      grants: [{ connection: 'calendar', tools: ['list_events'], resources: ['id=personal'] }],
      sources: [{ label: 'Календарь', url: 'https://example.com/calendar' }],
    },
  },
  stats: { runs: 12, ok: 8, quiet: 3, failed: 1 },
  last: Array.from({ length: 12 }, (_, i) => ({
    id: id + '-' + i,
    at: date(-i * 24),
    status: i % 4 === 2 ? 'skipped' : 'done',
    outcome: i === 4 ? 'failed' : i % 4 === 2 ? 'quiet' : 'ok',
  })),
});
const history = (r: Pick<ReturnType<typeof rule>, 'id' | 'last'>) =>
  r.last.map((dot, index) => {
    const script = r.id === 'script';
    const summary =
      dot.status === 'skipped'
        ? 'Нет изменений'
        : dot.outcome === 'failed'
          ? 'Ошибка чтения'
          : script
            ? 'Статус релиза обновлён'
            : 'План дня готов';
    return {
      id: dot.id,
      ruleId: r.id,
      fingerprint: dot.id,
      createdAt: dot.at,
      finishedAt: new Date(Date.parse(dot.at) + 1200).toISOString(),
      status: dot.status,
      outcome: dot.outcome,
      attempts: 1,
      ...(!script && !index
        ? { conversationId: chat, actualModel: 'Neon', actualProvider: 'antigravity' }
        : {}),
      result: {
        summary,
        body: script ? '**Релиз завершён**\n\n```json\n{"status":"ok"}\n```' : 'Сводка на сегодня',
        artifacts: [
          { kind: 'doc', title: 'Протокол', url: 'https://example.com/report' },
          { kind: 'link', title: 'Недоверенная ссылка', url: 'javascript:alert(1)' },
        ],
      },
    };
  });

// Only the HTTP and socket boundary is substituted. Routing, the composer,
// the transcript and the right pane are the actual shell on both viewports.
async function install(page: Page) {
  const digest = rule('digest', name);

  const script = {
    ...rule('script', scriptName),
    routine: {
      words: 'Каждые 30 минут',
      delivery: { channels: ['notice'] },
      workflow: {
        execution: 'script',
        version: 1,
        description: 'Проверяет последний релиз и сообщает об изменениях.',
        steps: [{ title: 'Проверить статус', detail: 'Сравнить с предыдущей проверкой.' }],
      },
    },
  };
  const failed = rule('failed', 'Вопросы без ответа');
  failed.last[0].outcome = 'failed';
  const paused = rule('paused', 'Еженедельный отчёт');
  paused.enabled = false;
  const routines = [digest, failed, script, paused];
  const patches: unknown[] = [];
  const errors: string[] = [];
  page.on('pageerror', (err) => errors.push(err.message));
  page.on('console', (m) => {
    if (m.type() === 'error') errors.push(m.text().slice(0, 300));
  });
  await page.addInitScript((seen) => {
    localStorage.setItem('hx:whats-new', seen);
    localStorage.setItem('hx:learn-welcome', '1');
    localStorage.setItem('hl:language', 'ru');
  }, SEEN_ALL);
  const machine = {
    id: 'local',
    name: 'Desktop',
    host: 'localhost',
    reach: 'online',
    lastSeenAt: null,
    runtime: null,
    agents: [
      {
        provider: 'codex',
        version: '1',
        status: 'ready',
        models: [{ id: 'gpt-5', label: 'GPT-5', hint: '', efforts: ['high'], defaultEffort: 'high' }],
        canSwitchModel: true,
      },
    ],
  };
  const conversation = {
    id: chat,
    machineId: machine.id,
    projectId: null,
    cwd: '/project',
    provider: 'codex',
    model: null,
    title: 'Настройка сводки',
    titleSource: 'user',
    pinned: false,
    createdAt: now,
    lastActivityAt: now,
    lastPromptAt: now,
    state: { k: 'ready', since: now },
    seenAt: now,
    lastTurn: null,
    queue: { count: 0, paused: null },
    gate: null,
    rev: 1,
  };
  const feed = {
    turns: [],
    entries: [
      {
        id: 'x:1#0',
        turnId: null,
        at: now,
        rev: 1,
        t: 'user',
        text: 'Собирай план дня\n\n<automation-intent>\n{"action":"create"}\n</automation-intent>',
        clientId: null,
        attachments: [],
      },
    ],
    beforeTurnId: null,
    queue: { conversationId: chat, items: [], paused: null, rev: 1 },
    messages: [],
    questions: [],
    permissions: [],
    background: [],
    now: null,
  };
  await page.routeWebSocket(/\/api\/v2\/socket/, (ws) =>
    ws.onMessage((raw) => {
      const { f, ch, t } = JSON.parse(String(raw));
      const send = (v: unknown) => ws.send(JSON.stringify(v));
      if (f === 'hello')
        send({
          f: 'welcome',
          proto: 2,
          epoch: 'automation',
          serverTime: now,
          machine,
          features: [],
          limits: {
            maxQueue: 10,
            maxText: 100000,
            maxAttachments: 10,
            maxImageBytes: 100000,
            maxFileBytes: 100000,
            slowMs: 1000,
            cmdBudgetMs: 1000,
            cmdTimeoutMs: 3000,
          },
        });
      if (f === 'ping') send({ f: 'pong', t });
      if (f === 'sub')
        send({
          f: 'snapshot',
          ch,
          seq: 1,
          mode: 'replace',
          data:
            ch === 'machine'
              ? { machine }
              : ch === 'convs'
                ? { conversations: [conversation], projects: [], defaultCwd: '/project' }
                : feed,
        });
    }),
  );
  await page.route('**/api/**', (route) => {
    const request = route.request();
    if (request.resourceType() === 'eventsource') {
      return route.fulfill({ contentType: 'text/event-stream', body: ': connected\n\n' });
    }
    const path = new URL(request.url()).pathname;
    const json = (data: unknown) => route.fulfill({ json: data });
    if (path.includes('/desktop-mode/')) return json({ devices: [] });
    if (path.endsWith('/v2/me'))
      return json({ name: 'Anna', email: null, rev: 1, settings: { locale: 'ru', uiVersion: 'next' } });
    if (path.endsWith('/v2/machines')) return json([machine]);
    if (path.endsWith('/v2/hello')) return json({ proto: 2, version: '1', features: [] });
    if (path.endsWith('/routines'))
      return json({
        routines,
        defaultModel: 'Neon medium',
        capabilities: { workflowVersion: 1, models, features: ['workflow', 'script'], restrictions: [] },
      });
    if (path.endsWith('/routines/digest') && request.method() === 'PATCH') {
      const body = request.postDataJSON();
      patches.push(body);
      digest.routine.modelChain = body.modelChain;
      digest.updatedAt = date();
      return json({ routine: digest });
    }
    const r = routines.find((item) => path.endsWith('/routines/' + item.id + '/runs'));
    if (r) return json({ runs: history(r) });
    if (path.includes('/routines/')) errors.push(request.method() + ' ' + path);
    return json({});
  });
  return { errors, patches };
}

async function shot(page: Page, info: TestInfo, step: string) {
  await page.evaluate(() => document.fonts.ready.then(() => undefined));
  await page.screenshot({ path: info.outputPath(step + '.png'), animations: 'disabled' });
  const overflow = await page
    .locator('.hx-automation:visible, .hx-automation .surface:visible')
    .evaluateAll((nodes) =>
      nodes.filter((el) => el.scrollWidth > el.clientWidth + 1).map((el) => el.className),
    );
  expect(overflow).toEqual([]);
}

// CI serves the bundle through a real standalone runtime. Complete its
// local test setup before intercepting application API calls. External UI
// previews already have a root and never receive setup credentials.
let isolated: Runtime | undefined;
test.afterEach(async () => {
  await isolated?.stop();
  isolated = undefined;
});

const openFixture = async (page: Page) => {
  if (!process.env.E2E_HOME) return process.env.E2E_URL!;
  isolated = await startRuntime({ env: { RUNTIME_LOCALE: 'ru' } });
  // Bootstrap in a separate page. Its in-flight first-login discovery
  // requests must not be attributed to the automation view.
  const setupPage = await page.context().newPage();
  try {
    await setupPage.addInitScript((seen) => localStorage.setItem('hx:whats-new', seen), SEEN_ALL);
    await setupPage.goto(isolated.url);
    const setup = setupPage.getByTestId('setup-form');
    const pass = crypto.randomUUID();
    await setup.locator('input[name=password]').fill(pass);
    await setup.locator('input[name=confirm]').fill(pass);
    await setup.locator('button[type=submit]').click();
    await expect(setupPage.locator('.hx-hello')).toBeVisible();
    const url = new URL(setupPage.url());
    return url.origin + url.pathname.replace(/\/$/, '');
  } finally {
    await setupPage.close();
  }
};

for (const width of [1600, 957, 390])
  test.describe('Automation workflow ' + width, () => {
    test.use({
      viewport: { width, height: 844 },
      hasTouch: width === 390,
      colorScheme: width === 1600 ? 'dark' : 'light',
      locale: 'ru-RU',
      timezoneId: 'Europe/Moscow',
      serviceWorkers: 'block',
    });
    test('from the list through runs and settings to chat', async ({ page }, info) => {
      const root = await openFixture(page);
      const { errors, patches } = await install(page);
      await page.goto(root + '/routines', { waitUntil: 'domcontentloaded' });
      const ui = page.locator('.hx-automation.page');
      const back = ui.locator('.back');
      const title = ui.locator('h1');
      const open = (text: string) => ui.locator('.open').filter({ hasText: text }).click();
      await expect(title).toBeVisible({ timeout: 60000 });
      await expect(title).toHaveText('Автоматизации');
      await expect(ui.locator('.item')).toHaveCount(4);
      await expect(ui.locator('.legend')).toContainText('Новые запуски справа');
      await shot(page, info, 'index');
      if (width === 1600) {
        const list = (await ui.locator('.item').first().boundingBox())!;
        const legend = (await ui.locator('.legend').boundingBox())!;
        expect(list.width).toBeGreaterThan(1050);
        expect(Math.abs(list.x - legend.x)).toBeLessThan(2);
        expect(Math.abs(list.width - legend.width)).toBeLessThan(2);
      }
      if (width === 390) {
        const button = await ui.locator('.new').boundingBox();
        expect(button?.width).toBe(button?.height);
      }
      await ui.locator('.tools .hx-round').click();
      await ui.locator('.find').fill('релиза');
      await expect(ui.locator('.item')).toHaveCount(1);
      await ui.locator('.find').press('Escape');
      await ui.locator('.choice').last().click();
      await expect(ui.locator('.item')).toHaveCount(1);
      await ui.locator('.choice').first().click();
      await open(name);
      await expect(ui.locator('.event')).toHaveCount(12);
      await expect(ui.locator('.overview')).toBeVisible();
      await shot(page, info, 'detail');
      if (width === 1600) expect((await ui.locator('.overview').boundingBox())!.width).toBeGreaterThan(940);
      await ui.locator('.kv').filter({ hasText: 'Исполнение' }).click();
      await expect(ui.locator('.facts')).toContainText('Europe/Moscow');
      await shot(page, info, 'execution');
      await back.click();
      await ui.locator('.kv').filter({ hasText: 'Доступ' }).click();
      await expect(ui.locator('.grant')).toContainText(['list_events', 'Календарь']);
      await shot(page, info, 'access');
      await ui.locator('.checkentry').click();
      await expect(ui.locator('.review')).toContainText('id=personal');
      await ui.locator('.smalllink').click();
      await expect(ui.locator('.step-row strong')).toContainText(['Собрать встречи', 'Подготовить отчёт']);
      await expect(ui.locator('.hx-md strong').first()).toHaveText('календарь');
      await shot(page, info, 'workflow');
      await back.click();
      await ui.locator('.kv').filter({ hasText: 'Модель' }).click();
      const handles = ui.locator('.handle');
      const selected = ui.locator('.modelrow .title');
      await expect(selected).toHaveText(['Neon high', 'Neon medium']);
      const available = ui.locator('.add-model').filter({ hasText: 'Gemini Pro' });
      const textColor = await available.locator('.title').evaluate((el) => getComputedStyle(el).color);
      await available.hover();
      await expect(available.locator('.title')).toHaveCSS('color', textColor);
      expect(await available.evaluate((el) => parseFloat(getComputedStyle(el).borderRadius))).toBeGreaterThan(
        0,
      );
      expect(
        await available.evaluate(
          (el) =>
            el.getBoundingClientRect().right -
            el.querySelector('[data-i=plus]')!.getBoundingClientRect().right,
        ),
      ).toBeGreaterThan(8);
      const grip = handles.first().locator('.grip');
      await expect(grip).toHaveCSS('background-position', '0px 0px');
      await expect(grip).toHaveCSS('background-size', '6px 6px');
      await shot(page, info, 'models');
      const a = (await handles.first().boundingBox())!;
      const b = (await handles.last().boundingBox())!;
      const x = Math.round(a.x + a.width / 2);
      const start = Math.round(a.y + a.height / 2);
      const end = Math.round(b.y + b.height / 2 + 6);
      if (width === 390) {
        const cdp = await page.context().newCDPSession(page);
        const touch = (type: 'touchStart' | 'touchMove' | 'touchEnd', y: number) =>
          cdp.send('Input.dispatchTouchEvent', { type, touchPoints: type === 'touchEnd' ? [] : [{ x, y }] });
        await touch('touchStart', start);
        await touch('touchMove', end);
        await touch('touchEnd', end);
        await cdp.detach();
      } else {
        await page.mouse.move(x, start);
        await page.mouse.down();
        await page.mouse.move(x, end, { steps: 10 });
        await page.mouse.up();
      }
      await expect(selected).toHaveText(['Neon medium', 'Neon high']);
      await handles.last().press('ArrowUp');
      await expect(selected).toHaveText(['Neon high', 'Neon medium']);
      await available.click();
      await ui.locator('.model-actions [data-variant=primary]').click();
      await expect(title).toHaveText(name);
      expect(patches).toEqual([{ modelChain: models.slice(0, 3), expectedUpdatedAt: date(-5) }]);
      await expect(ui.locator('.overview')).toContainText('+2');
      await expect(page.locator('.hx-toast').filter({ hasText: 'Порядок моделей сохранён' })).toHaveCount(0);
      await back.click();
      await open(scriptName);
      await expect(ui.locator('.overview')).toContainText('Скрипт без чата');
      await expect(ui.locator('.kv')).toHaveCount(3);
      await ui.locator('.event').first().click();
      const modal = page.getByRole('dialog');
      await expect(page).toHaveURL(/routines\/script\?run=script-0/);
      await expect(page.locator('.hx-modal__scrim')).toHaveCSS('backdrop-filter', /blur\(/);
      await modal.locator('.report-link').click();
      await expect(modal.locator('.paper')).toContainText('Релиз завершён');
      await expect(modal.locator('a.source')).toHaveAttribute('href', 'https://example.com/report');
      await expect(modal.locator('[href^="javascript:"]')).toHaveCount(0);
      await shot(page, info, 'script');
      await modal.locator('.smalllink').click();
      await expect(modal.locator('.payload')).toContainText('artifacts');
      // A route change must not replace the expanded report with a short
      // "missing run" placeholder while Base UI is fading out.
      const retained = await modal.evaluateHandle((dialog) => {
        let intact = true;
        const observer = new MutationObserver(() => {
          if (dialog.isConnected && !dialog.querySelector('.paper')) intact = false;
        });
        observer.observe(dialog, { childList: true, subtree: true });
        return () => {
          observer.disconnect();
          return intact;
        };
      });
      await page.keyboard.press('Escape');
      await expect(page.locator('.hx-automation.modal')).toHaveCount(0);
      expect(await retained.evaluate((read) => read())).toBe(true);
      await retained.dispose();
      await back.click();
      await ui.locator('.item').first().locator('.stick').last().click();
      await modal.getByRole('button', { name: 'Чат запуска' }).click();
      await expect(page).toHaveURL(/\/c\/tab-automation/);
      const widget = page.locator('.hx-rta--automation');
      await expect(widget).toContainText(name);
      await expect(widget).toHaveCount(1);
      const card = page.locator('.hx-automation.inspector');
      if (width === 390) {
        await shot(page, info, 'widget');
        await widget.click();
      }
      await expect(card).toContainText(name);
      await expect(card).toContainText('+2');
      await shot(page, info, 'card');
      await card.locator('a').click();
      await expect(title).toHaveText(name);
      await ui.locator('.actions [data-variant=primary]').click();
      const chip = page.locator('.hx-composer .hx-attach__name');
      await expect(chip).toContainText(name);
      await page.goto(root + '/routines', { waitUntil: 'domcontentloaded' });
      await ui.locator('.new').click();
      await expect(chip).toHaveText('Автоматизация');
      await shot(page, info, 'create');
      expect(errors).toEqual([]);
    });
  });
