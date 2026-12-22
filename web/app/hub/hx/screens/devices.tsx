// The «Устройства» tab of the profile (docs/hub/devices.md): the person's computers paired with the hub
// through the desktop app, what each lets the hub's agents do with the window closed, and a way to take a right away or
// disconnect the computer. Opened inside the desktop app, the tab also pairs this computer and sets its rights: each
// right turned on is asked again in the app's own system dialog, and a folder is added with the system's picker.
import { useCallback, useEffect, useState, type ReactNode } from 'react';

import type { HubApi as Api } from '../../lib/api';
import { errorText } from '../../lib/errors';
import { currentLang } from '../../lib/i18n';
import type { Device, DeviceGrants } from '../../lib/types';
import { nativeShell, type INativeShell } from '../../../next/lib/native/native';
import { Btn } from '../ui';

/** This computer as the desktop app tells it (hub.device.status of native/bridge/schema.json). */
type LocalState = {
  paired: boolean;
  id?: string;
  hub?: string;
  grants: DeviceGrants;
  link: { state: string; error?: string; lastCall?: string };
  screenPermission: boolean;
};

/** The desktop app this page runs in when it can make this computer a device of the hub; null in a browser. */
const useDeviceShell = (): INativeShell | null | undefined => {
  const [shell, setShell] = useState<INativeShell | null | undefined>(undefined);
  useEffect(() => {
    let live = true;
    void nativeShell().then((s) => live && setShell(s?.has('hub.device.status') ? s : null));
    return () => {
      live = false;
    };
  }, []);
  return shell;
};

const RIGHTS: [keyof DeviceGrants, string, string][] = [
  ['screen', 'Экран', 'снимок экрана, окна приложений'],
  ['input', 'Ввод', 'щёлкать и печатать в приложениях'],
  ['browser', 'Браузер', 'открыть сайт'],
  ['files', 'Папки', 'читать выбранные папки'],
  ['apps', 'Приложения', 'открыть приложение'],
  ['clipboard', 'Буфер обмена', 'прочитать и записать'],
];
const rightName = (r: string) => RIGHTS.find(([k]) => k === r)?.[1] ?? r;
// The rights of computer use (the screen, apps and the clipboard) are hidden until its next executor arrives
// (docs/computer-policy-reference.md): the hub keeps them as they are, the page neither shows nor changes them.
const HIDDEN_RIGHTS = new Set<string>(['screen', 'apps', 'clipboard']);
const shownRight = (r: string) => !HIDDEN_RIGHTS.has(r);

const LINK_STATE: Record<string, string> = {
  off: 'выключена',
  connecting: 'подключается',
  online: 'на связи',
  waiting: 'нет связи, повторит',
  revoked: 'отключено в хабе',
};

const diagnoseConnection = (
  local: LocalState,
  here: Device | undefined,
): { degraded: boolean; summary: string; detail?: string } => {
  const state = local.link.state;
  const err = local.link.error;
  if (state === 'online' && here && !here.online) {
    return {
      degraded: true,
      summary: 'Хаб видит компьютер не в сети, хотя локальный клиент считает связь активной',
      detail: 'Соединение оборвалось на полпути — нажмите «Переподключить», чтобы заново поднять мост.',
    };
  }
  if (state === 'online') {
    return { degraded: false, summary: 'Связь с хабом: на связи' };
  }
  if (state === 'connecting') {
    return { degraded: true, summary: 'Локальный клиент подключается к хабу…', detail: err };
  }
  if (state === 'revoked') {
    return {
      degraded: true,
      summary: 'Устройство отключено со стороны хаба',
      detail: 'Подключите этот компьютер заново.',
    };
  }
  return {
    degraded: true,
    summary: `Локальный клиент отключён (${LINK_STATE[state] ?? state})`,
    detail: err || 'Приложение на компьютере потеряло связь с хабом.',
  };
};

const when = (iso: string): string =>
  new Date(iso).toLocaleString(currentLang(), {
    day: 'numeric',
    month: 'short',
    hour: '2-digit',
    minute: '2-digit',
  });

const Card = ({ children }: { children: ReactNode }) => (
  <div className="t-card viz-card dash-tile hd-card flat">{children}</div>
);

/** Whether the hub's switch for devices is on for the person: the list answers, or 404. */
export const useDevicesOn = (api: Api): boolean => {
  const [on, setOn] = useState(false);
  useEffect(() => {
    let live = true;
    api.me
      .devices()
      .then(() => live && setOn(true))
      .catch(() => live && setOn(false));
    return () => {
      live = false;
    };
  }, [api]);
  return on;
};

