import { describe, expect, it } from 'vitest';
import {
  dayStartOf,
  describeForecast,
  FORECAST,
  FORECAST_TONE,
  leftAtReset,
  leftOf,
  LEVEL,
  levelOf,
  limitsOfOwner,
  limitsOwnerOf,
  modelLimits,
  modelName,
  money,
  otherLimitsOf,
  profileLimitsOf,
  readLimitsOf,
  readMachineLimits,
  showsSpend,
  span,
  spentSince,
  type ClaudeSpend,
  type LimitForecast,
  WINDOW,
  windowsOf,
} from '@/next/features/limits/model';

const window5 = {
  usedPct: 6.2,
  resetsAt: 1_800_000_000,
  forecast: {
    status: 'lasts_until_reset',
    exhaustAt: null,
    exhaustRange: null,
    usedAtReset: 31.4,
    confidence: 'medium',
    reason: null,
    lastAt: 1_799_999_000,
    resetsAt: 1_800_000_000,
    method: 'profile',
    samples: 9,
  },
};

const claude = {
  fiveHour: window5,
  sevenDay: { usedPct: 19, resetsAt: 1_800_400_000 },
  updatedAt: 1_799_999_000,
  plan: 'Claude Max 20x',
  error: null,
};

describe('the machines answer', () => {
  it('reads both windows of an agent, the forecast and the plan, and nothing for an agent that reports none', () => {
    const limits = readMachineLimits({ machines: [{ id: 'm1', limits: { claude, codex: null } }] }, 'm1');
    expect(limits?.codex).toBeNull();
    expect(limits?.claude?.plan).toBe('Claude Max 20x');
    expect(limits?.claude?.updatedAt).toBe(1_799_999_000_000);
    expect(limits?.claude?.fiveHour?.forecast?.status).toBe(FORECAST.lasts);
    expect(limits?.claude?.fiveHour?.forecast?.profile).toBe(true);
    expect(limits?.claude?.sevenDay?.forecast).toBeNull();
  });

  it('finds the machine by id in a gateway list, and takes the only one a runtime lists for itself', () => {
    const list = {
      machines: [
        { id: 'a', limits: { claude: { ...claude, plan: 'A' }, codex: null } },
        { id: 'b', limits: { claude: { ...claude, plan: 'B' }, codex: null } },
      ],
    };
    expect(readMachineLimits(list, 'b')?.claude?.plan).toBe('B');
    expect(readMachineLimits(list, 'c')).toBeNull();
    expect(readMachineLimits({ machines: [list.machines[0]] }, 'local')?.claude?.plan).toBe('A');
  });

  it('does not make a window of a reading it cannot read as numbers', () => {
    const limits = readMachineLimits(
      {
        machines: [
          {
            id: 'm',
            limits: {
              claude: { fiveHour: { usedPct: null, resetsAt: 1 }, sevenDay: { usedPct: '40', resetsAt: 2 } },
              codex: { fiveHour: { usedPct: 10, resetsAt: 5, forecast: { status: 'nonsense' } } },
            },
          },
        ],
      },
      'm',
    );
    expect(windowsOf(limits?.claude ?? null)).toEqual([]);
    expect(windowsOf(limits?.codex ?? null)).toHaveLength(1);
    expect(limits?.codex?.fiveHour?.forecast).toBeNull();
  });

  it('refuses an answer that is not a list of machines', () => {
    expect(() => readMachineLimits({ error: 'x' }, 'm')).toThrow();
  });
});

