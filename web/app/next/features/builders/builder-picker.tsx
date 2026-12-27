import { useEffect, useState } from 'react';
import { Menu } from '@base-ui/react/menu';
import Icon from '@/next/ui/icon';
import MenuPanel, { MenuRoot, useMenuActions } from '@/next/ui/menu-panel';

import { type BuilderPool, AUTO, builderOptions, loadBuilders } from './builders';
import { t } from '@/next/i18n';

/** «Где считать»: auto or a builder, with its load. The value is "" for auto, else the builder's id (send it as the job's
 * `builder`). `caps` are the labels the job needs; builders without them are not offered. */
export function BuilderPicker({
  value,
  onChange,
  caps = [],
  base = '',
  disabled,
}: {
  value: string;
  onChange: (value: string) => void;
  caps?: readonly string[];
  base?: string;
  disabled?: boolean;
}) {
  const [pool, setPool] = useState<BuilderPool>({ hub: false, builders: [] });
  const actions = useMenuActions();
  useEffect(() => {
    let live = true;
    const read = () => void loadBuilders(fetch, base).then((p) => live && setPool(p));
    read();
    const timer = setInterval(read, 15_000);
    return () => {
      live = false;
      clearInterval(timer);
    };
  }, [base]);

  const options = builderOptions(pool, caps);
  const activeValue = options.some((o) => o.value === value) ? value : AUTO;
  const current = options.find((o) => o.value === activeValue) ?? options[0];

  return (
    <MenuRoot actionsRef={actions}>
      <Menu.Trigger
        type="button"
        className="hx-scene3d__pick"
        aria-label={t('next.builders.where')}
        disabled={disabled}
      >
        <Icon name="server" size="sm" />
        <span className="hx-scene3d__pick-label">{current?.label ?? t('next.builders.auto')}</span>
        <Icon name="chevron-down" size="sm" className="hx-scene3d__pick-chev" />
      </Menu.Trigger>
      <MenuPanel
        actions={actions}
        label={t('next.builders.where')}
        side="bottom"
        align="start"
        sideOffset={6}
        className="hx-scene3d__menu"
      >
        {options.map((o) => {
          const selected = o.value === activeValue;
          return (
            <Menu.Item
              key={o.value || 'auto'}
              className="hx-option"
              disabled={o.disabled}
              aria-checked={selected}
              onClick={() => onChange(o.value)}
            >
              <span className="hx-option__name">{o.label}</span>
              {selected && <Icon name="check" size="sm" className="hx-option__check" />}
            </Menu.Item>
          );
        })}
      </MenuPanel>
    </MenuRoot>
  );
}
