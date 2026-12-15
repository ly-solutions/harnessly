import { Select } from '@base-ui/react/select';
import { useContext } from 'react';

import { Icon, LayerCtx } from './ui';
import './styles/picker.css';

/** A keyboard-accessible field. The popup lives above both scrolling cards and modal drawers. */
export const Picker = <Value extends string>({
  label,
  value,
  options,
  onChange,
  disabled,
  id,
  className = '',
}: {
  label: string;
  value: Value;
  options: { value: Value; label: string; hint?: string }[];
  onChange: (value: Value) => void;
  disabled?: boolean;
  id?: string;
  className?: string;
}) => {
  const layer = useContext(LayerCtx);
  return (
    <Select.Root<Value>
      items={options}
      disabled={disabled}
      value={value}
      onValueChange={(next) => {
        if (next !== null && next !== value) onChange(next);
      }}
    >
      <Select.Trigger id={id} aria-label={label} className={`hx-set__pick-btn hd-picker ${className}`}>
        <Select.Value />
        <Icon i="chevron-down" size="sm" />
      </Select.Trigger>
      <Select.Portal container={layer ?? undefined}>
        <Select.Positioner
          align="start"
          sideOffset={6}
          alignItemWithTrigger={false}
          className="hd-picker-pop"
        >
          <Select.Popup className="hd-picker-menu">
            <Select.List>
              {options.map((option) => (
                <Select.Item key={option.value} value={option.value} className="hx-set-menu__item">
                  <span className="hx-set-menu__text">
                    <Select.ItemText>{option.label}</Select.ItemText>
                    {option.hint && <span className="hx-set-menu__sub">{option.hint}</span>}
                  </span>
                  <Select.ItemIndicator>
                    <Icon i="check" size="sm" />
                  </Select.ItemIndicator>
                </Select.Item>
              ))}
            </Select.List>
          </Select.Popup>
        </Select.Positioner>
      </Select.Portal>
    </Select.Root>
  );
};
