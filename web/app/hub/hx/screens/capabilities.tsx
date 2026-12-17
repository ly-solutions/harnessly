// The «Возможности» screen of the organization's settings (admin): every part of the hub that is on or off, in plain
// words, with where it is decided. What the hub's own settings decide is shown and not changed here; a flag of the
// organization and a switch of the installation are toggled, by an administrator of the installation only (the hub
// says no to anyone else, so the toggle is not drawn for them). Its own chunk: it loads when the section is opened.
import { useState } from 'react';

import type { CapabilityItem } from '../../../hub-api/orgs';
import { orgErrorText } from '../../org/api/errors';
import { useOrg } from '../../org/context';
import { useLoad } from '../../org/hooks';
import { useNotifications } from '../notifications';
import WorkspaceExtension from './workspace-extension';
import { Titles } from '../shell';
import { stateOf, whereOf } from './capabilities-text';

const Row = ({
  item,
  busy,
  canChange,
  onToggle,
}: {
  item: CapabilityItem;
  busy: boolean;
  canChange: boolean;
  onToggle: (item: CapabilityItem) => void;
}) => {
  const labelId = `cap-${item.id}`;
  return (
    <div className="set" data-busy={busy ? 'true' : undefined}>
      <div>
        <div className="hd-t" id={labelId}>
          {item.name}
        </div>
        <div className="hd-d">{item.description}</div>
        <div className="hd-d">{whereOf(item)}</div>
        {item.needs && <div className="hd-d">Нужно: {item.needs}</div>}
        {!item.enabled && item.why && <div className="hd-d">Почему выключено: {item.why}</div>}
      </div>
      <div>
        {canChange && item.canToggle && !item.forced && item.source !== 'env' ? (
          <button
            type="button"
            className="hx-switch"
            role="switch"
            aria-checked={item.enabled ? 'true' : 'false'}
            aria-labelledby={labelId}
            disabled={busy}
            onClick={() => onToggle(item)}
          >
            <i />
          </button>
        ) : (
          <span className="mut sm" data-state={item.enabled ? 'on' : 'off'}>
            {stateOf(item)}
          </span>
        )}
      </div>
    </div>
  );
};

export const CapabilitiesPanel = ({ embedded = false }: { embedded?: boolean }) => {
  const { api, shell, refreshShell } = useOrg();
  const org = shell.org.slug;
  const notifications = useNotifications();
  // Includes instance-only configuration. Never seed this response from browser storage.
  const {
    data: value,
    error,
    reload,
  } = useLoad((api) => api.capabilities(org), [org, shell.viewer.id, shell.viewer.adminScope]);
  const canChange = shell.viewer.adminScope === 'instance' && value?.canChange === true;
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState<string | null>(null);
  const toggle = async (item: CapabilityItem) => {
    if (busy || !canChange || !item.canToggle || item.forced || item.source === 'env') return;
    setBusy(true);
    setFailed(null);
    try {
      await api.setCapability(org, item.source, item.id, !item.enabled);
      refreshShell();
      notifications.refresh();
      reload();
    } catch (e) {
      setFailed(orgErrorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      {!embedded && (
        <div className="hb-head hd-head">
          <Titles title="Возможности" scope={false} />
        </div>
      )}
      <div style={{ maxWidth: 1100 }}>
        {!value && !error && (
          <span className="hx-sk" style={{ display: 'block', width: '100%', height: 120 }} />
        )}
        {error != null && (
          <p className="mut sm" role="alert">
            {orgErrorText(error)}{' '}
            <button type="button" className="hd-link" onClick={reload}>
              Повторить
            </button>
          </p>
        )}
        {value && (
          <>
            <p className="mut sm" style={{ marginTop: 0 }}>
              {canChange
                ? 'Проверьте область действия перед изменением. Одни настройки действуют в этой организации, другие — во всей установке.'
                : 'То, что задано в настройках хаба, меняет тот, кто его запускает. Переключатели доступны администратору установки: если нужна другая возможность, обратитесь к нему.'}
            </p>
            {failed && <p className="mut sm">{failed}</p>}
            {value.groups.map((group, i) => {
              const items = value.capabilities.filter((c) => c.group === group);
              if (items.length === 0) return null;
              return (
                <section key={group}>
                  <h2 className={i === 0 ? 'hd-sech is-first' : 'hd-sech'}>{group}</h2>
                  <div className="t-card viz-card dash-tile hd-card flat">
                    {items.map((item) => (
                      <Row key={item.id} item={item} busy={busy} canChange={canChange} onToggle={toggle} />
                    ))}
                  </div>
                </section>
              );
            })}
            {canChange && <WorkspaceExtension config={value.workspaceExtension} />}
          </>
        )}
      </div>
    </>
  );
};

const Screen = () => <CapabilitiesPanel />;

export default Screen;
