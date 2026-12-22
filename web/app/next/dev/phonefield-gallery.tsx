// The field on a phone, in every crowd its bottom row can meet, on made-up data: ?dev=phonefield. A field a state, one
// under another, each marked data-state; the window's width is the phone's (320–480 CSS px), a touch window shows the
// phone's hint. &state=<id> leaves one, &theme=light|dark&lang=ru|en the look, &font=130 the system's large text.
// Never part of a production path.
import '@/next/styles/tokens.css';
import '@/next/styles/base.css';
import '@/next/styles/shell.css';
import '@/next/styles/ui.css';
import '@/next/styles/icons.css';
import '@/next/styles/chat.css';
import '@/next/dev/phonefield-gallery.css';

import { useEffect, useRef, useState } from 'react';
import { pinLocale } from '@/next/i18n';
import { AppButtons } from '@/next/features/composer/app-parts';
import Composer, { type IComposerProps } from '@/next/features/composer/composer';
import type { IModelChoice, IPickerAgent } from '@/next/features/composer/agents';
import type { LimitsView } from '@/next/features/limits/model';
import { RoundButton } from '@/next/ui/button';
import { PortalContext } from '@/next/ui/portal';
import { ToastHost } from '@/next/ui/toast';
import { useRouter } from '@/platform/router';

const EFFORTS = ['low', 'medium', 'high', 'xhigh', 'max'] as const;
const model = (id: string, label: string, fast = true) => ({
  id,
  label,
  hint: '',
  efforts: [...EFFORTS],
  defaultEffort: 'high' as const,
  fast,
});
const agent = (provider: IPickerAgent['provider'], name: string): IPickerAgent => ({
  provider,
  name,
  short: name,
  canSwitch: true,
  available: true,
  status: 'ready',
  models: [
    model('opus', 'Opus 5.5'),
    model('sonnet', 'Sonnet 5.5'),
    model('long', 'Qwen3 Coder Next 480B Instruct'),
    model('gemini', 'Gemini 3.5 Flash', false),
  ],
});
const CLAUDE = agent('claude', 'Claude Code');
const ANTIGRAVITY = agent('antigravity', 'Antigravity');

const SPEND: LimitsView = {
  state: 'ready',
  provider: 'claude',
  limits: {
    fiveHour: null,
    sevenDay: null,
    month: null,
    balance: null,
    estimate: false,
    unofficial: false,
    updatedAt: null,
    plan: null,
    error: null,
    rejected: false,
  },
  spend: {
    dayStartHour: 3,
    spend: {
      asOf: Math.floor(Date.now() / 1000),
      billing: 'api',
      hours: [
        { start: Math.floor(Date.now() / 1000) - 60, byModel: { opus: 128.4 } as Record<string, number> },
      ],
    },
  },
  others: [],
};

interface IState {
  id: string;
  choice?: Partial<IModelChoice>;
  voice?: boolean;
  apps?: number;
  api?: boolean;
  draft?: string;
  mode?: IComposerProps['mode'];
  hint?: 'short' | 'long';
  sendStatus?: boolean;
}

const HINTS = {
  ru: {
    short: 'Напиши тесты к форме',
    long: 'Напиши тесты к форме оплаты, покажи, какие случаи они проверяют, и что останется проверить руками перед выкатом',
  },
  en: {
    short: 'Write tests for the form',
    long: 'Write tests for the payment form, show which cases they check and what is left to check by hand before the release',
  },
} as const;