describe('what is left', () => {
  it('is the rest of the window in whole per cent, with the level of how much is low', () => {
    expect(leftOf({ usedPct: 6.2, resetsAt: 0, forecast: null })).toBe(94);
    expect(leftOf({ usedPct: 120, resetsAt: 0, forecast: null })).toBe(0);
    expect(levelOf(94)).toBe(LEVEL.ok);
    expect(levelOf(25)).toBe(LEVEL.low);
    expect(levelOf(5)).toBe(LEVEL.out);
  });

  it('keeps the order of the windows and what the forecast leaves at the reset', () => {
    const limits = readMachineLimits({ machines: [{ id: 'm', limits: { claude, codex: null } }] }, 'm');
    expect(windowsOf(limits?.claude ?? null).map((w) => w.kind)).toEqual([WINDOW.fiveHour, WINDOW.sevenDay]);
    expect(leftAtReset(limits!.claude!.fiveHour!)).toBe(69);
    expect(leftAtReset(limits!.claude!.sevenDay!)).toBeNull();
  });

  it('leaves out a window whose reset has passed: an old copy is not what is left now (HRN-1431)', () => {
    const claude = {
      fiveHour: { usedPct: 11, resetsAt: 1000, forecast: null },
      sevenDay: { usedPct: 10, resetsAt: 5000, forecast: null },
      month: null,
    } as unknown as Parameters<typeof windowsOf>[0];
    expect(windowsOf(claude, 2000).map((w) => w.kind)).toEqual([WINDOW.sevenDay]);
    expect(windowsOf(claude, 500).map((w) => w.kind)).toEqual([WINDOW.fiveHour, WINDOW.sevenDay]);
  });

  it('tells a span in days, hours and minutes', () => {
    expect(span(40 * 60)).toBe('40 min');
    expect(span(3 * 3600 + 10 * 60)).toBe('3 h 10 min');
    expect(span(2 * 3600)).toBe('2 h');
    expect(span(3 * 86400 + 4 * 3600)).toBe('3 d 4 h');
    expect(span(2 * 86400)).toBe('2 d');
  });
});

const forecast = (over: Partial<LimitForecast>): LimitForecast => ({
  status: FORECAST.insufficient,
  exhaustAt: null,
  exhaustRange: null,
  usedAtReset: null,
  confidence: null,
  reason: null,
  lastAt: null,
  resetsAt: 1_800_000_000,
  profile: false,
  ...over,
});

describe('the forecast in words', () => {
  it('warns when the window runs out before the reset', () => {
    const text = describeForecast(
      forecast({ status: FORECAST.exhausts, exhaustAt: 1_799_990_000, confidence: 'high' }),
      WINDOW.fiveHour,
      'Claude',
    );
    expect(text.tone).toBe(FORECAST_TONE.warning);
    expect(text.text).toMatch(/^Claude limit \(5 h\) runs out/);
    expect(text.detail).toBe('high confidence');
  });

  it('says it lasts, with what is used by the reset', () => {
    const text = describeForecast(
      forecast({ status: FORECAST.lasts, usedAtReset: 31.4 }),
      WINDOW.sevenDay,
      'Claude',
    );
    expect(text.tone).toBe(FORECAST_TONE.neutral);
    expect(text.text).toContain('Will last until the reset at');
    expect(text.text).toContain('≈ 31% used at the reset');
  });

  it('says a limit is used up in the danger tone', () => {
    expect(describeForecast(forecast({ status: FORECAST.exhausted }), WINDOW.fiveHour, 'Claude').tone).toBe(
      FORECAST_TONE.danger,
    );
  });

  it("gives the machine's reason when there is no forecast, never a made-up one", () => {
    expect(describeForecast(forecast({ reason: 'no samples' }), WINDOW.fiveHour, 'Claude').text).toBe(
      'No forecast yet: no samples',
    );
    expect(describeForecast(forecast({}), WINDOW.fiveHour, 'Claude').text).toBe(
      'No forecast yet: too few samples',
    );
  });
});

