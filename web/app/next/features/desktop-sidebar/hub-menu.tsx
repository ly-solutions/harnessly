// Harnessly Desktop: where a new chat goes, said and chosen in one place. The server in front (a hub or a runtime)
// and the machine of it the next chat starts on; the menu lists the desktop's servers and the machines of the one in
// front, with the organization each belongs to. The shared sidebar wears it at the top in place of the product's name,
// the start page under its question.
import { Menu } from '@base-ui/react/menu';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import MenuPanel, { MenuRoot, useMenuActions } from '@/next/ui/menu-panel';
import type { IMachineChoice } from '@/next/features/sidebar/types';
import './hub-menu.css';

export interface IHubChoice {
  id: string;
  name: string;
  /** Its state in words when it is out of reach; '' when it answers. */
  note: string;
}

export interface IHubMenuProps {
  servers: readonly IHubChoice[];
  /** The server in front. */
  server: string | null;
  /** The machines of the server in front; [] when it has one or says none. */
  machines: readonly IMachineChoice[];
  /** The machine a new chat starts on. */
  machine: string | null;
  onServer: (id: string) => void;
  onMachine?: (id: string) => void;
  /** «Подключить сервер…» */
  onAdd?: () => void;
  /** At the top of the sidebar (the product's name) or under the start page's question (a chip). */
  variant: 'brand' | 'chip';
}

const HubMenu = ({
  servers,
  server,
  machines,
  machine,
  onServer,
  onMachine,
  onAdd,
  variant,
}: IHubMenuProps) => {
  const menuActions = useMenuActions();
  const front = servers.find((s) => s.id === server) ?? null;
  const current = machines.find((m) => m.id === machine) ?? null;
  const many = machines.length > 1 && !!onMachine;
  const name = front?.name ?? t('next.desktopHub.none');
  const trigger =
    variant === 'brand' ? (
      <Menu.Trigger
        className="hx-brand__name hx-brand__switch hx-hubmenu__brand"
        aria-label={t('next.desktopHub.label')}
      >
        <span className="hx-hubmenu__name">{name}</span>
        <Icon name="chevrons-up-down" size="sm" className="hx-brand__chev" />
      </Menu.Trigger>
    ) : (
      <Menu.Trigger className="hx-hubmenu__chip" aria-label={t('next.desktopHub.label')}>
        <Icon name="server" size="sm" />
        <span className="hx-hubmenu__chip-txt">
          {t('next.desktopHub.into', { server: name })}
          {current && many && <span className="hx-hubmenu__chip-vm"> · {current.name}</span>}
        </span>
        <Icon name="chevron-down" size="sm" />
      </Menu.Trigger>
    );
  return (
    <MenuRoot actionsRef={menuActions}>
      {trigger}
      <MenuPanel
        actions={menuActions}
        className="hx-cmenu hx-cmenu--switch hx-hubmenu"
        label={t('next.desktopHub.label')}
        side="bottom"
        align="start"
        sideOffset={6}
      >
        <Menu.Group>
          <Menu.GroupLabel className="hx-hubmenu__label">{t('next.desktopHub.servers')}</Menu.GroupLabel>
          {servers.map((s) => (
            <Menu.Item
              key={s.id}
              className="hx-cmenu__item hx-cmenu__item--two"
              aria-current={s.id === server ? 'page' : undefined}
              onClick={() => onServer(s.id)}
            >
              <Icon name="server" size="sm" />
              <span className="hx-cmenu__txt">
                {s.name}
                {s.note && <span className="hx-cmenu__hint">{s.note}</span>}
              </span>
              <Icon name="check" size="sm" className="hx-cmenu__check" />
            </Menu.Item>
          ))}
        </Menu.Group>
        {many && (
          <>
            <Menu.Separator className="hx-cmenu__sep" />
            <Menu.Group>
              <Menu.GroupLabel className="hx-hubmenu__label">
                {t('next.desktopHub.machines', { server: name })}
              </Menu.GroupLabel>
              {machines.map((m) => (
                <Menu.Item
                  key={m.id}
                  className="hx-cmenu__item hx-cmenu__item--two"
                  aria-current={m.id === machine ? 'page' : undefined}
                  disabled={m.off}
                  onClick={() => onMachine?.(m.id)}
                >
                  <Icon name="monitor" size="sm" />
                  <span className="hx-cmenu__txt">
                    {m.name}
                    {(m.space || m.note) && (
                      <span className="hx-cmenu__hint">{[m.space, m.note].filter(Boolean).join(' · ')}</span>
                    )}
                  </span>
                  <Icon name="check" size="sm" className="hx-cmenu__check" />
                </Menu.Item>
              ))}
            </Menu.Group>
          </>
        )}
        {onAdd && (
          <>
            <Menu.Separator className="hx-cmenu__sep" />
            <Menu.Item className="hx-cmenu__item" onClick={onAdd}>
              <Icon name="plus" size="sm" />
              <span className="hx-cmenu__txt">{t('next.desktopHub.add')}</span>
            </Menu.Item>
          </>
        )}
      </MenuPanel>
    </MenuRoot>
  );
};

export default HubMenu;
