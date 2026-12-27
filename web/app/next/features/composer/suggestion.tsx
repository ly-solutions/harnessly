// A hint of the next message in the empty field: half transparent, in the place of the placeholder. Tab takes it into the
// field, on a touch screen a tap does; Esc dismisses it, typing hides it while the draft is non-empty; it is never sent by itself. The keys are the
// field's (composer.tsx), which offers the hint only when nothing else has a use for them.
import { useEffect, useRef } from 'react';
import { t } from '@/next/i18n';

export interface IComposerSuggestion {
  /** The turn the hint is for: it is told to a screen reader once. */
  key: string;
  text: string;
  /** Short, localized provenance. Never included in the draft. */
  source?: string;
  /** Start measuring only when the composer actually offers this hint. */
  onShow?: () => () => void;
  /** The person took the hint or put it away: it does not come back. */
  onDone: () => void;
  /** Optional telemetry hook fired when the person accepts the hint with Tab/tap. */
  onTake?: () => void;
  /** Optional telemetry hook fired when the person explicitly dismisses the hint with Esc. */
  onDismiss?: () => void;
}

/** The hints a screen reader was told of. */
const told = new Set<string>();

interface ISuggestionProps {
  /** null: no hint now; the line for the screen reader stays, for a change in it to be heard. */
  hint: IComposerSuggestion | null;
  touch: boolean;
  onTake: () => void;
}

const Suggestion = ({ hint, touch, onTake }: ISuggestionProps) => {
  const line = useRef<HTMLSpanElement>(null);
  const key = hint?.key ?? null;
  const text = hint?.text ?? '';
  const source = hint?.source;
  const spoken = source ? `${source}. ${text}` : text;
  const show = hint?.onShow;
  useEffect(() => show?.(), [show, key]);
  useEffect(() => {
    const node = line.current;
    if (!node) return;
    if (key === null) node.textContent = '';
    else if (!told.has(key)) {
      if (told.size >= 512) told.delete(told.values().next().value!);
      told.add(key);
      node.textContent = t(touch ? 'next.composer.hintTouch' : 'next.composer.hintTab', { text: spoken });
    } else if (node.dataset.hint !== key) node.textContent = '';
    node.dataset.hint = key ?? '';
  }, [key, spoken, touch]);
  return (
    <>
      <span ref={line} className="hx-composer__sr" role="status" aria-live="polite" />
      {hint &&
        (touch ? (
          <button
            type="button"
            className="hx-composer__next"
            aria-label={t('next.composer.hintTake', { text: spoken })}
            // The field keeps the focus, and with it the keyboard on the screen.
            onMouseDown={(event) => event.preventDefault()}
            onClick={onTake}
          >
            <span className="hx-composer__nexttext">{text}</span>
            {source && <small className="hx-composer__nextsource">{source}</small>}
          </button>
        ) : (
          <span className="hx-composer__next" aria-hidden="true">
            <span className="hx-composer__nexttext">{text}</span>
            {source && <small className="hx-composer__nextsource">{source}</small>}
            <kbd>Tab</kbd>
          </span>
        ))}
    </>
  );
};

export default Suggestion;
