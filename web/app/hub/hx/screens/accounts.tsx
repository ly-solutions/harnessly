// «Модели и подписки» — clean 1-click confirmation for discovered accounts, streamlined registration drawer, and compact table.
import { type CSSProperties, type FormEvent, useState } from 'react';

import { navigate } from '../../lib/router';
import type { Account, AccountFunding, AccountKind, RegisterAccount } from '../../org/api/accounts';
import { orgErrorText } from '../../org/api/errors';
import { useOrg } from '../../org/context';
import { useLoad } from '../../org/hooks';
import { Head } from '../shell';
import { Btn, Drawer, Icon, initial } from '../ui';
import { fromUsdExact } from '../../org/format/overview';
import { plural, rub, usd } from './overview/fmt';
import { useUrl } from './teams/url';
import '../styles/accounts.css';

const CARDS = ['a', 'dlg', 'f'] as const;

const PROVIDER: Record<string, string> = { anthropic: 'Anthropic', openai: 'OpenAI', kimi: 'Kimi' };
const KIND: Record<AccountKind, string> = {
  subscription: 'Подписка',
  api_key: 'Ключ API',
  prepaid: 'Предоплата',
};
const FUNDING: Record<AccountFunding, string> = { org: 'Компания', personal: 'Личный' };

const PLANS: { provider: string; plan: string; label: string; fee: number }[] = [
  { provider: 'anthropic', plan: 'pro', label: 'Claude Pro · $20', fee: 20 },
  { provider: 'anthropic', plan: 'max5', label: 'Max 5x · $100', fee: 100 },
  { provider: 'anthropic', plan: 'max', label: 'Max 20x · $200', fee: 200 },
  { provider: 'openai', plan: 'plus', label: 'ChatGPT Plus · $20', fee: 20 },
  { provider: 'openai', plan: 'pro', label: 'ChatGPT Pro · $200', fee: 200 },
];

const providerName = (p: string): string => PROVIDER[p] ?? p;

const planName = (a: Pick<Account, 'provider' | 'plan'>): string =>
  PLANS.find((x) => x.provider === a.provider && x.plan === a.plan)?.label.split(' · ')[0] ?? a.plan;

const smartLabel = (a: Account): string => {
  const raw = a.label.trim();
  if (raw && !a.discovered) return raw;
  const tail = raw.split(' · ').pop()?.trim() ?? '';
  const who = a.owner?.name ?? a.people[0]?.name ?? '';
  const base = tail || providerName(a.provider);
  return who && !base.includes(who) ? `${base} · ${who}` : base;
};

const subOf = (a: Account, tenantName: (id: string | null) => string): string =>
  [providerName(a.provider), planName(a) || null, KIND[a.kind], tenantName(a.tenantId)]
    .filter(Boolean)
    .join(' · ');

const Seg = <T,>({
  items,
  value,
  label,
  onPick,
  wrap,
}: {
  items: { id: T; label: string }[];
  value: T;
  label: string;
  onPick: (v: T) => void;
  wrap?: boolean;
}) => (
  <div className={wrap ? 'ac-chips' : 'hx-set__seg'} role="radiogroup" aria-label={label}>
    {items.map((o) => (
      <button
        key={String(o.id)}
        type="button"
        className={wrap ? 'ac-chip' : 'hx-set__seg-item'}
        role="radio"
        aria-checked={o.id === value}
        onClick={() => onPick(o.id)}
      >
        {o.label}
      </button>
    ))}
  </div>
);

// ── The card ────────────────────────────────────────────────────────────────────────────────────────────────────────