const STATES: readonly IState[] = [
  { id: 'plain' },
  { id: 'voice', voice: true },
  { id: 'ultracode', choice: { ultracode: true } },
  { id: 'ultracode-voice', choice: { ultracode: true }, voice: true },
  { id: 'ultracode-fast', choice: { ultracode: true, fast: true }, voice: true },
  { id: 'sonnet-ultracode', choice: { model: 'sonnet', ultracode: true }, voice: true },
  { id: 'long-name', choice: { model: 'long' }, voice: true },
  { id: 'long-name-ultracode', choice: { model: 'long', ultracode: true }, voice: true },
  { id: 'agy-mode', choice: { provider: 'antigravity', model: 'gemini', agyMode: 'teamwork' }, voice: true },
  { id: 'api', api: true, voice: true },
  { id: 'api-ultracode', api: true, choice: { ultracode: true }, voice: true },
  { id: 'apps', apps: 3, voice: true },
  { id: 'crowd', apps: 5, api: true, choice: { model: 'long', ultracode: true }, voice: true },
  { id: 'working', choice: { ultracode: true }, voice: true, mode: 'working' },
  { id: 'draft', choice: { ultracode: true }, voice: true, draft: 'Проверь ещё возвраты' },
  {
    id: 'waiting',
    choice: { ultracode: true },
    voice: true,
    draft: 'Проверь ещё возвраты',
    sendStatus: true,
  },
  { id: 'hint', choice: { ultracode: true }, voice: true, hint: 'short' },
  { id: 'hint-long', voice: true, hint: 'long' },
];

const APP_ICONS = ['bug', 'sparkles', 'list-checks', 'map-pin', 'layers'] as const;

const Field = ({ state, lang }: { state: IState; lang: 'ru' | 'en' }) => {
  const [draft, setDraft] = useState(state.draft ?? '');
  const [hinted, setHinted] = useState(state.hint !== undefined);
  const [choice, setChoice] = useState<IModelChoice>({
    provider: 'claude',
    model: 'opus',
    effort: 'high',
    ultracode: false,
    ...state.choice,
  });
  return (
    <section className="hx-phonefield" data-state={state.id}>
      <small>{state.id}</small>
      <div className="hx-dock">
        <Composer
          value={draft}
          onChange={setDraft}
          onSubmit={() => setDraft('')}
          mode={state.mode ?? 'idle'}
          onStop={() => Promise.resolve()}
          suggestion={
            state.hint && hinted
              ? { key: state.id, text: HINTS[lang][state.hint], onDone: () => setHinted(false) }
              : null
          }
          picker={{
            value: choice,
            agents: [choice.provider === 'antigravity' ? ANTIGRAVITY : CLAUDE],
            locked: true,
            onChange: setChoice,
          }}
          limits={state.api ? SPEND : null}
          contextRing={{ used: 82_000, limit: 200_000, compacting: false }}
          onMic={() => undefined}
          tools={
            <>
              {state.apps && (
                <AppButtons
                  buttons={APP_ICONS.slice(0, state.apps).map((icon) => ({
                    key: icon,
                    appName: 'Acme',
                    title: icon,
                    icon,
                    run: { field: icon },
                  }))}
                  onField={setDraft}
                />
              )}
              {state.voice && (
                <RoundButton icon="audio-lines" label="Живой голос" onClick={() => undefined} />
              )}
            </>
          }
          sendStatus={
            state.sendStatus ? (lang === 'ru' ? 'Ждёт машину' : 'Waits for the machine') : undefined
          }
          attachments={[]}
          onFiles={() => undefined}
          onRemoveAttachment={() => undefined}
          onRetryAttachment={() => undefined}
          recording={null}
          onCancelRecording={() => undefined}
          onFinishRecording={() => undefined}
          maxText={20000}
        />
      </div>
    </section>
  );
};

const PhonefieldGallery = () => {
  const { query } = useRouter();
  const theme = query.theme === 'dark' ? 'dark' : 'light';
  const lang = query.lang === 'en' ? 'en' : 'ru';
  pinLocale(lang);
  const font = Number(query.font) || 100;
  const portalRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.theme = theme;
    root.classList.toggle('dark', theme === 'dark');
    root.style.colorScheme = theme;
    root.style.setProperty('-webkit-text-size-adjust', `${font}%`);
  }, [theme, font]);
  const states = typeof query.state === 'string' ? STATES.filter((s) => s.id === query.state) : STATES;
  return (
    <PortalContext value={portalRef}>
      <div className="hx-root hx-phonefields">
        {states.map((state) => (
          <Field key={state.id} state={state} lang={lang} />
        ))}
        <div ref={portalRef} className="hx-portal" />
      </div>
      <ToastHost />
    </PortalContext>
  );
};

export default PhonefieldGallery;
