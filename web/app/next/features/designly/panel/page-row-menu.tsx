import { Menu } from '@base-ui/react/menu';
import { useState } from 'react';
import type { IPanelPage } from '@/next/features/designly/panel/pages-tab';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import MenuPanel, { MenuRoot, useMenuActions } from '@/next/ui/menu-panel';

interface IPageRowMenuProps {
  page: IPanelPage;
  href?: string;
  onPick: () => void;
  edit?: { settings: () => void; rename: () => void; duplicate: () => void; remove: (() => void) | null };
}

export default function PageRowMenu({ page, href, onPick, edit }: IPageRowMenuProps) {
  const menu = useMenuActions();
  const [asking, setAsking] = useState(false);
  return (
    <MenuRoot
      actionsRef={menu}
      onOpenChange={(open) => {
        if (!open) setAsking(false);
      }}
    >
      <Menu.Trigger
        className="hx-ds-pli__more"
        data-page-menu={page.path}
        aria-label={t('next.ds.pages.more')}
        title={t('next.ds.pages.more')}
      >
        <Icon name="ellipsis" size="sm" />
      </Menu.Trigger>
      <MenuPanel actions={menu} className="hx-cmenu hx-page-menu" align="end" label={t('next.ds.pages.more')}>
        {asking && edit ? (
          <>
            <div className="hx-page-menu__prompt">{t('next.ds.pages.removeAsk', { name: page.name })}</div>
            <Menu.Item className="hx-cmenu__item" onClick={() => setAsking(false)}>
              {t('next.ds.pages.cancel')}
            </Menu.Item>
            <Menu.Item className="hx-cmenu__item" data-danger="true" onClick={() => edit.remove?.()}>
              {t('next.ds.pages.removeYes')}
            </Menu.Item>
          </>
        ) : (
          <>
            <Menu.Item className="hx-cmenu__item" onClick={onPick}>
              <Icon name="arrow-right" size="sm" />
              {t('next.ds.pages.open')}
            </Menu.Item>
            {href && (
              <Menu.LinkItem className="hx-cmenu__item" href={href} target="_blank" rel="noreferrer">
                <Icon name="external-link" size="sm" />
                {t('next.ds.pages.openTab')}
              </Menu.LinkItem>
            )}
            {edit && (
              <>
                <Menu.Item className="hx-cmenu__item" onClick={edit.settings}>
                  <Icon name="sliders-horizontal" size="sm" />
                  {t('next.ds.pages.settings')}
                </Menu.Item>
                <Menu.Item className="hx-cmenu__item" onClick={edit.rename}>
                  <Icon name="pencil" size="sm" />
                  {t('next.ds.pages.rename')}
                </Menu.Item>
                <Menu.Item className="hx-cmenu__item" onClick={edit.duplicate}>
                  <Icon name="copy" size="sm" />
                  {t('next.ds.pages.duplicate')}
                </Menu.Item>
                <Menu.Item
                  className="hx-cmenu__item"
                  data-danger="true"
                  closeOnClick={false}
                  disabled={!edit.remove}
                  onClick={() => setAsking(true)}
                >
                  <Icon name="trash-2" size="sm" />
                  {t('next.ds.pages.remove')}
                </Menu.Item>
              </>
            )}
          </>
        )}
      </MenuPanel>
    </MenuRoot>
  );
}