const Card = ({
  a,
  tenant,
  canManage,
  base,
  onEdit,
}: {
  a: Account;
  tenant: string;
  canManage: boolean;
  base: string;
  onEdit: () => void;
}) => (
  <>
    <div
      className="t-card viz-card dash-tile hd-card an-strip"
      style={{ marginBottom: 14, gridTemplateColumns: 'repeat(3, minmax(0, 1fr))' }}
    >
      <div className="an-kc">
        <span className="an-kc__l">По прайсу API</span>
        <span className="an-kc__v num">{rub(a.monthRub)}</span>
        <span className="an-kc__d mut2">за месяц</span>
      </div>
      <div className="an-kc">
        <span className="an-kc__l">Плата / мес</span>
        <span className="an-kc__v num">
          {a.kind === 'subscription' && a.feeUsd > 0 ? fromUsdExact(a.feeUsd) : '—'}
        </span>
        <span className="an-kc__d mut2">
          {a.kind === 'subscription' && a.feeUsd > 0 ? usd(a.feeUsd) : KIND[a.kind]}
        </span>
      </div>
      <div className="an-kc">
        <span className="an-kc__l">Пользуются</span>
        <span className="an-kc__v num">{a.people.length}</span>
        <span className="an-kc__d mut2">{plural(a.people.length, 'человек', 'человека', 'человек')}</span>
      </div>
    </div>

    <div className="hx-set__card" style={{ marginBottom: 14 }}>
      <div className="hx-set__row">
        <div className="hx-set__row-text">
          <div className="hx-set__row-label">Оплата</div>
          <div className="hx-set__row-desc">
            {FUNDING[a.funding]}
            {a.owner ? ` · ${a.owner.name}` : ''}
          </div>
        </div>
        <span className={`pill${a.funding === 'org' ? ' ok' : ''}`}>{FUNDING[a.funding]}</span>
      </div>
      <div className="hx-set__row">
        <div className="hx-set__row-text">
          <div className="hx-set__row-label">Доступность</div>
          <div className="hx-set__row-desc">{tenant}</div>
        </div>
      </div>
    </div>

    <div className="md-sec">
      <div className="md-sec__t">Кто пользуется в этом месяце</div>
      {a.people.length === 0 ? (
        <p className="md-note">Пока никто.</p>
      ) : (
        <ul className="ac-people">
          {a.people.map((p) => (
            <li key={p.userId}>
              <button
                type="button"
                onClick={() => navigate(`${base}/teams?p=${encodeURIComponent(p.userId)}`)}
              >
                <span className="hx-avatar ac-av">{initial(p.name)}</span>
                {p.name}
                <Icon i="arrow-up-right" size="xs" />
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>

    {canManage && (
      <div className="md-sec">
        <Btn variant="outline" size="sm" icon="pencil" onClick={onEdit}>
          Изменить
        </Btn>
      </div>
    )}
  </>
);

// ── Streamlined form ────────────────────────────────────────────────────────────────────────────────────────────────

const Form = ({
  a,
  tenants,
  funding0,
  onDone,
  onCancel,
}: {
  a: Account;
  tenants: { id: string; name: string }[];
  funding0?: AccountFunding;
  onDone: (saved: Account | null) => void;
  onCancel: () => void;
}) => {
  const { api, shell, scope } = useOrg();
  const canOrgScope = shell.viewer.adminScope === 'org' || shell.viewer.adminScope === 'instance';
  const defaultTenant =
    a.tenantId ?? (canOrgScope ? null : scope.kind === 'tenant' ? scope.tenant.id : (tenants[0]?.id ?? null));
  const plans = PLANS.filter((p) => p.provider === a.provider);
  const [label, setLabel] = useState(() => smartLabel(a));
  const [plan, setPlan] = useState(a.plan);
  const [kind, setKind] = useState<AccountKind>(a.kind);
  const [funding, setFunding] = useState<AccountFunding>(funding0 ?? (a.discovered ? 'org' : a.funding));
  const [fee, setFee] = useState(a.feeUsd > 0 ? String(a.feeUsd) : '');
  const sole = a.people.length === 1 ? a.people[0]!.userId : null;
  const [owner, setOwner] = useState<string | null>(a.owner?.userId ?? sole);
  const [tenant, setTenant] = useState<string | null>(defaultTenant);
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<string | null>(null);

  const clean = label.trim();
  const feeNum = fee.trim() === '' ? null : Number(fee.replace(',', '.'));
  const feeBad =
    kind === 'subscription' && feeNum !== null && (!Number.isFinite(feeNum) || feeNum < 0 || feeNum > 100000);
  const bad = clean === '' || clean.length > 80 || feeBad;
  const ownerName = a.people.find((p) => p.userId === owner)?.name ?? a.owner?.name ?? '';

  const pickPlan = (p: (typeof PLANS)[number]) => {
    setPlan(p.plan);
    setKind('subscription');
    setFee(String(p.fee));
    if (!clean || a.discovered) setLabel(`${p.label.split(' · ')[0]}${ownerName ? ` · ${ownerName}` : ''}`);
  };

  const submit = async (e?: FormEvent) => {
    e?.preventDefault();
    if (bad || busy) return;
    setBusy(true);
    setProblem(null);
    const body: RegisterAccount = {
      label: clean,
      plan: plan.trim(),
      kind,
      funding,
      monthlyFeeUsd: kind === 'subscription' ? feeNum : null,
      ownerUserId: owner,
      tenantId: tenant,
      history: a.discovered && owner !== null,
    };
    try {
      const saved = await api.registerAccount(a.id, body);
      onDone(saved);
    } catch (err) {
      setProblem(orgErrorText(err));
    } finally {
      setBusy(false);
    }
  };

  const ownerItems = [
    ...a.people.map((p) => ({ id: p.userId as string | null, label: p.name })),
    ...(a.owner && !a.people.some((p) => p.userId === a.owner!.userId)
      ? [{ id: a.owner.userId as string | null, label: a.owner.name }]
      : []),
    { id: null as string | null, label: 'Не указан' },
  ];
  const hasAdvanced = ownerItems.length > 2 || tenants.length > 1;

  return (
    <form onSubmit={(e) => void submit(e)}>
      <div className="md-sec">
        <div className="md-sec__t">Название</div>
        <input
          className="hx-set__input"
          value={label}
          maxLength={80}
          autoFocus
          placeholder="Например, Claude Max · Глеб"
          aria-label="Название аккаунта"
          onChange={(e) => setLabel(e.target.value)}
        />
      </div>

      <div className="md-sec">
        <div className="md-sec__t">Тип</div>
        <Seg
          label="Вид аккаунта"
          items={(Object.keys(KIND) as AccountKind[]).map((k) => ({ id: k, label: KIND[k] }))}
          value={kind}
          onPick={setKind}
        />
        {plans.length > 0 && kind === 'subscription' && (
          <div className="ac-chips" style={{ marginTop: 10 }}>
            {plans.map((p) => (
              <button
                key={p.plan}
                type="button"
                className="ac-chip"
                aria-pressed={plan === p.plan}
                onClick={() => pickPlan(p)}
              >
                {p.label}
              </button>
            ))}
          </div>
        )}
        {kind === 'subscription' && (
          <label className="ac-fee" style={{ marginTop: 10 }}>
            <span>Плата</span>
            <input
              className="hx-set__input"
              inputMode="decimal"
              value={fee}
              placeholder="0"
              aria-label="Абонентская плата в долларах в месяц"
              aria-invalid={feeBad || undefined}
              onChange={(e) => setFee(e.target.value)}
            />
            <span>$/мес</span>
          </label>
        )}
        {feeBad && <p className="md-note tm-err">Число от 0 до 100 000 $</p>}
      </div>

      <div className="md-sec">
        <div className="md-sec__t">Кто платит</div>
        <Seg
          label="Кто платит"
          items={(Object.keys(FUNDING) as AccountFunding[]).map((k) => ({ id: k, label: FUNDING[k] }))}
          value={funding}
          onPick={setFunding}
        />
      </div>

      {hasAdvanced && (
        <details className="md-sec">
          <summary className="md-sec__t" style={{ cursor: 'pointer', listStyle: 'none' }}>
            Владелец и область ▾
          </summary>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12, marginTop: 10 }}>
            {ownerItems.length > 1 && (
              <div>
                <div className="mut2 sm" style={{ marginBottom: 6 }}>
                  Владелец
                </div>
                <Seg label="Владелец" items={ownerItems} value={owner} onPick={setOwner} wrap />
              </div>
            )}
            {tenants.length > 1 && (
              <div>
                <div className="mut2 sm" style={{ marginBottom: 6 }}>
                  Где доступен
                </div>
                <Seg
                  label="Где доступен"
                  items={[
                    ...(canOrgScope ? [{ id: null as string | null, label: 'Всё пространство' }] : []),
                    ...tenants.map((t) => ({ id: t.id as string | null, label: t.name })),
                  ]}
                  value={tenant}
                  onPick={setTenant}
                  wrap
                />
              </div>
            )}
          </div>
        </details>
      )}

      {problem && (
        <div className="md-sec">
          <p className="md-note tm-err" role="alert">
            {problem}
          </p>
        </div>
      )}

      <div className="md-actions tm-actions ac-actions">
        <span className="hx-spacer" />
        <Btn variant="ghost" size="sm" onClick={onCancel}>
          Отмена
        </Btn>
        <button
          type="submit"
          className="hx-btn md-save"
          data-variant="primary"
          data-size="sm"
          data-busy={busy ? '1' : undefined}
          aria-disabled={bad}
        >
          <span className="md-spin" aria-hidden="true" />
          {busy ? 'Сохраняем' : a.discovered ? 'Подтвердить' : 'Сохранить'}
        </button>
      </div>
    </form>
  );
};

// ── The screen ──────────────────────────────────────────────────────────────────────────────────────────────────────

const Skeleton = () => (
  <div className="t-card viz-card dash-tile hd-card flat" aria-busy="true">
    <table className="tbl">
      <tbody>
        {Array.from({ length: 4 }, (_, i) => (
          <tr key={i}>
            <td colSpan={6}>
              <span className="hx-sk" style={{ display: 'block', height: 28 }} />
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  </div>
);

const Meter = ({ pct }: { pct: number }) => (
  <span
    className="hd-meter"
    data-t="acc"
    style={{ '--w': `${Math.max(2, Math.min(100, pct)).toFixed(1)}%` } as CSSProperties}
  >
    <i />
  </span>
);

const Screen = () => {
  const { api, shell, scope, base } = useOrg();
  const { data, error, reload } = useLoad((a) => a.accounts(), [], 'accounts');
  const url = useUrl(CARDS);
  const [saved, setSaved] = useState<Record<string, Account>>({});
  // A list read again is newer than what was saved here before it.
  const [savedOver, setSavedOver] = useState(data);
  if (savedOver !== data) {
    setSavedOver(data);
    setSaved({});
  }
  const [notice, setNotice] = useState<string | null>(null);
  const [quickBusy, setQuickBusy] = useState<string | null>(null);
  const canManage = shell.viewer.role === 'admin';
  const canOrgScope = shell.viewer.adminScope === 'org' || shell.viewer.adminScope === 'instance';
  const tenantName = (id: string | null): string =>
    id === null ? 'Всё пространство' : (shell.tenants.find((t) => t.id === id)?.name ?? 'пространство');

  const list = (data?.accounts ?? []).map((a) => saved[a.id] ?? a);
  const found = list.filter((a) => a.discovered);
  const known = list.filter((a) => !a.discovered).sort((x, y) => y.monthRub - x.monthRub);
  const top = Math.max(1, ...known.map((a) => a.monthRub));

  const openId = url.get('a');
  const opened = openId ? list.find((a) => a.id === openId) : undefined;
  const [kept, setKept] = useState<Account | undefined>(opened);
  if (opened && opened !== kept) setKept(opened);
  const shown = opened ?? kept;
  const editing = !!shown && canManage && (url.get('dlg') === 'register' || shown.discovered);
  const f = url.get('f');
  const funding0: AccountFunding | undefined = f === 'org' || f === 'personal' ? f : undefined;

  const quickConfirm = async (a: Account, funding: AccountFunding) => {
    setQuickBusy(`${a.id}:${funding}`);
    const ownerUserId = a.owner?.userId ?? (a.people.length === 1 ? a.people[0]!.userId : null);
    const tenantId =
      a.tenantId ??
      (canOrgScope ? null : scope.kind === 'tenant' ? scope.tenant.id : (shell.tenants[0]?.id ?? null));
    try {
      const next = await api.registerAccount(a.id, {
        label: smartLabel(a),
        plan: a.plan,
        kind: a.kind,
        funding,
        monthlyFeeUsd: a.kind === 'subscription' && a.feeUsd > 0 ? a.feeUsd : null,
        ownerUserId,
        tenantId,
        history: ownerUserId !== null,
      });
      if (next) setSaved((m) => ({ ...m, [next.id]: next }));
      setNotice(`«${next?.label ?? smartLabel(a)}» подтверждён (${FUNDING[funding].toLowerCase()})`);
      reload();
    } catch (err) {
      setNotice(orgErrorText(err));
    } finally {
      setQuickBusy(null);
    }
  };

  return (
    <>
      <Head
        title="Модели и подписки"
        acts={
          canManage ? (
            <Btn
              className="hd-btn"
              size="sm"
              variant="primary"
              icon="plus"
              onClick={() => navigate(`${base}/env?add=provider`)}
            >
              Добавить подписку
            </Btn>
          ) : null
        }
      />
      {notice && (
        <p className="ac-notice" role="status">
          <Icon i="check" size="sm" />
          {notice}
        </p>
      )}
      {error && !data ? (
        <p className="an-err" role="alert">
          <b>Подписки не загрузились</b>
          <span>{orgErrorText(error)}</span>
          <Btn size="sm" icon="rotate-cw" onClick={reload}>
            Повторить
          </Btn>
        </p>
      ) : !data ? (
        <Skeleton />
      ) : list.length === 0 ? (
        <div className="t-card viz-card dash-tile hd-card">
          <div className="hd-empty">
            <span className="hd-empty__ic">
              <Icon i="key-round" />
            </span>
            <b>Ни одной подписки</b>
            <span>Добавьте подписку Claude/Codex или ключ API провайдера.</span>
            {canManage && (
              <Btn className="hd-btn" variant="primary" onClick={() => navigate(`${base}/env?add=provider`)}>
                Добавить подписку
              </Btn>
            )}
          </div>
        </div>
      ) : (
        <>
          {found.length > 0 && (
            <div className="t-card viz-card dash-tile hd-card flat" style={{ marginBottom: 14 }}>
              <div className="ch">
                <h3>Обнаружены на машинах</h3>
                <span className="pill warn">{found.length}</span>
              </div>
              <div className="v2-list">
                {found.map((a) => {
                  const who = a.owner?.name ?? a.people[0]?.name;
                  return (
                    <div
                      key={a.id}
                      className="v2-erow"
                      style={{ cursor: 'pointer' }}
                      onClick={() => url.open({ a: a.id, dlg: canManage ? 'register' : null, f: null })}
                    >
                      <div className="row" style={{ minWidth: 0, flex: 1, gap: 10 }}>
                        <span className="v2-erow__ic v2-erow__ic--warn">
                          <Icon i={a.kind === 'api_key' ? 'key-round' : 'coins'} size="sm" />
                        </span>
                        <div style={{ minWidth: 0 }}>
                          <div className="nm sm">{smartLabel(a)}</div>
                          <div className="mut2 sm">
                            {[providerName(a.provider), KIND[a.kind], who].filter(Boolean).join(' · ')}
                          </div>
                        </div>
                      </div>
                      <div
                        className="row"
                        style={{ gap: 6, flex: 'none' }}
                        onClick={(e) => e.stopPropagation()}
                      >
                        {canManage ? (
                          <>
                            <Btn
                              size="sm"
                              variant="primary"
                              busy={quickBusy === `${a.id}:org`}
                              disabled={quickBusy !== null}
                              onClick={() => void quickConfirm(a, 'org')}
                            >
                              В компанию
                            </Btn>
                            <Btn
                              size="sm"
                              variant="outline"
                              busy={quickBusy === `${a.id}:personal`}
                              disabled={quickBusy !== null}
                              onClick={() => void quickConfirm(a, 'personal')}
                            >
                              Личный
                            </Btn>
                            <Btn
                              size="sm"
                              variant="ghost"
                              shape="icon"
                              icon="sliders-horizontal"
                              aria-label="Настроить"
                              onClick={() => url.open({ a: a.id, dlg: 'register', f: null })}
                            />
                          </>
                        ) : (
                          <button
                            type="button"
                            className="v2-rbtn"
                            onClick={() => url.open({ a: a.id, dlg: null, f: null })}
                          >
                            Подробнее
                          </button>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            </div>
          )}

          {known.length > 0 && (
            <div className="t-card viz-card dash-tile hd-card flat">
              <div className="ch">
                <h3>Подписки и ключи API</h3>
              </div>
              <table className="tbl">
                <thead>
                  <tr>
                    <th>Аккаунт</th>
                    <th>Кто на ней</th>
                    <th>Расход за месяц</th>
                    <th className="num">Платёж</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {known.map((a) => (
                    <tr
                      key={a.id}
                      className="click"
                      tabIndex={0}
                      onClick={() => url.open({ a: a.id, dlg: null, f: null })}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter') url.open({ a: a.id, dlg: null, f: null });
                      }}
                    >
                      <td>
                        <div className="nm">{a.label}</div>
                        <div className="mut2 sm">
                          {[providerName(a.provider), planName(a) || KIND[a.kind], FUNDING[a.funding]]
                            .filter(Boolean)
                            .join(' · ')}
                        </div>
                      </td>
                      <td>
                        <div className="row" style={{ flexWrap: 'wrap', gap: 6 }}>
                          {a.people.length === 0 ? (
                            <span className="pill">{tenantName(a.tenantId).toLowerCase()}</span>
                          ) : (
                            <>
                              {a.people.slice(0, 2).map((p) => (
                                <span key={p.userId} className="pill">
                                  {p.name}
                                </span>
                              ))}
                              {a.people.length > 2 && <span className="pill">ещё {a.people.length - 2}</span>}
                            </>
                          )}
                        </div>
                      </td>
                      <td style={{ width: '24%' }}>
                        <Meter pct={(a.monthRub / top) * 100} />
                        <div className="mut2 sm" style={{ marginTop: 4 }}>
                          {rub(a.monthRub)} по прайсу
                        </div>
                      </td>
                      <td className="num">
                        {a.kind === 'subscription' && a.feeUsd > 0 ? `${fromUsdExact(a.feeUsd)}/мес` : '—'}
                      </td>
                      <td className="num" onClick={(e) => e.stopPropagation()}>
                        <button
                          type="button"
                          className="v2-rbtn"
                          onClick={() => url.open({ a: a.id, dlg: null, f: null })}
                        >
                          Настроить
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
      <Drawer
        open={!!opened}
        onClose={url.close}
        className="md ac"
        label={shown?.label ?? 'Аккаунт'}
        lead={
          <span
            className="hb-ic ac-lead"
            style={{ '--c': shown?.discovered ? '#c8830b' : '#8968f4' } as CSSProperties}
          >
            <Icon i={shown?.kind === 'api_key' ? 'key-round' : 'coins'} />
          </span>
        }
        title={
          shown
            ? editing
              ? shown.discovered
                ? 'Подтвердить аккаунт'
                : 'Изменить аккаунт'
              : shown.label
            : ''
        }
        sub={shown ? subOf(shown, tenantName) : undefined}
      >
        {shown &&
          (editing ? (
            <Form
              key={`${shown.id}:form`}
              a={shown}
              tenants={shell.tenants}
              funding0={funding0}
              onCancel={shown.discovered ? url.close : () => url.put({ dlg: null })}
              onDone={(next) => {
                if (next) setSaved((m) => ({ ...m, [next.id]: next }));
                setNotice(shown.discovered ? `«${next?.label ?? shown.label}» подтверждён` : 'Сохранено');
                url.close();
                reload();
              }}
            />
          ) : (
            <Card
              a={shown}
              tenant={tenantName(shown.tenantId)}
              canManage={canManage}
              base={base}
              onEdit={() => url.put({ dlg: 'register' })}
            />
          ))}
      </Drawer>
    </>
  );
};

export default Screen;
