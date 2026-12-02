import { Menu } from '@base-ui/react/menu';
import { useEffect, useRef, useState } from 'react';
import { DEVICES } from '@/next/features/designly/devices';
import type { IPageActions, IPanelPage } from '@/next/features/designly/panel/pages-tab';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import MenuPanel, { MenuRoot, useMenuActions } from '@/next/ui/menu-panel';

const deviceName = (id: string) => t(id ? `next.site.devices.${id}` : 'next.ds.pages.personalDevice');

export default function PageSettings({
  page,
  actions,
  onBack,
}: {
  page: IPanelPage;
  actions: IPageActions;
  onBack: () => void;
}) {
  const menu = useMenuActions();
  const back = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const stored = page.defaultDevice ?? '';
  const [saved, setSaved] = useState<{ previous: string; next: string } | null>(null);
  // The library is read again after a successful change. Show the returned choice until that read arrives.
  if (saved && saved.previous !== stored) setSaved(null);
  const value = saved?.previous === stored ? saved.next : stored;
  useEffect(() => {
    back.current?.focus();
  }, []);
  const change = async (device: string) => {
    if (busy || value === device) return;
    setBusy(true);
    try {
      await actions.setDevice(page.path, device);
      setSaved({ previous: stored, next: device });
    } catch (error) {
      actions.failed(error);
    } finally {
      setBusy(false);
    }
  };
  return (
    <section
      className="hx-ds__pane hx-ds-page-settings"
      aria-label={t('next.ds.pages.settings')}
      onKeyDown={(event) => {
        if (event.key === 'Escape' && !open) {
          event.stopPropagation();
          onBack();
        }
      }}
    >
      <header className="hx-ds-page-settings__head">
        <button
          ref={back}
          type="button"
          className="hx-head-btn"
          aria-label={t('next.ds.tab.pages')}
          onClick={onBack}
        >
          <Icon name="arrow-left" size="sm" />
        </button>
        <h3>{t('next.ds.pages.settings')}</h3>
      </header>
      <div className="hx-ds-page-settings__name">{page.name}</div>
      <div className="hx-ds-page-settings__field">
        <span>{t('next.ds.pages.openDevice')}</span>
        <MenuRoot
          actionsRef={menu}
          open={open}
          onOpenChange={(next) => {
            if (!next || !busy) setOpen(next);
          }}
        >
          <Menu.Trigger
            aria-disabled={busy}
            className="hx-ds-dd__btn"
            aria-label={t('next.ds.pages.openDevice')}
          >
            <span>{deviceName(value)}</span>
            <Icon name="chevron-down" size="sm" />
          </Menu.Trigger>
          <MenuPanel
            actions={menu}
            label={t('next.ds.pages.openDevice')}
            className="hx-cmenu hx-page-menu hx-page-menu--devices"
          >
            <Menu.RadioGroup value={value} onValueChange={(id: string) => void change(id)}>
              {['', ...DEVICES.map((d) => d.id)].map((id) => (
                <Menu.RadioItem
                  closeOnClick
                  key={id}
                  value={id}
                  className="hx-cmenu__item"
                  label={deviceName(id)}
                >
                  <span>{deviceName(id)}</span>
                  <Menu.RadioItemIndicator className="hx-page-menu__check">
                    <Icon name="check" size="sm" />
                  </Menu.RadioItemIndicator>
                </Menu.RadioItem>
              ))}
            </Menu.RadioGroup>
          </MenuPanel>
        </MenuRoot>
      </div>
    </section>
  );
}
