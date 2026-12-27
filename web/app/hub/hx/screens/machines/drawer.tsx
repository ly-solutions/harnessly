// The machine card: what is going on with it, its load over a day, its resources, who may start chats, and the actions.
import { type CSSProperties, useState } from 'react';

import { noticeTime } from '../../notification-model';
import { useWorkspaceRequests, WorkspaceRequest } from './workspace-request';
import { TrustMachine } from './trust';
import { useNow } from '../../../lib/hooks';
import { navigate } from '../../../lib/router';
import { useOrg } from '../../../org/context';
import type { OrgMachine } from '../../../org/api/machines';
import { LoadRow } from '../../charts/spark';
import { Btn, Drawer, Icon } from '../../ui';
import { AcceptMachine } from './accept';
import { AccessSection } from './access';
import { BuilderSection } from './builder';
import { canOpen, cardSub, cleanName, statusOf } from './calc';
import { MachineDialogs } from './dialogs';
import { DebugLog, DebugPanel } from './debug';
import { type OpenMachine, useOpenMachine } from './open';
import { AgentSignIn } from './login';
import { ErrorRow } from './parts';
import { ResourcesSection } from './resources';
import type { DrawerState } from './url';
import { useMachineCard } from './use-machines';
import { writeClipboard } from '@/next/core/clipboard';

const NEEDS: Record<string, string> = {
  org_admin: 'Может поменять: админ пространства',
  tenant_admin: 'Может поменять: админ пространства',
  team_lead: 'Может поменять: лид команды',
};

type DrawerTab = 'summary' | 'access' | 'env' | 'manage';
const DRAWER_TABS: readonly [DrawerTab, string][] = [
  ['summary', 'Сводка и агенты'],
  ['access', 'Доступ'],
  ['env', 'Окружение'],
  ['manage', 'Управление'],
];

const CARD = 't-card viz-card dash-tile hd-card';
const AGENT_NAME = { claude: 'Claude Code', codex: 'Codex' } as const;
const START_CMD = 'harnessly agent start --autostart';

const Skeleton = () => (
  <div className="mx-skel-card" role="status" aria-label="Загрузка">
    {[0, 1, 2, 3].map((i) => (
      <span key={i} className="mx-skel" />
    ))}
  </div>
);

