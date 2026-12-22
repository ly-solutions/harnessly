// A hint of the next message in the empty field: half transparent, in the place of the placeholder, with the mark of the
// key that takes it into the field. A space does on every keyboard, the phone's too, and so do Tab and, on a touch
// screen, a tap; Esc or typing puts it away; it is never sent by itself. The keys are the field's (composer.tsx), which
// offers the hint only when nothing else has a use for them.
import { useEffect, useRef } from 'react';
import { t } from '@/next/i18n';

export interface IComposerSuggestion {
  /** The turn the hint is for: it is told to a screen reader once. */
  key: string;
  text: string;
  /** The person took the hint or put it away: it does not come back. */
  onDone: () => void;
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
  useEffect(() => {
    const node = line.current;
    if (!node) return;
    if (key === null) node.textContent = '';
    else if (!told.has(key)) {
      told.add(key);
      node.textContent = t(touch ? 'next.composer.hintTouch' : 'next.composer.hintTab', { text });
    }
  }, [key, text, touch]);
  return (
    <>
      <span ref={line} className="hx-composer__sr" role="status" aria-live="polite" />
      {hint &&
        (touch ? (
          <button
            type="button"
            className="hx-composer__next"
            aria-label={t('next.composer.hintTake', { text })}
            // The field keeps the focus, and with it the keyboard on the screen.
            onMouseDown={(event) => event.preventDefault()}
            onClick={onTake}
          >
            <span className="hx-composer__nexttext">{text}</span>
            <kbd>{t('next.composer.hintSpace')}</kbd>
          </button>
        ) : (
          <span className="hx-composer__next" aria-hidden="true">
            <span className="hx-composer__nexttext">{text}</span>
            <kbd>Tab</kbd>
          </span>
        ))}
    </>
  );
};

export default Suggestion;