describe('the spend of a machine that pays by the API', () => {
  const at = (iso: string) => Date.parse(iso) / 1000;

  it('starts the day at the Moscow hour, the last one at or before now', () => {
    expect(dayStartOf(Date.parse('2026-11-08T14:20:00Z'), 3)).toBe(at('2026-11-08T00:00:00Z'));
    expect(dayStartOf(Date.parse('2026-11-08T00:00:00Z'), 3)).toBe(at('2026-11-08T00:00:00Z'));
    expect(dayStartOf(Date.parse('2026-11-08T14:20:00Z'), 20)).toBe(at('2026-11-07T17:00:00Z'));
    expect(dayStartOf(Date.parse('2026-11-08T01:30:00Z'), 0)).toBe(at('2026-11-07T21:00:00Z'));
  });

  it('sums the hours since the start, by model, the biggest first', () => {
    const spend: ClaudeSpend = {
      hours: [
        { start: at('2026-11-07T23:00:00Z'), byModel: { opus: 9 } },
        { start: at('2026-11-08T00:00:00Z'), byModel: { sonnet: 1.5, opus: 0.5 } },
        { start: at('2026-11-08T13:00:00Z'), byModel: { opus: 2, 'glm-4.6': 0.25 } },
      ],
      asOf: at('2026-11-08T14:20:00Z'),
      billing: 'api',
    };
    expect(spentSince(spend, at('2026-11-08T00:00:00Z'))).toEqual({
      usd: 4.25,
      models: [
        { model: 'opus', usd: 2.5 },
        { model: 'sonnet', usd: 1.5 },
        { model: 'glm-4.6', usd: 0.25 },
      ],
    });
    expect(spentSince(spend, at('2026-11-09T00:00:00Z'))).toEqual({ usd: 0, models: [] });
    expect(modelName('opus')).toBe('Opus');
    expect(modelName('glm-4.6')).toBe('glm-4.6');
  });

  it('reads the spend from the answer, and shows it only off a subscription', () => {
    const doc = {
      machines: [
        {
          id: 'm',
          limits: {
            claude: null,
            codex: null,
            claudeSpend: {
              hours: [{ start: 1, byModel: { opus: 1, bad: 'x' } }, { start: 'x' }],
              asOf: 5,
              billing: 'api',
            },
          },
        },
      ],
    };
    const got = readMachineLimits(doc, 'm');
    expect(got?.claudeSpend).toEqual({
      hours: [{ start: 1, byModel: { opus: 1 } }],
      asOf: 5,
      billing: 'api',
    });
    const spend = got!.claudeSpend!;
    expect(showsSpend(null, spend)).toBe(true);
    expect(showsSpend(null, { ...spend, billing: 'subscription' })).toBe(false);
    expect(showsSpend(null, { ...spend, billing: null })).toBe(true);
    expect(showsSpend(null, null)).toBe(false);
    expect(readMachineLimits({ machines: [{ id: 'm', limits: {} }] }, 'm')?.claudeSpend).toBeNull();
  });
});

