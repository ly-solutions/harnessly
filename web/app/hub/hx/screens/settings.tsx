// The «Настройки организации» screen of the new hub (admin): the organization's own settings. The rule for apps on
// its machines, members' own machines and the links for the chat. The switch changes after the hub answered, and the machines get the rule with their list.
// Its own chunk: it loads when the person opens the section.
import { lazy, Suspense, useEffect, useState } from 'react';

import type { AppsConsent, DesignPolicy } from '../../../hub-api/orgs';
import { hubCache } from '../../lib/cache';
import { navigate, useLocation } from '../../lib/router';
import { orgErrorText, refusedAccess } from '../../org/api/errors';
import { useOrg } from '../../org/context';
import { kept } from '../../org/hooks';
import { Picker } from '../picker';
import { Titles } from '../shell';
import { LinksSection } from './links-section';
import { MarkSection } from './mark-section';

const CapabilitiesPanel = lazy(() =>
  import('./capabilities').then((m) => ({ default: m.CapabilitiesPanel })),
);

type Loaded = { value: AppsConsent } | { error: string };

// MemberMachines is «Участники подключают свои машины»: on, a member connects a machine of their own and it waits for
// an administrator's trust; off, only those who manage a tenant connect machines.
const MemberMachines = () => {
  const { api, shell, refreshShell } = useOrg();
  const [saved, setSaved] = useState<boolean | null>(null);
  const on = saved ?? shell.org.memberMachines !== false;
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<string | null>(null);
  const toggle = () => {
    if (busy) return;
    setBusy(true);
    setFailed(null);
    api.setMemberMachines(shell.org.slug, !on).then(
      (next) => {
        setSaved(next);
        setBusy(false);
        refreshShell();
      },
      (e: unknown) => {
        setFailed(orgErrorText(e));
        setBusy(false);
      },
    );
  };
  return (
    <>
      <div className="set" data-busy={busy ? 'true' : undefined}>
        <div>
          <div className="hd-t" id="member-machines-label">
            Участники подключают свои машины
          </div>
          <div className="hd-d">
            Участник сам подключает свою машину, а работать на ней можно после подтверждения администратора.
            Выключите, чтобы машины подключали только администраторы. Уже подключённые машины остаются.
          </div>
        </div>
        <div>
          <button
            type="button"
            className="hx-switch"
            role="switch"
            aria-checked={on ? 'true' : 'false'}
            aria-labelledby="member-machines-label"
            disabled={busy}
            onClick={toggle}
          >
            <i />
          </button>
        </div>
      </div>
      {failed && <p className="mut sm">{failed}</p>}
    </>
  );
};

// DesignProjects is the organization's rule for Sinopia projects: where a new project lives and which
// machines get copies. «Как на установке» leaves the field to the installation's default.
const DesignProjects = () => {
  const { api, shell } = useOrg();
  const org = shell.org.slug;
  const [policy, setPolicy] = useState<DesignPolicy | null>(null);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    api.designPolicy(org).then(
      (p) => live && setPolicy(p),
      (e: unknown) => live && setFailed(orgErrorText(e)),
    );
    return () => {
      live = false;
    };
  }, [api, org]);
  const change = (next: DesignPolicy) => {
    if (busy) return;
    setBusy(true);
    setFailed(null);
    api.setDesignPolicy(org, next).then(
      (p) => {
        setPolicy(p);
        setBusy(false);
      },
      (e: unknown) => {
        setFailed(orgErrorText(e));
        setBusy(false);
      },
    );
  };
  const placement = policy?.placement ?? '';
  const copies = policy?.copies ?? '';
  return (
    <>
      <h2 className="hd-sech" data-sec="design">
        Проекты Sinopia
        <span className="mut2 sm">Где лежат новые проекты и что попадает на машины участников.</span>
      </h2>
      <div className="t-card viz-card dash-tile hd-card flat">
        <div className="set" data-busy={busy ? 'true' : undefined}>
          <div>
            <div className="hd-t" id="design-placement-label">
              Новый проект
            </div>
            <div className="hd-d">
              «На машине автора» — файлы не уходят в хаб, пока владелец не поделится проектом. «В хабе» —
              коллеги с доступом открывают его, даже когда машина автора выключена. Уже созданные проекты
              остаются, где лежат.
            </div>
          </div>
          <div>
            <Picker<NonNullable<DesignPolicy['placement']> | ''>
              label="Новый проект"
              value={placement}
              disabled={!policy || busy}
              onChange={(v) => change({ ...policy, placement: v || undefined })}
              options={[
                { value: '', label: 'Как на установке' },
                { value: 'machine', label: 'На машине автора' },
                { value: 'hub', label: 'В хабе' },
              ]}
            />
          </div>
        </div>
        <div className="set" data-busy={busy ? 'true' : undefined}>
          <div>
            <div className="hd-t" id="design-copies-label">
              Копии на машины
            </div>
            <div className="hd-d">
              «По запросу» — на машину приезжают свои проекты и те, что человек взял в работу; остальные
              открываются из хаба. «Все доступные» — как раньше, каждый проект, к которому есть доступ. При
              переходе на «по запросу» чужие неизменённые копии уходят с машин.
            </div>
          </div>
          <div>
            <Picker<NonNullable<DesignPolicy['copies']> | ''>
              label="Копии на машины"
              value={copies}
              disabled={!policy || busy}
              onChange={(v) => change({ ...policy, copies: v || undefined })}
              options={[
                { value: '', label: 'Как на установке' },
                { value: 'demand', label: 'По запросу' },
                { value: 'auto', label: 'Все доступные' },
              ]}
            />
          </div>
        </div>
      </div>
      {failed && (
        <p className="mut sm" style={{ marginTop: 8 }}>
          {failed}
        </p>
      )}
    </>
  );
};

