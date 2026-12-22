// The list's title is the switch between its two layouts: «Проекты ⌄» or «Входящие ⌄» opens a menu with both. It used
// to be an icon beside «+» that showed only while the pointer was on the label: hard to find, easy to hit by mistake.
import { Menu } from '@base-ui/react/menu';
import { t } from '@/next/i18n';
import Icon from '@/next/ui/icon';
import MenuPanel, { MenuRoot, useMenuActions } from '@/next/ui/menu-panel';

const LAYOUT = { folders: 'folders', inbox: 'inbox' } as const;
type TLayout = (typeof LAYOUT)[keyof typeof LAYOUT];

interface ILayoutPickerProps {
  inbox: boolean;
  onPick: (inbox: boolean) => void;
}

const LayoutPicker = ({ inbox, onPick }: ILayoutPickerProps) => {
  const menuActions = useMenuActions();
  const label = t('next.sidebar.layout.label');
  const options = [
    {
      value: LAYOUT.folders,
      icon: 'folders',
      title: t('next.sidebar.projects'),
      hint: t('next.sidebar.layout.foldersHint'),
    },
    {
      value: LAYOUT.inbox,
      icon: 'inbox',
      title: t('next.sidebar.inbox.label'),
      hint: t('next.sidebar.layout.inboxHint'),
    },
  ] as const;
  const value: TLayout = inbox ? LAYOUT.inbox : LAYOUT.folders;
  return (
    <MenuRoot actionsRef={menuActions}>
      <Menu.Trigger className="hx-layout-pick" aria-label={label} title={label}>
        <span>{inbox ? t('next.sidebar.inbox.label') : t('next.sidebar.projects')}</span>
        <Icon name="chevron-down" size="sm" className="hx-layout-pick__chev" />
      </Menu.Trigger>
      <MenuPanel
        actions={menuActions}
        className="hx-cmenu hx-cmenu--switch"
        label={label}
        side="bottom"
        align="start"
      >
        <Menu.RadioGroup value={value} onValueChange={(next: TLayout) => onPick(next === LAYOUT.inbox)}>
          {options.map((option) => (
            <Menu.RadioItem
              closeOnClick
              key={option.value}
              value={option.value}
              label={option.title}
              className="hx-cmenu__item hx-cmenu__item--two"
            >
              <Icon name={option.icon} size="sm" />
              <span className="hx-cmenu__txt">
                {option.title}
                <span className="hx-cmenu__hint">{option.hint}</span>
              </span>
              <Icon name="check" size="sm" className="hx-cmenu__check" />
            </Menu.RadioItem>
          ))}
        </Menu.RadioGroup>
      </MenuPanel>
    </MenuRoot>
  );
};

export default LayoutPicker;