export const Devices = ({ api }: { api: Api }) => {
  const bridge = useDeviceShell();
  const [list, setList] = useState<Device[] | null>(null);
  const [local, setLocal] = useState<LocalState | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const load = useCallback(
    () =>
      Promise.all([
        api.me.devices().catch(() => ({ devices: [] as Device[] })),
        bridge ? bridge.call('hub.device.status').catch(() => null) : Promise.resolve(null),
      ]).then(([d, l]) => {
        setList(d.devices);
        setLocal(l);
      }),
    [api, bridge],
  );
  useEffect(() => {
    void load();
  }, [load]);

  const here = local?.paired ? list?.find((d) => d.id === local.id) : undefined;
  const recovering =
    !!local?.paired && (local.link.state !== 'online' || (here !== undefined && !here.online));

  useEffect(() => {
    if (!recovering) return;
    const timer = window.setInterval(() => {
      void load();
    }, 3000);
    return () => window.clearInterval(timer);
  }, [recovering, load]);

  const act = async (key: string, fn: () => Promise<unknown>) => {
    setBusy(key);
    setError(null);
    try {
      await fn();
      await load();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(null);
    }
  };

  const pair = () =>
    act('pair', async () => {
      if (!bridge) return;
      const me = await bridge.call('hub.device.begin');
      const dev = await api.me.pairDevice(me);
      setLocal(await bridge.call('hub.device.finish', { id: dev.id }));
    });
  const refresh = () => act('refresh', () => Promise.resolve());
  const reconnect = () =>
    act('reconnect', async () => {
      if (bridge && bridge.has('hub.device.reconnect')) {
        setLocal(await bridge.call('hub.device.reconnect'));
      }
    });
  const unpair = (d: Device) =>
    act('rm:' + d.id, async () => {
      await api.me.removeDevice(d.id);
      if (bridge && local?.id === d.id) setLocal(await bridge.call('hub.device.forget'));
    });
  const revoke = (d: Device, right: string) =>
    act(`rv:${d.id}:${right}`, () => api.me.changeDevice(d.id, { revoke: [right] }));
  const setLocalGrant = (g: DeviceGrants) =>
    act('grants', async () => {
      if (bridge) setLocal(await bridge.call('hub.device.grants', { grants: g }));
    });

  if (list === null || bridge === undefined)
    return <span className="hx-sk" style={{ display: 'block', height: 96 }} />;

  return (
    <>
      <div className="mut" style={{ marginBottom: 12 }}>
        Компьютер с приложением Harnessly, подключённый к хабу, доступен агентам хаба даже с закрытым окном
        приложения: снимок экрана, сайт в браузере, файлы выбранных папок, приложения, буфер обмена. Каждое
        право включается на самом компьютере, забрать его можно здесь или там.
      </div>

      {bridge && (
        <Card>
          <div className="hd-t" style={{ marginBottom: 8 }}>
            Этот компьютер
          </div>
          {local === null ? (
            <div style={{ display: 'flex', gap: 12, alignItems: 'center' }}>
              <span className="mut">
                Локальный мост приложения не отвечает — проверьте, что приложение Harnessly запущено.
              </span>
              <Btn size="sm" variant="ghost" busy={busy === 'refresh'} onClick={() => void refresh()}>
                Обновить
              </Btn>
            </div>
          ) : !local.paired ? (
            <div style={{ display: 'flex', gap: 12, alignItems: 'center' }}>
              <span className="mut">Не подключён к хабу.</span>
              <Btn size="sm" busy={busy === 'pair'} onClick={() => void pair()}>
                Подключить
              </Btn>
            </div>
          ) : (
            <LocalRights
              local={local}
              here={here}
              canReconnect={bridge.has('hub.device.reconnect')}
              busy={busy}
              onReconnect={() => void reconnect()}
              onRefresh={() => void refresh()}
              onSet={(g) => void setLocalGrant(g)}
              onFolder={() =>
                void act('folder', async () => {
                  if (bridge) setLocal(await bridge.call('hub.device.folder'));
                })
              }
            />
          )}
        </Card>
      )}

      <Card>
        <div
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            marginBottom: 8,
          }}
        >
          <div className="hd-t">Подключённые компьютеры</div>
          <Btn size="sm" variant="ghost" busy={busy === 'refresh'} onClick={() => void refresh()}>
            Обновить
          </Btn>
        </div>
        <table className="tbl">
          <thead>
            <tr>
              <th>Компьютер</th>
              <th>Связь</th>
              <th>Права агентов</th>
              <th />
            </tr>
          </thead>
          <tbody>
            {list.map((d) => {
              const isHere = here?.id === d.id;
              const statusText = d.online
                ? 'на связи'
                : isHere && local
                  ? local.link.state === 'online'
                    ? `хаб не видит мост · был ${when(d.lastSeenAt)}`
                    : `локальный клиент отключён · был ${when(d.lastSeenAt)}`
                  : `нет связи с агентом · был ${when(d.lastSeenAt)}`;
              return (
                <tr key={d.id}>
                  <td className="nm">
                    {d.name}
                    {isHere && <span className="mut"> · этот</span>}
                    <div className="mut sm">
                      {d.os} {d.arch} · с {when(d.createdAt)}
                    </div>
                  </td>
                  <td className="mut">{statusText}</td>
                  <td>
                    {d.rights.filter(shownRight).length === 0 && (
                      <span className="mut">ничего не разрешено</span>
                    )}
                    {d.rights.filter(shownRight).map((r) => (
                      <span
                        key={r}
                        style={{ display: 'inline-flex', alignItems: 'center', gap: 4, marginRight: 10 }}
                      >
                        {rightName(r)}
                        {r === 'files' && d.grants.files?.length ? (
                          <span className="mut sm" title={d.grants.files.join('\n')}>
                            ({d.grants.files.length})
                          </span>
                        ) : null}
                        <Btn
                          size="sm"
                          variant="ghost"
                          busy={busy === `rv:${d.id}:${r}`}
                          onClick={() => void revoke(d, r)}
                          title={`Забрать право «${rightName(r)}»`}
                        >
                          ×
                        </Btn>
                      </span>
                    ))}
                    {d.pending?.some(shownRight) ? (
                      <div className="mut sm">
                        Забрано, компьютер узнает при следующем подключении:{' '}
                        {d.pending.filter(shownRight).map(rightName).join(', ')}
                      </div>
                    ) : null}
                  </td>
                  <td className="num">
                    <Btn
                      size="sm"
                      variant="ghost"
                      busy={busy === 'rm:' + d.id}
                      onClick={() => void unpair(d)}
                    >
                      Отключить
                    </Btn>
                  </td>
                </tr>
              );
            })}
            {list.length === 0 && (
              <tr>
                <td className="mut" colSpan={4}>
                  Пока ни одного компьютера. Harnessly для Mac привязывает компьютер само после входа в этот
                  хаб. В прежнем приложении откройте эту вкладку и нажмите «Подключить». Компьютеры,
                  подключённые через harnessly connect, здесь не показываются.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </Card>
      {error && (
        <p className="mut sm" style={{ marginTop: 8 }}>
          {error}
        </p>
      )}
    </>
  );
};