const Screen = () => {
  const { api, shell } = useOrg();
  const org = shell.org.slug;
  const keptKey = `apps-consent/${org}`;
  // null while it loads and no copy of the last visit is kept: a switch drawn from nothing would show a rule the hub
  // may not have.
  const [loaded, setLoaded] = useState<Loaded | null>(() => {
    const value = kept<AppsConsent>(keptKey);
    return value === 'ask' || value === 'auto' ? { value } : null;
  });
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<string | null>(null);

  useEffect(() => {
    let live = true;
    api.appsConsent(org).then(
      (value) => {
        if (!live) return;
        hubCache.set(keptKey, value);
        setLoaded({ value });
      },
      (e: unknown) => {
        if (!live) return;
        if (refusedAccess(e)) hubCache.remove(keptKey);
        setLoaded((l) => (l && 'value' in l && !refusedAccess(e) ? l : { error: orgErrorText(e) }));
      },
    );
    return () => {
      live = false;
    };
  }, [api, org, keptKey]);

  const value = loaded && 'value' in loaded ? loaded.value : null;
  const toggle = () => {
    if (value === null || busy) return;
    setBusy(true);
    setFailed(null);
    api.setAppsConsent(org, value === 'auto' ? 'ask' : 'auto').then(
      (next) => {
        hubCache.set(keptKey, next);
        setLoaded({ value: next });
        setBusy(false);
      },
      (e: unknown) => {
        setFailed(orgErrorText(e));
        setBusy(false);
      },
    );
  };

  const { path, search } = useLocation();
  const tab = new URLSearchParams(search).get('tab') === 'capabilities' ? 'capabilities' : 'space';
  const setTab = (next: 'space' | 'capabilities') => {
    const q = new URLSearchParams(search);
    if (next === 'space') q.delete('tab');
    else q.set('tab', next);
    const qs = q.toString();
    navigate(qs ? `${path}?${qs}` : path);
  };
  return (
    <>
      <div className="hb-head hd-head">
        <Titles title="Настройки" scope={false} />
      </div>
      <nav className="hx-set__nav hb-tabs hd-tabs" aria-label="Разделы настроек">
        <button
          type="button"
          className="hx-set__nav-item"
          aria-current={tab === 'space'}
          onClick={() => setTab('space')}
        >
          <span>Пространство</span>
        </button>
        <button
          type="button"
          className="hx-set__nav-item"
          aria-current={tab === 'capabilities'}
          onClick={() => setTab('capabilities')}
        >
          <span>Возможности</span>
        </button>
      </nav>
      {tab === 'capabilities' ? (
        <Suspense fallback={<div className="hxh-wait" role="status" aria-label="Загрузка" />}>
          <CapabilitiesPanel embedded />
        </Suspense>
      ) : (
        <div style={{ maxWidth: 1100 }}>
          <h2 className="hd-sech is-first" data-sec="chats">
            Машины и приложения
          </h2>
          <div className="t-card viz-card dash-tile hd-card flat">
            <div className="set" data-busy={busy ? 'true' : undefined}>
              <div>
                <div className="hd-t" id="apps-consent-label">
                  Не спрашивать разрешений у приложений
                </div>
                <div className="hd-d">
                  Приложения на машинах организации получат все права, которые просят, без вопроса. Уже
                  выданное при выключении остаётся.
                </div>
              </div>
              <div>
                {value === null ? (
                  <span className="hx-sk" style={{ display: 'inline-block', width: 40, height: 24 }} />
                ) : (
                  <button
                    type="button"
                    className="hx-switch"
                    role="switch"
                    aria-checked={value === 'auto' ? 'true' : 'false'}
                    aria-labelledby="apps-consent-label"
                    disabled={busy}
                    onClick={toggle}
                  >
                    <i />
                  </button>
                )}
              </div>
            </div>
            <MemberMachines key={String(shell.org.memberMachines)} />
          </div>
          {loaded && 'error' in loaded && (
            <p className="mut sm" style={{ marginTop: 8 }}>
              {loaded.error}
            </p>
          )}
          {failed && (
            <p className="mut sm" style={{ marginTop: 8 }}>
              {failed}
            </p>
          )}
          <DesignProjects />
          <MarkSection />
          <LinksSection />
        </div>
      )}
    </>
  );
};

export default Screen;