export const MachineDrawer = ({
  id,
  open,
  hint,
  mlUrl,
  url,
  opener,
  onChanged,
  onRemoved,
}: {
  /** The list's opener, so that a refusal met in the list is answered in the card. */
  opener?: OpenMachine;
  id: string;
  open: boolean;
  /** The machine as the list knows it: the head is drawn from it before the card has loaded. */
  hint: OrgMachine | null;
  mlUrl: string | null;
  url: Pick<DrawerState, 'tab' | 'dlg' | 'close' | 'setTab' | 'setDlg'>;
  onChanged: (m: OrgMachine) => void;
  /** The machine was taken away: the list is read again and the card closes. */
  onRemoved: () => void;
}) => {
  const card = useMachineCard(id, onChanged);
  const own = useOpenMachine();
  const ws = opener ?? own;
  const [renaming, setRenaming] = useState<string | null>(null);
  const { api, scope, base, shell } = useOrg();
  const [trusted, setTrusted] = useState(false);
  const [copied, setCopied] = useState(false);
  const [reapply, setReapply] = useState<'idle' | 'busy' | 'sent' | 'fail'>('idle');
  const [tabState, setTabState] = useState<{ id: string; tab: DrawerTab }>({ id, tab: 'summary' });
  const activeTab: DrawerTab =
    url.tab === 'access' ? 'access' : tabState.id === id ? tabState.tab : 'summary';
  const setActiveTab = (next: DrawerTab) => {
    if (url.tab === 'access' && next !== 'access') url.setTab(null);
    setTabState({ id, tab: next });
  };
  const now = useNow(30_000, open);
  const d = card.detail;
  const m = d?.machine ?? hint;
  const requests = useWorkspaceRequests(!!d?.machine.mine && !d.setup?.canTrust && !trusted && open);
  const ownRequest =
    d?.machine.mine && !d.setup?.canTrust && !trusted && requests.pending.find((p) => p.id === id);
  const busy = d?.machine.busy ?? null;
  const disabled = d?.machine.state === 'disabled';
  const st = d && m ? statusOf(m, busy?.kind ?? null, card.done, now) : null;
  const locked = busy != null || disabled === true;
  const canRestart = m != null && m.canManage && m.state !== 'offline' && busy == null;

  const apply = (to: { cores: number; ramGb: number; diskGb: number }) => {
    url.setTab(null);
    void card.resize(to);
  };
  const saveAccess = async (change: Parameters<typeof card.saveAccess>[0]) => {
    const ok = await card.saveAccess(change);
    return ok;
  };

  const saveName = async () => {
    const name = cleanName(renaming ?? '');
    if (name === null) return;
    if (name === m?.name) return setRenaming(null);
    if (await card.rename(name)) setRenaming(null);
  };

  const body = () => {
    if (card.loadError && !d) {
      return <ErrorRow text="Не удалось загрузить машину" onRetry={card.reload} />;
    }
    if (!d || !m || !st) return <Skeleton />;
    const off = m.state === 'offline' || m.state === 'disabled';
    // The hub knows only whether the machine answers: before that it is at the first step, after it all are done.
    const setup = d.setup ?? null;
    const needsTrust =
      !trusted &&
      ((setup?.runtime ?? m.runtime) === 'needs_trust' || (ownRequest && ownRequest.state === 'needs_trust'));
    const blocked =
      (setup?.runtime ?? m.runtime) === 'blocked' || (ownRequest && ownRequest.state === 'blocked');
    const request = hint?.trustRequest;
    const preparing = !off && !needsTrust && setup?.env != null && setup.env.applied < setup.env.total;
    const copyCmd = () => {
      void writeClipboard(START_CMD).then(
        () => {
          setCopied(true);
          window.setTimeout(() => setCopied(false), 2000);
        },
        () => undefined,
      );
    };
    const applyAgain = () => {
      setReapply('busy');
      api
        .meRun({ mode: 'update', machineId: m.id }, scope.kind === 'tenant' ? scope.tenant.slug : undefined)
        .then(
          () => {
            setReapply('sent');
            window.setTimeout(() => card.reload(), 4000);
          },
          () => setReapply('fail'),
        );
    };
    const pill =
      st.st === 'busy'
        ? { cls: 'info', label: st.label }
        : blocked
          ? { cls: 'bad', label: 'Доступ закрыт' }
          : needsTrust
            ? { cls: 'warn', label: 'Ждёт подтверждения' }
            : st.st === 'on'
              ? m.runnerOutdated
                ? { cls: 'warn', label: 'Нужно обновить' }
                : { cls: 'ok', label: setup ? 'Готова' : 'На связи' }
              : { cls: st.st === 'off' ? 'bad' : '', label: st.label };
    const fix =
      st.st === 'busy' ? (
        <div className="fixbox ok">
          <div className="row sp">
            <div>
              <b>{st.label}</b>
              <div className="mut sm">{st.hint}</div>
            </div>
            {busy?.kind === 'drain' && m.canManage && (
              <button type="button" className="md-link hd-link" onClick={() => void card.cancelRestart()}>
                Отменить
              </button>
            )}
          </div>
        </div>
      ) : disabled ? (
        <div className="fixbox">
          <b>{st.label}</b>
          <div className="mut sm" style={{ margin: '6px 0 10px' }}>
            {st.hint}
          </div>
          {m.canAdmin && (
            <Btn variant="primary" size="sm" icon="play" onClick={() => void card.enable()}>
              Подключить обратно
            </Btn>
          )}
        </div>
      ) : m.state === 'offline' ? (
        <div className="fixbox bad">
          <b>{st.label}</b>
          <div className="mut sm" style={{ marginTop: 6 }}>
            {st.hint}. Проверьте сеть или запустите агента на узле:
          </div>
          <div className="row" style={{ margin: '8px 0 10px', gap: 8 }}>
            <code className="hd-code" style={{ flex: 1, overflowX: 'auto', whiteSpace: 'nowrap' }}>
              {START_CMD}
            </code>
            <Btn variant="ghost" size="sm" icon="copy" onClick={copyCmd}>
              {copied ? 'Скопировано' : 'Копировать'}
            </Btn>
          </div>
          <Btn variant="primary" size="sm" icon="rotate-cw" onClick={() => card.reload()}>
            Проверить снова
          </Btn>
        </div>
      ) : needsTrust || blocked ? null : preparing && setup?.env ? (
        <div className="fixbox">
          <b>Синхронизация окружения</b>
          <div className="mut sm" style={{ marginTop: 6 }}>
            Применено {setup.env.applied} из {setup.env.total}.
          </div>
        </div>
      ) : m.runnerOutdated ? (
        <div className="fixbox">
          <b>Раннер устарел: {m.runnerVersion}</b>
          <div className="mut sm" style={{ margin: '6px 0 10px' }}>
            Обновится при мягком перезапуске раннера.
          </div>
          <Btn
            variant="primary"
            size="sm"
            icon="download"
            aria-disabled={!canRestart}
            title={!m.canManage ? NEEDS.team_lead : undefined}
            onClick={() => canRestart && url.setDlg('restart')}
          >
            Обновить раннер
          </Btn>
        </div>
      ) : null;
    return (
      <>
        {ws.error?.id === id && ws.error.untrusted && !needsTrust && !trusted && (
          <div className="md-err" role="alert">
            {ws.error.text}
          </div>
        )}
        {ws.error?.id === id && ws.error.ownWork && !card.error && (
          <DebugPanel
            busy={ws.busyId === id}
            failed={ws.error.debugFailed ?? null}
            onOpen={(reason) => void ws.debug(id, reason)}
            onClose={() => ws.clear()}
          />
        )}
        {(card.error || (ws.error?.id === id && !ws.error.untrusted && !ws.error.ownWork)) && (
          <div className="md-err" role="alert">
            <span>{card.error ?? ws.error?.text}</span>
            <button
              type="button"
              className="md-link"
              onClick={() => {
                card.clearError();
                ws.clear();
              }}
            >
              Закрыть
            </button>
          </div>
        )}
        <div className="row sp" style={{ marginBottom: 10 }}>
          <span className={`pill ${pill.cls}`}>
            <span className="hd-d" />
            {pill.label}
          </span>
          {m.runnerVersion && <span className="mut2 sm num">раннер v{m.runnerVersion}</span>}
        </div>
        <nav className="hx-set__nav hb-tabs" aria-label="Разделы машины" style={{ marginBottom: 14 }}>
          {DRAWER_TABS.map(([tId, tLabel]) => (
            <button
              key={tId}
              type="button"
              className="hx-set__nav-item"
              aria-current={activeTab === tId}
              onClick={() => setActiveTab(tId)}
            >
              <span>{tLabel}</span>
            </button>
          ))}
        </nav>
        <AcceptMachine m={m} onAccept={card.accept} />
        {ownRequest && <WorkspaceRequest machine={ownRequest} requests={requests} />}
        {requests.error && <ErrorRow text={requests.error} onRetry={requests.refresh} />}
        {trusted && (
          <div className="fixbox ok" role="status">
            Узел подтверждён
          </div>
        )}
        {blocked && !ownRequest && (
          <div className="fixbox bad">
            <b>Доступ закрыт правилами хаба</b>
            <div className="mut sm">
              Подтверждение узлов отключено. Обратитесь к администратору установки.
            </div>
          </div>
        )}
        {needsTrust && !ownRequest && (
          <div className="fixbox">
            <b>Узел ждёт подтверждения</b>
            {request?.requester && (
              <div className="mut sm" style={{ marginTop: 6 }}>
                {request.reminder ? 'Напоминание' : 'Заявка'} от {request.requester} ·{' '}
                {noticeTime(request.at, now).exact}
              </div>
            )}
            <div className="mut sm" style={{ margin: '6px 0 10px' }}>
              {setup?.canTrust
                ? 'Проверьте имя машины, владельца и пространство.'
                : 'Подтвердить узел может владелец пространства машины.'}
            </div>
            {setup?.canTrust && (
              <TrustMachine
                id={id}
                name={m.name}
                onTrusted={() => {
                  ws.clear();
                  setTrusted(true);
                  card.reload();
                }}
              />
            )}
          </div>
        )}
        {fix}
        {activeTab === 'summary' && (
          <>
            {(m.runnerVersion || (setup && setup.agents.length > 0)) && (
              <div className="sec" style={{ marginTop: 4 }}>
                <h4>Агенты и авторизация</h4>
                <div className={`${CARD} flat`}>
                  {setup?.agents.map((a) => {
                    const acc = setup.accounts.find((c) => c.provider === a.provider);
                    const statusPill = !a.installed
                      ? { cls: '', text: 'Не установлен' }
                      : a.login === 'out'
                        ? { cls: 'warn', text: 'Не авторизован' }
                        : acc
                          ? { cls: 'ok', text: `Авторизован · ${acc.label}` }
                          : a.login === 'in'
                            ? { cls: 'ok', text: 'Авторизован' }
                            : { cls: '', text: 'Установлен' };
                    return (
                      <div key={a.provider} className="v2-ag-row">
                        <div className="row" style={{ minWidth: 0, flex: 1 }}>
                          <span className={`v2-ag-row__ic v2-ag-row__ic--${a.provider}`}>
                            {a.provider === 'claude' ? 'C' : 'X'}
                          </span>
                          <div style={{ minWidth: 0 }}>
                            <div className="row" style={{ gap: 6, flexWrap: 'wrap' }}>
                              <span className="nm sm">{AGENT_NAME[a.provider]}</span>
                              {a.version && <span className="mut2 sm num">v{a.version}</span>}
                            </div>
                            <div style={{ marginTop: 4 }}>
                              <span className={`pill ${statusPill.cls}`}>{statusPill.text}</span>
                            </div>
                            {a.installed && a.login === 'out' && (m.canAdmin || m.mine) && !off && (
                              <div style={{ marginTop: 8 }}>
                                <AgentSignIn
                                  machineId={m.id}
                                  tenantId={m.tenantId}
                                  provider={a.provider}
                                  onPoll={card.reload}
                                />
                              </div>
                            )}
                          </div>
                        </div>
                      </div>
                    );
                  })}
                  {m.runnerVersion && (
                    <div className="v2-ag-row">
                      <div className="row" style={{ minWidth: 0 }}>
                        <span className="v2-ag-row__ic">H</span>
                        <div>
                          <div className="row" style={{ gap: 6 }}>
                            <span className="nm sm">Раннер harnessly</span>
                            <span className={`pill ${m.runnerOutdated ? 'warn' : 'ok'}`}>
                              v{m.runnerVersion}
                              {m.runnerOutdated ? ' · устарел' : ''}
                            </span>
                          </div>
                          {m.os && <div className="mut2 sm">{m.os}</div>}
                        </div>
                      </div>
                    </div>
                  )}
                </div>
              </div>
            )}
            {mlUrl && (
              <a className="md-ext" href={mlUrl} target="_blank" rel="noopener noreferrer">
                <span className="md-ext__ic">
                  <Icon i="activity" size="sm" />
                </span>
                <span className="md-ext__t">
                  <b>Подробнее в ML Core</b>
                  <small>процессы, логи и графики машины по минутам</small>
                </span>
                <Icon i="arrow-up-right" size="sm" className="md-ext__go" />
              </a>
            )}
            <ResourcesSection
              d={d}
              editing={url.tab === 'resources'}
              locked={locked}
              onEdit={() => url.setTab('resources')}
              onCancel={() => url.setTab(null)}
              onApply={apply}
              meters={
                m.cpu != null ? (
                  (
                    [
                      ['Процессор', m.cpu],
                      ['Память', m.ram],
                      ['Диск', m.disk],
                    ] as const
                  ).map(([l, v]) =>
                    v == null ? null : (
                      <div key={l} className="row" style={{ margin: '6px 0' }}>
                        <span className="mut" style={{ width: 90 }}>
                          {l}
                        </span>
                        <div style={{ flex: 1 }}>
                          <span
                            className="hd-meter"
                            data-t={v > 85 ? 'bad' : v > 65 ? 'warn' : 'ok'}
                            style={{ '--w': `${Math.max(2, Math.min(100, v))}%` } as CSSProperties}
                          >
                            <i />
                          </span>
                        </div>
                        <span className="num" style={{ width: 44 }}>
                          {Math.round(v)}%
                        </span>
                      </div>
                    ),
                  )
                ) : (
                  <div className="mut sm">Появятся, когда машина будет на связи.</div>
                )
              }
            />
            <div className="sec">
              <h4>Нагрузка за сутки</h4>
              <div className="md-load">
                <LoadRow label="Процессор" values={d.series.cpu} off={off} />
                <LoadRow label="Память" values={d.series.ram} off={off} />
                <LoadRow label="Диск" values={d.series.disk} off={off} />
              </div>
            </div>
            <div className="sec">
              <h4>Узел</h4>
              <div className="hx-set__card">
                <div className="hx-set__row">
                  <div className="hx-set__row-text">
                    <div className="hx-set__row-label">
                      {m.ownerName
                        ? `Владелец — ${m.ownerName}`
                        : `Общий узел${m.teamName ? ` команды ${m.teamName}` : ''}`}
                    </div>
                  </div>
                  {m.canAdmin && (
                    <Btn
                      variant="outline"
                      size="sm"
                      aria-disabled={locked}
                      onClick={() => {
                        if (locked) return;
                        card.clearError();
                        url.setDlg('owner');
                      }}
                    >
                      Передать
                    </Btn>
                  )}
                </div>
                <div className="hx-set__row">
                  <div className="hx-set__row-text">
                    <div className="hx-set__row-label">
                      {m.tenantName}
                      {m.teamName ? ` · ${m.teamName}` : ''}
                    </div>
                  </div>
                  {m.canAdmin && (
                    <Btn variant="outline" size="sm" disabled={locked} onClick={() => url.setDlg('move')}>
                      Перенести
                    </Btn>
                  )}
                </div>
              </div>
            </div>
          </>
        )}

        {activeTab === 'access' && <AccessSection d={d} locked={locked} onSave={saveAccess} />}

        {activeTab === 'env' && (
          <div className="sec" style={{ marginTop: 4 }}>
            <h4>Окружение и подписка</h4>
            <div className="hx-set__card">
              <div className="hx-set__row">
                <div className="hx-set__row-text">
                  <div className="hx-set__row-label">Синхронизация окружения</div>
                  <div className="hx-set__row-desc">
                    {setup?.env
                      ? `Применено ${setup.env.applied} из ${setup.env.total}`
                      : 'Машина ещё не отчиталась'}
                  </div>
                </div>
                {m.mine && !disabled && m.state !== 'offline' && (
                  <Btn
                    variant="outline"
                    size="sm"
                    icon="rotate-cw"
                    busy={reapply === 'busy'}
                    disabled={busy != null}
                    onClick={applyAgain}
                  >
                    {reapply === 'sent' ? 'Запущено' : reapply === 'fail' ? 'Ещё раз' : 'Применить'}
                  </Btn>
                )}
              </div>
              <div className="hx-set__row">
                <div className="hx-set__row-text">
                  <div className="hx-set__row-label">Подписка</div>
                  <div className="hx-set__row-desc">
                    {setup && setup.accounts.length > 0
                      ? setup.accounts.map((c) => (c.plan ? `${c.label} (${c.plan})` : c.label)).join(', ')
                      : 'Чатов на машине ещё не было'}
                  </div>
                </div>
                {shell.features?.includes('env') && (
                  <Btn variant="ghost" size="sm" icon="arrow-right" onClick={() => navigate(`${base}/env`)}>
                    Окружение
                  </Btn>
                )}
              </div>
            </div>
          </div>
        )}

        {activeTab === 'manage' && (
          <>
            <BuilderSection id={id} tenantId={m.tenantId} canAdmin={m.canAdmin} />
            {m.canSeeDebug === true && <DebugLog id={id} />}
            <div className="sec">
              <h4>Действия</h4>
              <div className="row" style={{ flexWrap: 'wrap', gap: 8 }}>
                {m.canManage && canOpen(m) && (
                  <Btn variant="outline" size="sm" busy={ws.busyId === id} onClick={() => void ws.open(id)}>
                    Открыть машину
                  </Btn>
                )}
                {m.canAdmin && renaming === null && busy == null && (
                  <Btn variant="outline" size="sm" onClick={() => setRenaming(m.name)}>
                    Переименовать
                  </Btn>
                )}
                {!disabled && (
                  <Btn
                    variant="outline"
                    size="sm"
                    icon="rotate-cw"
                    aria-disabled={!canRestart}
                    title={
                      !m.canManage
                        ? NEEDS.team_lead
                        : m.state === 'offline'
                          ? 'Машина не на связи'
                          : undefined
                    }
                    onClick={() => canRestart && url.setDlg('restart')}
                  >
                    Перезапустить
                  </Btn>
                )}
                {!disabled && (
                  <Btn
                    variant="outline"
                    size="sm"
                    className="md-danger"
                    aria-disabled={!m.canAdmin || busy != null}
                    title={!m.canAdmin && m.needs ? NEEDS[m.needs] : undefined}
                    onClick={() => m.canAdmin && busy == null && url.setDlg('off')}
                  >
                    Отключить
                  </Btn>
                )}
                {m.canAdmin && (
                  <Btn
                    variant="outline"
                    size="sm"
                    icon="trash-2"
                    className="md-danger"
                    disabled={busy != null}
                    onClick={() => url.setDlg('remove')}
                  >
                    Убрать машину…
                  </Btn>
                )}
              </div>
              {m.canAdmin && renaming !== null && (
                <form
                  className="md-rename"
                  onSubmit={(e) => {
                    e.preventDefault();
                    void saveName();
                  }}
                >
                  <input
                    className="hx-set__input"
                    value={renaming}
                    maxLength={60}
                    autoFocus
                    aria-label="Название машины"
                    aria-invalid={cleanName(renaming) === null || undefined}
                    onChange={(e) => setRenaming(e.target.value)}
                  />
                  <Btn variant="ghost" size="sm" onClick={() => setRenaming(null)}>
                    Отмена
                  </Btn>
                  <Btn variant="primary" size="sm" type="submit" disabled={cleanName(renaming) === null}>
                    Сохранить
                  </Btn>
                </form>
              )}
            </div>
          </>
        )}
      </>
    );
  };

  const dialogs =
    d && m ? (
      <MachineDialogs
        dlg={!locked && (url.dlg === 'restart' ? canRestart : m.canAdmin) ? url.dlg : null}
        m={m}
        plan={d.plan}
        onClose={() => url.setDlg(null)}
        onRestart={(what, when) => {
          url.setDlg(null);
          void card.restart(what, when);
        }}
        onOff={() => {
          url.setDlg(null);
          void card.disable();
        }}
        onMoved={() => {
          url.setDlg(null);
          onRemoved();
        }}
        people={d.candidates}
        ownerError={card.error}
        onOwner={async (userId, history) => {
          const ok = await card.assignOwner(userId, history);
          if (ok) url.setDlg(null);
          return ok;
        }}
        onRemove={() => {
          url.setDlg(null);
          void card.remove().then((ok) => ok && onRemoved());
        }}
      />
    ) : null;

  return (
    <Drawer
      open={open}
      onClose={url.close}
      className="md"
      label="Машина"
      lead={
        <span className="md-ic">
          <Icon i="server" />
        </span>
      }
      title={m?.name ?? ''}
      sub={m ? cardSub(m) : undefined}
      over={<>{dialogs}</>}
    >
      {body()}
    </Drawer>
  );
};