const LocalRights = ({
  local,
  here,
  canReconnect,
  busy,
  onReconnect,
  onRefresh,
  onSet,
  onFolder,
}: {
  local: LocalState;
  here: Device | undefined;
  canReconnect: boolean;
  busy: string | null;
  onReconnect: () => void;
  onRefresh: () => void;
  onSet: (g: DeviceGrants) => void;
  onFolder: () => void;
}) => {
  const g = local.grants;
  const flip = (k: 'screen' | 'input' | 'browser' | 'apps' | 'clipboard') => onSet({ ...g, [k]: !g[k] });
  const diag = diagnoseConnection(local, here);
  return (
    <>
      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          gap: 8,
          alignItems: 'center',
          justifyContent: 'space-between',
          marginBottom: 8,
        }}
      >
        <div>
          <div className={diag.degraded ? 'sm' : 'mut sm'}>
            {diag.summary}
            {local.link.lastCall ? ` · последний вызов: ${local.link.lastCall}` : ''}
          </div>
          {diag.detail && <div className="mut sm">{diag.detail}</div>}
        </div>
        <div style={{ display: 'flex', gap: 6, alignItems: 'center' }}>
          {canReconnect && (
            <Btn
              size="sm"
              variant={diag.degraded ? 'primary' : 'ghost'}
              busy={busy === 'reconnect'}
              onClick={onReconnect}
            >
              Переподключить
            </Btn>
          )}
          <Btn size="sm" variant="ghost" busy={busy === 'refresh'} onClick={onRefresh}>
            Обновить
          </Btn>
        </div>
      </div>
      {RIGHTS.filter(([k]) => k !== 'files' && shownRight(k)).map(([k, name, d]) => (
        <label key={k} style={{ display: 'flex', gap: 8, alignItems: 'center', margin: '4px 0' }}>
          <input
            type="checkbox"
            checked={!!g[k]}
            disabled={busy === 'grants'}
            onChange={() => flip(k as 'screen' | 'input' | 'browser' | 'apps' | 'clipboard')}
          />
          <span>{name}</span>
          <span className="mut sm">{d}</span>
          {k === 'screen' && g.screen && !local.screenPermission && (
            <span className="mut sm">
              · macOS ещё не дал запись экрана: Системные настройки → Конфиденциальность → Запись экрана
            </span>
          )}
        </label>
      ))}
      <div style={{ margin: '8px 0 4px' }}>Папки, которые агенты могут читать:</div>
      {(g.files ?? []).map((f) => (
        <div key={f} style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
          <code className="sm">{f}</code>
          <Btn
            size="sm"
            variant="ghost"
            disabled={busy === 'grants'}
            onClick={() => onSet({ ...g, files: (g.files ?? []).filter((x) => x !== f) })}
          >
            Убрать
          </Btn>
        </div>
      ))}
      <Btn size="sm" variant="ghost" icon="plus" busy={busy === 'folder'} onClick={onFolder}>
        Добавить папку
      </Btn>
    </>
  );
};
