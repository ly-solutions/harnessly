// The limits of the connected accounts and the news of Codex resets on made-up data, for the eye and for screenshots:
// ?dev=accountlimits. ?theme=light|dark&lang=en|ru the look. Never part of a production path.
import '@/next/styles/order';
import '@/next/dev/accountlimits-gallery.css';
import { useEffect } from 'react';
import { OtherMachinesLimits } from '@/next/bindings/account-limits';
import { seedLimits } from '@/next/bindings/use-limits';
import { CodexResets } from '@/next/features/limits/codex-resets';
import { ASKED, readLimitsOf, type IAsked } from '@/next/features/limits/model';
import ProviderCard, { PROVIDER_CARD_STATE } from '@/next/features/limits/provider-card';
import { readResetNews } from '@/next/features/limits/resets';
import { AccountUsage } from '@/next/features/settings/account-usage';
import { pinLocale } from '@/next/i18n';
import type { MachineAgent } from '@/next/protocol/v2';
import { putMachines, type FleetMachine } from '@/next/stores/machines';
import { useRouter } from '@/platform/router';

const HOUR = 3_600_000;
const NOW = Date.now();
const inHours = (h: number): number => Math.round((NOW + h * HOUR) / 1000);

const LIMITS = {
  claude: null,
  codex: {
    plan: 'ChatGPT Pro',
    updatedAt: NOW / 1000,
    fiveHour: { usedPct: 37, resetsAt: inHours(3.35) },
    sevenDay: { usedPct: 82, resetsAt: inHours(100) },
    extra: [{ id: 'm', title: 'Codex Spark', kind: 'five_hour', usedPct: 12, resetsAt: inHours(4) }],
  },
  profiles: {
    'cx-ab12': {
      profile: 'cx-ab12',
      account: '',
      updatedAt: NOW / 1000 - 7200,
      error: 'the provider did not answer',
      sevenDay: { usedPct: 96, resetsAt: inHours(-1) },
    },
  },
};
const machine = (id: string, name: string, reach: string) =>
  ({
    id,
    name,
    host: name,
    reach,
    lastSeenAt: null,
    runtime: null,
    agents: [
      {
        provider: 'codex',
        version: '1',
        status: 'ready',
        models: [],
        canSwitchModel: true,
        profiles: [{ id: 'cx-ab12', label: 'Second', vendor: 'gpt', configured: true, models: [] }],
      } as unknown as MachineAgent,
    ],
  }) as unknown as FleetMachine;

const source = { name: 'news.example.org', url: 'https://news.example.org/' };
const post = 'https://x.com/acme/status/1';
const NEWS = [
  {
    checkedAt: NOW,
    source,
    announced: {
      id: 'a',
      kind: 'banked',
      at: NOW - HOUR,
      for: NOW + 5.5 * HOUR,
      text: 'We will reset the limits for everybody tomorrow morning.',
      url: post,
    },
    last: { id: 'b', at: NOW - 200 * HOUR },
  },
  {
    checkedAt: NOW - HOUR,
    failed: true,
    source,
    last: { id: 'b', at: NOW - 30 * HOUR, text: 'Limits are reset. Enjoy.', url: post },
  },
  {
    checkedAt: NOW,
    source,
    last: { id: 'b', at: NOW - 200 * HOUR, observed: true },
    forecast: { percent: 64, until: NOW + 24 * HOUR, text: 'A reset may come after the release.', url: post },
  },
  { failed: true },
].map((news) => readResetNews({ on: true, ...news }));

const said: IAsked = { key: 'codex', state: ASKED.wait, nextAt: NOW + 50_000 };
seedLimits('m2', LIMITS);
seedLimits('m3', LIMITS);

const AccountLimitsGallery = () => {
  const { query } = useRouter();
  const theme = query.theme === 'dark' ? 'dark' : 'light';
  pinLocale(query.lang === 'en' ? 'en' : 'ru');
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.theme = theme;
    root.classList.toggle('dark', theme === 'dark');
    root.style.colorScheme = theme;
  }, [theme]);
  useEffect(() => {
    putMachines([machine('m2', 'studio', 'online'), machine('m3', 'attic', 'unreachable')]);
  }, []);
  const limits = readLimitsOf(LIMITS)?.codex ?? null;
  const refresh = { busy: false, said, onRefresh: () => undefined };
  return (
    <div className="hx-root hx-providers-set">
      <div className="hx-set__page-in">
        <ProviderCard
          logo={<i className="hx-agent" data-agent="codex" />}
          name="Codex"
          sub="ChatGPT Pro"
          state={PROVIDER_CARD_STATE.on}
          accounts={[{ key: 'own', name: '', plan: null, limits, spend: null }]}
        >
          <AccountUsage limits={limits} refresh={refresh} />
        </ProviderCard>
        <OtherMachinesLimits machine="m1" of={{ provider: 'codex' }} />
        {NEWS.map((news, i) => (
          <CodexResets key={i} news={news} />
        ))}
      </div>
    </div>
  );
};

export default AccountLimitsGallery;
