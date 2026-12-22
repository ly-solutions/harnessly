// Fullscreen presentation overlay for DeckView: PowerPoint/Keynote keyboard navigation
// (arrows, Space, Enter, Backspace, Home/End, numeric jump, B/W blackout/whiteout, L laser pointer,
// G slide overview grid, ? shortcut cheat sheet, F/Esc exit), click-to-advance, and auto-hiding HUD.
import { useCallback, useEffect, useRef, useState } from 'react';
import type { IDeckBoard } from '@/next/features/designly/deck/deck-view';
import { isTypingTarget } from '@/next/features/designly/deck/use-deck-keys';
import Icon from '@/next/ui/icon';
import Tooltip from '@/next/ui/tooltip';
import { SIDE } from '@/next/ui/hover-intent';
import { t } from '@/next/i18n';

const HUD_IDLE_MS = 2500;
const JUMP_COMMIT_MS = 900;

type TCurtain = 'black' | 'white' | null;

export interface IDeckFullProps {
  boards: readonly IDeckBoard[];
  index: number;
  total: number;
  step?: number;
  steps?: number;
  thumb: (board: string) => string | null;
  onGo: (index: number) => void;
  onStep: (delta: number) => void;
  onExit: () => void;
}

const DeckFullscreen = ({
  boards,
  index,
  total,
  step = 0,
  steps = 0,
  thumb,
  onGo,
  onStep,
  onExit,
}: IDeckFullProps) => {
  const [hudOn, setHudOn] = useState(true);
  const [hudHover, setHudHover] = useState(false);
  const [curtain, setCurtain] = useState<TCurtain>(null);
  const [laser, setLaser] = useState(false);
  const [grid, setGrid] = useState(false);
  const [help, setHelp] = useState(false);
  const [jumpBuf, setJumpBuf] = useState('');
  const [pointer, setPointer] = useState<{ x: number; y: number } | null>(null);

  const idleTimer = useRef<number | null>(null);
  const jumpTimer = useRef<number | null>(null);

  const wakeHud = useCallback(() => {
    setHudOn(true);
    if (idleTimer.current !== null) window.clearTimeout(idleTimer.current);
    idleTimer.current = window.setTimeout(() => setHudOn(false), HUD_IDLE_MS);
  }, []);

  useEffect(() => {
    idleTimer.current = window.setTimeout(() => setHudOn(false), HUD_IDLE_MS);
    return () => {
      if (idleTimer.current !== null) window.clearTimeout(idleTimer.current);
      if (jumpTimer.current !== null) window.clearTimeout(jumpTimer.current);
    };
  }, []);

  const commitJump = useCallback(
    (buf: string) => {
      if (jumpTimer.current !== null) {
        window.clearTimeout(jumpTimer.current);
        jumpTimer.current = null;
      }
      setJumpBuf('');
      const num = Number.parseInt(buf, 10);
      if (!Number.isFinite(num) || num < 1 || total <= 0) return;
      onGo(Math.max(0, Math.min(total - 1, num - 1)));
    },
    [onGo, total],
  );

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      if (isTypingTarget(event.target)) return;

      const k = event.key;
      const low = k.toLowerCase();

      if (k === 'Escape') {
        event.preventDefault();
        event.stopPropagation();
        if (help) {
          setHelp(false);
          return;
        }
        if (grid) {
          setGrid(false);
          return;
        }
        if (curtain) {
          setCurtain(null);
          return;
        }
        if (jumpBuf) {
          if (jumpTimer.current !== null) window.clearTimeout(jumpTimer.current);
          setJumpBuf('');
          return;
        }
        onExit();
        return;
      }

      if (low === 'f') {
        event.preventDefault();
        event.stopPropagation();
        onExit();
        return;
      }

      if (k === '?' || k === '/') {
        event.preventDefault();
        event.stopPropagation();
        setHelp((v) => !v);
        return;
      }

      if (low === 'g') {
        event.preventDefault();
        event.stopPropagation();
        setHelp(false);
        setCurtain(null);
        setGrid((v) => !v);
        return;
      }

      if (low === 'l') {
        event.preventDefault();
        event.stopPropagation();
        setLaser((v) => !v);
        return;
      }

      if (low === 'b' || k === '.') {
        event.preventDefault();
        event.stopPropagation();
        setGrid(false);
        setHelp(false);
        setCurtain((c) => (c === 'black' ? null : 'black'));
        return;
      }

      if (low === 'w' || k === ',') {
        event.preventDefault();
        event.stopPropagation();
        setGrid(false);
        setHelp(false);
        setCurtain((c) => (c === 'white' ? null : 'white'));
        return;
      }

      if (grid || help) return;

      if (k >= '0' && k <= '9') {
        event.preventDefault();
        event.stopPropagation();
        const next = `${jumpBuf}${k}`.slice(0, 3);
        setJumpBuf(next);
        if (jumpTimer.current !== null) window.clearTimeout(jumpTimer.current);
        jumpTimer.current = window.setTimeout(() => commitJump(next), JUMP_COMMIT_MS);
        return;
      }

      if (k === 'Enter' && jumpBuf) {
        event.preventDefault();
        event.stopPropagation();
        commitJump(jumpBuf);
        return;
      }

      if (
        k === 'ArrowRight' ||
        k === 'ArrowDown' ||
        k === 'PageDown' ||
        k === ' ' ||
        k === 'Enter' ||
        low === 'n'
      ) {
        event.preventDefault();
        event.stopPropagation();
        if (curtain) {
          setCurtain(null);
          return;
        }
        onStep(1);
        return;
      }

      if (k === 'ArrowLeft' || k === 'ArrowUp' || k === 'PageUp' || k === 'Backspace' || low === 'p') {
        event.preventDefault();
        event.stopPropagation();
        if (curtain) {
          setCurtain(null);
          return;
        }
        onStep(-1);
        return;
      }

      if (k === 'Home') {
        event.preventDefault();
        event.stopPropagation();
        setCurtain(null);
        onGo(0);
        return;
      }

      if (k === 'End') {
        event.preventDefault();
        event.stopPropagation();
        setCurtain(null);
        onGo(Math.max(0, total - 1));
      }
    };

    window.addEventListener('keydown', onKeyDown, true);
    return () => window.removeEventListener('keydown', onKeyDown, true);
  }, [commitJump, curtain, grid, help, jumpBuf, onExit, onGo, onStep, total]);

  const showHud = hudOn || hudHover || grid || help;
  const idle = !showHud && !laser && !curtain;

  const onStageClick = (event: React.MouseEvent<HTMLDivElement>) => {
    if (curtain) {
      setCurtain(null);
      return;
    }
    const rect = event.currentTarget.getBoundingClientRect();
    const relX = rect.width > 0 ? (event.clientX - rect.left) / rect.width : 0.5;
    onStep(relX < 0.2 ? -1 : 1);
  };

  return (
    <div
      className="hx-deck-full"
      data-idle={idle ? '1' : '0'}
      data-laser={laser ? '1' : '0'}
      onMouseMove={(event) => {
        wakeHud();
        if (laser) setPointer({ x: event.clientX, y: event.clientY });
      }}
    >
      {/* Click-to-advance surface over the slide (left 20% = prev, right 80% = next). */}
      {!grid && !help && (
        <div
          className="hx-deck-full__click"
          role="presentation"
          onClick={onStageClick}
          onContextMenu={(event) => {
            event.preventDefault();
            onStep(-1);
          }}
        />
      )}

      {/* Blackout / whiteout curtain (PowerPoint B / W). */}
      {curtain && (
        <div
          className="hx-deck-full__curtain"
          data-tone={curtain}
          role="button"
          tabIndex={0}
          aria-label={t('next.deck.full.curtainExit')}
          onClick={() => setCurtain(null)}
        >
          {showHud && <span className="hx-deck-full__curtain-hint">{t('next.deck.full.curtainHint')}</span>}
        </div>
      )}

      {/* Laser pointer dot. */}
      {laser && pointer && !grid && !help && (
        <div
          className="hx-deck-full__laser"
          style={{ transform: `translate3d(${pointer.x}px, ${pointer.y}px, 0)` }}
          aria-hidden="true"
        />
      )}

      {/* Slide overview grid (G). */}
      {grid && (
        <div
          className="hx-deck-full__grid-wrap"
          role="dialog"
          aria-label={t('next.deck.full.grid')}
          onClick={(event) => {
            if (event.target === event.currentTarget) setGrid(false);
          }}
        >
          <div className="hx-deck-full__grid-head">
            <span>{t('next.deck.full.grid')}</span>
            <button
              type="button"
              className="hx-deck-full__hud-btn"
              aria-label={t('next.deck.full.close')}
              onClick={() => setGrid(false)}
            >
              <Icon name="x" size="sm" />
            </button>
          </div>
          <div className="hx-deck-full__grid">
            {boards.map((board, i) => {
              const src = thumb(board.path);
              return (
                <button
                  key={board.path}
                  type="button"
                  className="hx-deck-full__card"
                  data-on={i === index ? '1' : '0'}
                  onClick={() => {
                    onGo(i);
                    setGrid(false);
                  }}
                >
                  <div className="hx-deck-full__thumb">
                    {src ? <img src={src} alt={board.title} /> : <span>{i + 1}</span>}
                  </div>
                  <div className="hx-deck-full__card-meta">
                    <span className="hx-deck-full__card-num">{i + 1}</span>
                    <span className="hx-deck-full__card-title">{board.title}</span>
                  </div>
                </button>
              );
            })}
          </div>
        </div>
      )}

      {/* Keyboard shortcuts cheat sheet (?). */}
      {help && (
        <div
          className="hx-deck-full__help"
          role="dialog"
          aria-label={t('next.deck.full.keys')}
          onClick={(event) => {
            if (event.target === event.currentTarget) setHelp(false);
          }}
        >
          <div className="hx-deck-full__help-card">
            <div className="hx-deck-full__help-head">
              <strong>{t('next.deck.full.keys')}</strong>
              <button
                type="button"
                className="hx-deck-full__hud-btn"
                aria-label={t('next.deck.full.close')}
                onClick={() => setHelp(false)}
              >
                <Icon name="x" size="sm" />
              </button>
            </div>
            <dl className="hx-deck-full__keys">
              <div>
                <dt>→ · ↓ · Space · Enter</dt>
                <dd>{t('next.deck.full.keyNext')}</dd>
              </div>
              <div>
                <dt>← · ↑ · Backspace</dt>
                <dd>{t('next.deck.full.keyPrev')}</dd>
              </div>
              <div>
                <dt>Home / End</dt>
                <dd>{t('next.deck.full.keyEnds')}</dd>
              </div>
              <div>
                <dt>1–9 + Enter</dt>
                <dd>{t('next.deck.full.keyJump')}</dd>
              </div>
              <div>
                <dt>G</dt>
                <dd>{t('next.deck.full.grid')}</dd>
              </div>
              <div>
                <dt>L</dt>
                <dd>{t('next.deck.full.laser')}</dd>
              </div>
              <div>
                <dt>B / W</dt>
                <dd>{t('next.deck.full.keyCurtain')}</dd>
              </div>
              <div>
                <dt>Esc / F</dt>
                <dd>{t('next.deck.full.exit')}</dd>
              </div>
            </dl>
          </div>
        </div>
      )}

      {/* Numeric jump indicator. */}
      {jumpBuf && (
        <div className="hx-deck-full__jump" role="status">
          {t('next.deck.full.jumpTo', { n: jumpBuf })}
        </div>
      )}

      {/* Auto-hiding bottom HUD capsule. */}
      <div
        className="hx-deck-full__hud"
        data-shown={showHud ? '1' : '0'}
        onMouseEnter={() => setHudHover(true)}
        onMouseLeave={() => {
          setHudHover(false);
          wakeHud();
        }}
      >
        <Tooltip
          label={t('next.deck.full.keyPrev')}
          keys={['←']}
          side={SIDE.top}
          disabled={index <= 0 && step <= 0}
        >
          <button
            type="button"
            className="hx-deck-full__hud-btn"
            aria-label={t('next.deck.full.keyPrev')}
            disabled={index <= 0 && step <= 0}
            onClick={() => onStep(-1)}
          >
            <Icon name="chevron-left" size="sm" />
          </button>
        </Tooltip>
        <Tooltip label={t('next.deck.full.grid')} keys={['G']} side={SIDE.top}>
          <button
            type="button"
            className="hx-deck-full__counter"
            aria-label={t('next.deck.full.grid')}
            onClick={() => {
              setHelp(false);
              setCurtain(null);
              setGrid((v) => !v);
            }}
          >
            {index + 1} / {total}
            {steps > 0 && (
              <span className="hx-deck-full__step">
                {' '}
                · {step}/{steps}
              </span>
            )}
          </button>
        </Tooltip>
        <Tooltip
          label={t('next.deck.full.keyNext')}
          keys={['→']}
          side={SIDE.top}
          disabled={index >= total - 1 && step >= steps}
        >
          <button
            type="button"
            className="hx-deck-full__hud-btn"
            aria-label={t('next.deck.full.keyNext')}
            disabled={index >= total - 1 && step >= steps}
            onClick={() => onStep(1)}
          >
            <Icon name="chevron-right" size="sm" />
          </button>
        </Tooltip>
        <span className="hx-deck-full__sep" aria-hidden="true" />
        <Tooltip label={t('next.deck.full.grid')} keys={['G']} side={SIDE.top}>
          <button
            type="button"
            className="hx-deck-full__hud-btn"
            data-on={grid ? '1' : '0'}
            aria-pressed={grid}
            aria-label={t('next.deck.full.grid')}
            onClick={() => {
              setHelp(false);
              setCurtain(null);
              setGrid((v) => !v);
            }}
          >
            <Icon name="layout-grid" size="sm" />
          </button>
        </Tooltip>
        <Tooltip label={t('next.deck.full.laser')} keys={['L']} side={SIDE.top}>
          <button
            type="button"
            className="hx-deck-full__hud-btn"
            data-on={laser ? '1' : '0'}
            aria-pressed={laser}
            aria-label={t('next.deck.full.laser')}
            onClick={() => setLaser((v) => !v)}
          >
            <Icon name="laser-pointer" size="sm" />
          </button>
        </Tooltip>
        <Tooltip label={t('next.deck.full.blackout')} keys={['B']} side={SIDE.top}>
          <button
            type="button"
            className="hx-deck-full__hud-btn"
            data-on={curtain === 'black' ? '1' : '0'}
            aria-pressed={curtain === 'black'}
            aria-label={t('next.deck.full.blackout')}
            onClick={() => {
              setGrid(false);
              setHelp(false);
              setCurtain((c) => (c === 'black' ? null : 'black'));
            }}
          >
            <Icon name="moon" size="sm" />
          </button>
        </Tooltip>
        <Tooltip label={t('next.deck.full.keys')} keys={['?']} side={SIDE.top}>
          <button
            type="button"
            className="hx-deck-full__hud-btn"
            data-on={help ? '1' : '0'}
            aria-pressed={help}
            aria-label={t('next.deck.full.keys')}
            onClick={() => setHelp((v) => !v)}
          >
            <Icon name="keyboard" size="sm" />
          </button>
        </Tooltip>
        <span className="hx-deck-full__sep" aria-hidden="true" />
        <Tooltip label={t('next.deck.full.exit')} keys={['Esc']} side={SIDE.top}>
          <button
            type="button"
            className="hx-deck-full__hud-btn"
            aria-label={t('next.deck.full.exit')}
            onClick={onExit}
          >
            <Icon name="minimize-2" size="sm" />
          </button>
        </Tooltip>
      </div>
    </div>
  );
};

export default DeckFullscreen;