describe("the limits of the vendors' profiles", () => {
  const doc = {
    claude: null,
    codex: { fiveHour: { usedPct: 5, resetsAt: 1_800_000_000 }, sevenDay: null },
    profiles: {
      glm: {
        profile: 'glm',
        account: '',
        fiveHour: { usedPct: 25, resetsAt: 1_800_000_000, forecast: { status: 'insufficient_data' } },
        sevenDay: { usedPct: 9, resetsAt: 1_800_400_000 },
        month: { usedPct: 3, resetsAt: 1_802_000_000 },
        plan: 'GLM Pro',
        error: null,
      },
      'kimi-code/work': { profile: 'kimi-code', account: 'work', fiveHour: null, sevenDay: null },
      'kimi-code/home': { profile: 'kimi-code', account: 'home', fiveHour: null, sevenDay: null },
      kimi: { profile: 'kimi', account: '', balance: { amount: 49.58, currency: 'USD' } },
      broken: { fiveHour: { usedPct: 1, resetsAt: 2 } },
    },
  };

  it('reads each account with its three windows and no forecast, and skips an entry that names no profile', () => {
    const limits = readLimitsOf(doc);
    if (!limits) throw new Error('no limits');
    expect(Object.keys(limits.profiles).sort()).toEqual(['glm', 'kimi', 'kimi-code/home', 'kimi-code/work']);
    const glm = profileLimitsOf(limits, 'glm');
    expect(windowsOf(glm).map((w) => w.kind)).toEqual([WINDOW.fiveHour, WINDOW.sevenDay, WINDOW.month]);
    expect(glm?.fiveHour?.forecast).toBeNull();
    expect(glm?.plan).toBe('GLM Pro');
  });

  it("shows a chat on a provider's account the limits of that account and of no other", () => {
    const limits = readLimitsOf(doc);
    if (!limits) throw new Error('no limits');
    const own = {
      ...limits,
      profiles: {
        ...limits.profiles,
        'api:glm/glm-work': { ...limits.profiles.glm, profile: 'api:glm', account: 'glm-work', plan: 'Work' },
        'api:glm/glm-home': { ...limits.profiles.glm, profile: 'api:glm', account: 'glm-home', plan: 'Home' },
      },
    };
    expect(limitsOfOwner(own, { provider: 'claude', profile: 'x-glm-home' })?.plan).toBe('Home');
    expect(limitsOfOwner(own, { provider: 'claude', profile: 'x-glm-work' })?.plan).toBe('Work');
    // An account the machine has no limits of shows none, not its neighbour's.
    expect(limitsOfOwner(own, { provider: 'claude', profile: 'x-glm-third' })).toBeNull();
    expect(limitsOfOwner(own, { provider: 'claude', profile: 'x-home' })).toBeNull();
    // API-registered accounts appear in otherLimitsOf without duplicating the default vendor profile.
    const withDup = {
      ...own,
      profiles: {
        ...own.profiles,
        'api:glm/glm': { ...limits.profiles.glm, profile: 'api:glm', account: 'glm' },
        'api:openrouter/openrouter': {
          ...limits.profiles.kimi,
          profile: 'api:openrouter',
          account: 'openrouter',
          balance: { amount: 12.5, currency: 'USD' },
        },
      },
    };
    const others = otherLimitsOf(withDup, { provider: 'claude', profile: null });
    expect(others.map((o) => o.key)).toContain('api:glm/glm-work');
    expect(others.map((o) => o.key)).toContain('api:openrouter/openrouter');
    expect(others.map((o) => o.key)).not.toContain('api:glm/glm');
    expect(others.find((o) => o.key === 'api:openrouter/openrouter')?.name).toBe('OpenRouter');
    expect(
      otherLimitsOf(withDup, { provider: 'claude', profile: 'x-glm-work' }).map((o) => o.key),
    ).not.toContain('api:glm/glm-work');
  });

  it('finds an account by its name, and the balance of a platform paid by the token', () => {
    const limits = readLimitsOf(doc);
    if (!limits) throw new Error('no limits');
    expect(profileLimitsOf(limits, 'kimi-code', 'home')?.account).toBe('home');
    expect(profileLimitsOf(limits, 'kimi-code', 'gone')).toBeNull();
    expect(profileLimitsOf(limits, 'xai')).toBeNull();
    const kimi = limitsOfOwner(limits, { provider: 'claude', profile: 'kimi' });
    expect(kimi?.balance).toEqual({ amount: 49.58, currency: 'USD' });
    expect(money({ amount: 49.58, currency: 'USD' })).toMatch(/49[.,]58/);
    expect(limitsOfOwner(limits, { provider: 'codex', profile: null })?.fiveHour?.usedPct).toBe(5);
  });

  it('is empty for a machine that lists none', () => {
    expect(readLimitsOf({ claude: null, codex: null })?.profiles).toEqual({});
  });

  it('reads Antigravity limits for its chats and lists it among other subscriptions', () => {
    const limits = readLimitsOf({
      claude: { fiveHour: { usedPct: 20, resetsAt: 1_900_000_000 } },
      codex: null,
      antigravity: {
        fiveHour: { usedPct: 11, resetsAt: 1_900_000_000 },
        sevenDay: { usedPct: 15, resetsAt: 1_900_500_000 },
      },
    });
    if (!limits) throw new Error('no limits');
    expect(limitsOfOwner(limits, { provider: 'antigravity', profile: null })?.fiveHour?.usedPct).toBe(11);
    expect(otherLimitsOf(limits, { provider: 'claude', profile: null }).map((o) => o.key)).toContain(
      'antigravity',
    );
    expect(otherLimitsOf(limits, { provider: 'antigravity', profile: null }).map((o) => o.key)).toEqual([
      'claude',
    ]);
  });
});

it('shares a ChatGPT login quota across CLI routes', () => {
  expect(limitsOwnerOf({ provider: 'claude', profile: 'gpt-cx-work' })).toEqual(
    limitsOwnerOf({ provider: 'codex', profile: 'cx-work' }),
  );
});

it('uses only the shared Antigravity third-party pool for Claude and GPT, even before first use', () => {
  const reset = 1900000000;
  const limits = readLimitsOf({
    antigravity: {
      fiveHour: { usedPct: 98, resetsAt: reset },
      extra: [
        { id: '3p-weekly', title: 'Claude', kind: 'seven_day', usedPct: 32, resetsAt: reset },
        { id: '3p-5h', title: 'Claude', kind: 'five_hour', usedPct: 0, resetsAt: reset, resetUnknown: true },
      ],
    },
  })!.antigravity;
  for (const id of ['claude-opus-5-5', 'claude-sonnet-5-5', 'gpt-oss-120b']) {
    const pool = modelLimits(limits, 'antigravity', id);
    expect(pool?.fiveHour).toMatchObject({ usedPct: 0, resetUnknown: true });
    expect(pool?.sevenDay?.usedPct).toBe(32);
    expect(pool?.extra).toEqual([]);
  }
  expect(modelLimits(limits, 'antigravity', 'gemini-4-neon')?.fiveHour?.usedPct).toBe(98);
  expect(modelLimits({ ...limits!, extra: [] }, 'antigravity', 'claude-opus')).toBeNull();
});
