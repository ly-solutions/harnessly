// What goes along when a chat goes on with another model: a card for each way, one of them chosen. A way that cannot be
// taken now stays in sight with the reason.
import Icon from '@/next/ui/icon';
import '@/next/styles/picker.css';

export interface ICarryOption<T extends string> {
  id: T;
  title: string;
  desc: string;
  /** Why it cannot be chosen now; empty: it can. */
  why?: string;
}

export interface ICarryCardsProps<T extends string> {
  label: string;
  options: readonly ICarryOption<T>[];
  value: T;
  onChange: (id: T) => void;
  disabled?: boolean;
}

const CarryCards = <T extends string>({
  label,
  options,
  value,
  onChange,
  disabled = false,
}: ICarryCardsProps<T>) => (
  <>
    <div className="hx-pk__lbl hx-pk__lbl--carry">{label}</div>
    <div className="hx-pk__cards" role="radiogroup" aria-label={label}>
      {options.map((item, idx) => {
        const on = value === item.id && !item.why;
        return (
          <button
            key={item.id}
            type="button"
            role="radio"
            className={`hx-pk__card${on ? ' is-on' : ''}`}
            style={{ animationDelay: `${idx * 40}ms` }}
            aria-checked={on}
            disabled={!!item.why || disabled}
            onClick={() => onChange(item.id)}
          >
            <span className="hx-pk__radio" aria-hidden="true" />
            <span className="hx-pk__card-m">
              <span className="hx-pk__card-t">
                <span>{item.title}</span>
              </span>
              <span className="hx-pk__card-d">{item.desc}</span>
              {item.why && (
                <span className="hx-pk__card-why">
                  <Icon name="triangle-alert" size="sm" />
                  <span>{item.why}</span>
                </span>
              )}
            </span>
          </button>
        );
      })}
    </div>
  </>
);

export default CarryCards;
