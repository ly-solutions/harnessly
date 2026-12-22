import { Menu } from '@base-ui/react/menu';
import { useState, type ReactElement } from 'react';
import Icon from '@/next/ui/icon';
import { t } from '@/next/i18n';
import { pointAnchor, type IMenuPoint } from '@/next/ui/context-menu';
import MenuPanel, { MenuRoot, useMenuActions } from '@/next/ui/menu-panel';
import { MenuItem, SheetMenu } from '@/next/ui/sheet-menu';
import { usePhone } from '@/next/ui/use-media';

export interface IProjectMenuProps {
  /** «⋯» at the end of the project's row. */
  trigger: ReactElement;
  name: string;
  /** Opened by a right click or two fingers: the menu stands at that point, not at «⋯». */
  at?: IMenuPoint | null;
  defaultOpen?: boolean;
  onOpenChange?: (open: boolean) => void;
  /** The menu has gone (its exit played). */
  onClosed?: () => void;
  onNewChat?: () => void;
  onLook?: () => void;
  onSettings?: () => void;
  onRename?: () => void;
  onDelete?: () => Promise<void>;
}

/** The menu of a project's row, including confirmation before removing its grouping. */
const ProjectMenu = ({
  trigger,
  name,
  at = null,
  defaultOpen = false,
  onOpenChange,
  onClosed,
  onNewChat,
  onLook,
  onSettings,
  onRename,
  onDelete,
}: IProjectMenuProps) => {
  const menuActions = useMenuActions();
  const phone = usePhone();
  const [confirming, setConfirming] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const view = confirming ? 'remove' : 'root';
  const reset = () => {
    setConfirming(false);
    setError(null);
  };
  const remove = async () => {
    if (!onDelete || pending) return;
    setPending(true);
    setError(null);
    try {
      await onDelete();
      reset();
    } catch (err) {
      setError(err instanceof Error ? err.message : t('next.sidebar.deleteProjectFailed'));
    } finally {
      setPending(false);
    }
  };

  const items = confirming ? (
    <>
      <div className="hx-cmenu__ask">
        <b>{t('next.sidebar.deleteProjectAsk', { project: name })}</b>
        <span>{t('next.sidebar.deleteProjectNote')}</span>
        {error && <span role="alert">{error}</span>}
      </div>
      <div className="hx-cmenu__row">
        <MenuItem className="hx-cmenu__btn" closeOnClick={false} disabled={pending} onClick={reset}>
          {t('next.rowMenu.cancel')}
        </MenuItem>
        <MenuItem
          className="hx-cmenu__btn"
          data-danger="true"
          closeOnClick={false}
          disabled={pending}
          onClick={() => void remove()}
        >
          {t('next.sidebar.deleteProjectYes')}
        </MenuItem>
      </div>
    </>
  ) : (
    <>
      {onNewChat && (
        <MenuItem className="hx-cmenu__item" onClick={onNewChat}>
          <Icon name="plus" size="sm" />
          <span className="hx-cmenu__txt">{t('next.sidebar.newChatIn', { project: name })}</span>
        </MenuItem>
      )}
      {onLook && (
        <MenuItem className="hx-cmenu__item" onClick={onLook}>
          <Icon name="palette" size="sm" />
          <span className="hx-cmenu__txt">{t('next.rowMenu.look')}</span>
        </MenuItem>
      )}
      {onSettings && (
        <MenuItem className="hx-cmenu__item" onClick={onSettings}>
          <Icon name="settings" size="sm" />
          <span className="hx-cmenu__txt">{t('next.sidebar.projectSettings', { project: name })}</span>
        </MenuItem>
      )}
      {onRename && (
        <MenuItem className="hx-cmenu__item" onClick={onRename}>
          <Icon name="pencil" size="sm" />
          <span className="hx-cmenu__txt">{t('next.sidebar.renameProject')}</span>
        </MenuItem>
      )}
      {onDelete && (
        <MenuItem
          className="hx-cmenu__item"
          data-danger="true"
          closeOnClick={false}
          onClick={() => setConfirming(true)}
        >
          <Icon name="trash-2" size="sm" />
          <span className="hx-cmenu__txt">{t('next.sidebar.deleteProject')}</span>
        </MenuItem>
      )}
    </>
  );

  const closed = () => {
    reset();
    onClosed?.();
  };
  if (phone)
    return (
      <SheetMenu
        trigger={trigger}
        label={t('next.sidebar.projectActions')}
        className="hx-cmenu hx-sheet-phone"
        view={view}
        defaultOpen={defaultOpen}
        onOpenChange={onOpenChange}
        onClosed={closed}
      >
        {items}
      </SheetMenu>
    );

  return (
    <MenuRoot
      actionsRef={menuActions}
      defaultOpen={defaultOpen}
      onOpenChange={(open) => onOpenChange?.(open)}
      onOpenChangeComplete={(open) => {
        if (!open) closed();
      }}
    >
      <Menu.Trigger render={trigger} />
      <MenuPanel
        actions={menuActions}
        className="hx-cmenu"
        label={t('next.sidebar.projectActions')}
        view={view}
        side="bottom"
        align={at ? 'start' : 'end'}
        sideOffset={at ? 2 : 6}
        anchor={at ? pointAnchor(at) : undefined}
      >
        {items}
      </MenuPanel>
    </MenuRoot>
  );
};

export default ProjectMenu;
