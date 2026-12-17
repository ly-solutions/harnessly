// xterm over the runtime's terminal socket (README §39): the shared body of the agent's terminal and the own shells
// of the right pane. The socket comes back after a drop while the terminal is shown.
import { useCallback, useEffect, useRef, useState } from 'react';
import { ClipboardAddon } from '@xterm/addon-clipboard';
import { FitAddon } from '@xterm/addon-fit';
import { Unicode11Addon } from '@xterm/addon-unicode11';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { Terminal, type ITheme } from '@xterm/xterm';
import { isCopyKey, isPasteKey, isReservedKey, mappedBytes } from '@/next/features/terminal/keys';
import { isTyped, scrolledByTitle, swipeWheel, wheelAllowed } from '@/next/features/terminal/scroll';
import { skipIdleSelectionRedraws } from '@/next/features/terminal/selection-redraw';
import '@xterm/xterm/css/xterm.css';

const HEARTBEAT_MS = 30_000;
const RETRY_MS = 2000;

const FONT_SIZE = 12.5;
const LINE_HEIGHT = 1.2;
const SCROLLBACK = 5000;
/** A wheel notch glides over this long instead of jumping several rows; a trackpad moves by its own deltas. */
const SMOOTH_SCROLL_MS = 120;
/** The scrollbar's width: xterm draws it inside the screen and the fit leaves room for it. */
const SCROLLBAR_W = 6;

/** The terminal socket's frames (README §39): 0x00 keys, 0x01 output, 0x02 size, 0x03 heartbeat, 0x07 out of the
 *  history (copy mode) to the live screen. */
const FRAME = { input: 0, output: 1, resize: 2, beat: 3, bottom: 7 } as const;

const encoder = new TextEncoder();

const frame = (kind: number, body: Uint8Array): Uint8Array<ArrayBuffer> => {
  const out = new Uint8Array(body.length + 1);
  out[0] = kind;
  out.set(body, 1);
  return out;
};

const resizeFrame = (cols: number, rows: number) => {
  const out = new Uint8Array(5);
  const view = new DataView(out.buffer);
  out[0] = FRAME.resize;
  view.setUint16(1, cols);
  view.setUint16(3, rows);
  return out;
};

const isMac = () => /Mac|iPhone|iPad/.test(navigator.platform);

/** xterm needs concrete colours: the terminal's tokens (--hx-term-*) read from the element it sits in. */
const terminalTheme = (el: HTMLElement): ITheme => {
  const style = getComputedStyle(el);
  const token = (name: string) => style.getPropertyValue(name).trim();
  return {
    background: token('--hx-term-bg'),
    foreground: token('--hx-term-fg'),
    cursor: token('--hx-term-cursor'),
    cursorAccent: token('--hx-term-bg'),
    selectionBackground: token('--hx-term-select'),
    // The ruler beside the scrollbar draws a hairline of its own, white by default.
    overviewRulerBorder: 'transparent',
    scrollbarSliderBackground: token('--hx-term-scrollbar'),
    scrollbarSliderHoverBackground: token('--hx-term-scrollbar-hover'),
    scrollbarSliderActiveBackground: token('--hx-term-scrollbar-hover'),
  };
};

/** An unlaid-out container (closed dock, hidden tab) has nothing to measure: FitAddon would make it 2×1. */
const canFit = (el: HTMLElement) => el.isConnected && el.clientWidth > 0 && el.clientHeight > 0;

// Prepare only the empty renderer. No connection or keyboard focus until the person opens it.
const prepareTerminal = (el: HTMLDivElement) => {
  const term = new Terminal({
    fontFamily: getComputedStyle(el).fontFamily,
    fontSize: FONT_SIZE,
    lineHeight: LINE_HEIGHT,
    cursorBlink: true,
    // The scrollbar's colours carry alpha, as the page's own scrollbars.
    allowTransparency: true,
    // The Unicode 11 addon uses a proposed API.
    allowProposedApi: true,
    scrollback: SCROLLBACK,
    smoothScrollDuration: SMOOTH_SCROLL_MS,
    overviewRuler: { width: SCROLLBAR_W },
    theme: terminalTheme(el),
  });
  const fit = new FitAddon();
  term.loadAddon(fit);
  // Right widths for emoji and box drawing, links that open on a click, and OSC 52 writes to the clipboard.
  term.loadAddon(new Unicode11Addon());
  term.unicode.activeVersion = '11';
  term.loadAddon(new WebLinksAddon());
  term.loadAddon(new ClipboardAddon());
  term.open(el);
  skipIdleSelectionRedraws(term);
  if (canFit(el)) fit.fit();

  return { term, fit, width: el.clientWidth, height: el.clientHeight };
};

/** One socket per open terminal; it comes back after a drop while the panel is open. */
export const useTerminalSocket = (
  open: boolean,
  url: string,
  host: React.RefObject<HTMLDivElement | null>,
) => {
  // The pane is scrolled back into its history (tmux's copy mode): the page offers the way down.
  const [scrolled, setScrolled] = useState(false);
  const bottomRef = useRef<(() => void) | null>(null);
  const toBottom = useCallback(() => bottomRef.current?.(), []);
  // The wheel over what stands on the screen ("Down") still scrolls the terminal under it.
  const elementRef = useRef<HTMLElement | null>(null);
  const forwardWheel = useCallback((event: WheelEvent) => {
    const target = elementRef.current;
    if (!target) return;
    event.preventDefault();
    target.dispatchEvent(new WheelEvent('wheel', event));
  }, []);
  const warm = useRef<ReturnType<typeof prepareTerminal> | null>(null);
  useEffect(
    () => () => {
      warm.current?.term.dispose();
      warm.current = null;
    },
    [host, url],
  );
  useEffect(() => {
    if (open || typeof requestIdleCallback !== 'function') return;
    const id = requestIdleCallback(() => {
      const el = host.current;
      if (el && !warm.current && canFit(el) && !document.hidden) warm.current = prepareTerminal(el);
    });
    return () => cancelIdleCallback(id);
  }, [host, open, url]);
  useEffect(() => {
    const el = host.current;
    if (!open || !el) return;
    // Give the drawer a paint before xterm creates its DOM and measures fonts.
    // Cancel a quick open/close before it starts a socket or steals focus.
    let dispose: (() => void) | undefined;
    let mountFrame = requestAnimationFrame(() => {
      mountFrame = requestAnimationFrame(() => {
        if (el.isConnected) dispose = mount(el);
      });
    });
    function mount(el: HTMLDivElement) {
      const ready = warm.current;
      warm.current = null;
      const { term, fit } = ready ?? prepareTerminal(el);
      if (ready) {
        term.options.theme = terminalTheme(el);
        if (canFit(el) && (ready.width !== el.clientWidth || ready.height !== el.clientHeight)) fit.fit();
      }
      elementRef.current = term.element ?? null;
      let socket: WebSocket | null = null;
      let beat = 0;
      let retry = 0;
      let closed = false;
      const send = (data: Uint8Array<ArrayBuffer>) => {
        if (socket?.readyState === WebSocket.OPEN) socket.send(data);
      };
      const raw = (keys: string) => send(frame(FRAME.input, encoder.encode(keys)));
      // A key typed while the pane is scrolled back goes to the program: the pane comes down first, as in a terminal.
      let inHistory = false;
      const bottom = () => {
        send(new Uint8Array([FRAME.bottom]));
        inHistory = false;
        setScrolled(false);
      };
      bottomRef.current = () => {
        bottom();
        term.focus();
      };
      const type = (keys: string) => {
        if (inHistory && isTyped(keys)) bottom();
        raw(keys);
      };
      const connect = () => {
        const ws = new WebSocket(`${url}&cols=${term.cols}&rows=${term.rows}`);
        ws.binaryType = 'arraybuffer';
        socket = ws;
        ws.onopen = () => {
          send(resizeFrame(term.cols, term.rows));
          beat = window.setInterval(() => send(new Uint8Array([FRAME.beat])), HEARTBEAT_MS);
        };
        ws.onmessage = (event) => {
          const data = new Uint8Array(event.data as ArrayBuffer);
          if (data[0] === FRAME.output) term.write(data.subarray(1));
        };
        ws.onclose = () => {
          window.clearInterval(beat);
          if (!closed) retry = window.setTimeout(connect, RETRY_MS);
        };
      };
      connect();
      const input = term.onData(type);
      const title = term.onTitleChange((text) => {
        const state = scrolledByTitle(text);
        if (state === null) return;
        inHistory = state;
        setScrolled(inHistory);
      });

      // The wheel scrolls the output, never the input history: xterm turns it into ↑/↓ when the screen has no
      // scrollback of its own and nobody asked for the mouse — a tmux without the mouse. Then the wheel does nothing.
      term.attachCustomWheelEventHandler(() =>
        wheelAllowed(term.buffer.active.type, term.modes.mouseTrackingMode),
      );
      // A swipe on a phone is the wheel: tmux scrolls the history, or the program that asked for the mouse gets it.
      let touchY: number | null = null;
      const onTouchStart = (event: TouchEvent) => {
        touchY = event.touches.length === 1 ? event.touches[0].clientY : null;
      };
      const onTouchMove = (event: TouchEvent) => {
        if (touchY === null || term.modes.mouseTrackingMode === 'none') return;
        const y = event.touches[0].clientY;
        const { reports, used } = swipeWheel(y - touchY, el.clientHeight / Math.max(term.rows, 1));
        if (!reports) return;
        event.preventDefault();
        touchY += used;
        raw(reports);
      };
      const onTouchEnd = () => {
        touchY = null;
      };
      el.addEventListener('touchstart', onTouchStart, { passive: true });
      el.addEventListener('touchmove', onTouchMove, { passive: false });
      el.addEventListener('touchend', onTouchEnd);
      el.addEventListener('touchcancel', onTouchEnd);

      // The keys are the terminal's while it has the focus: xterm hands over only what the page reserves for itself
      // (see keys.ts), and what xterm does not turn into bytes (the digits, Esc) never reaches the page's handlers.
      const mac = isMac();
      term.attachCustomKeyEventHandler((event) => {
        if (isReservedKey(event)) return false;
        if (event.type !== 'keydown') return true;
        if (isCopyKey(event)) {
          event.preventDefault();
          const selected = term.getSelection();
          if (selected) void navigator.clipboard?.writeText(selected).catch(() => undefined);
          return false;
        }
        // The browser pastes into xterm's field, and xterm sends the paste on.
        if (isPasteKey(event)) return false;
        const bytes = mappedBytes(event, mac);
        if (bytes === null) return true;
        event.preventDefault();
        type(bytes);
        return false;
      });
      const keepKeys = (event: KeyboardEvent) => {
        if (!isReservedKey(event)) event.stopPropagation();
      };
      el.addEventListener('keydown', keepKeys);

      // The size follows the box once per frame, and the session hears of it only when the grid changed: a dock
      // dragged by its grip or a window resized no longer sends a size for every pixel.
      // A layout change (the pane widened, a tab moved) can take the focus out from under the terminal without the user
      // leaving it: the terminal keeps wanting it until the focus goes to another element, and takes it back after a fit.
      let wantsFocus = false;
      // A control that changes the layout (marked data-keeps-term-focus) takes the focus on its press without taking the
      // terminal's claim to it: the terminal gets the focus back once the layout has settled.
      const keeper = (target: EventTarget | null) =>
        target instanceof Element && target.closest('[data-keeps-term-focus]') !== null;
      const onFocusOut = (event: FocusEvent) => {
        if (event.relatedTarget && !keeper(event.relatedTarget)) wantsFocus = false;
      };
      let settleFrame = 0;
      const onKeeperClick = (event: MouseEvent) => {
        if (!wantsFocus || !keeper(event.target)) return;
        window.cancelAnimationFrame(settleFrame);
        settleFrame = window.requestAnimationFrame(() => {
          settleFrame = window.requestAnimationFrame(() => {
            settleFrame = 0;
            if (wantsFocus && !el.contains(document.activeElement)) term.focus();
          });
        });
      };
      document.addEventListener('click', onKeeperClick);
      const onFocusIn = () => {
        wantsFocus = true;
      };
      const onPointerDown = () => {
        wantsFocus = true;
        term.focus();
      };
      el.addEventListener('focusout', onFocusOut);
      el.addEventListener('focusin', onFocusIn);
      el.addEventListener('pointerdown', onPointerDown);
      let frameId = 0;
      let width = el.clientWidth;
      let height = el.clientHeight;
      const observer = new ResizeObserver(([entry]) => {
        if (frameId || !entry) return;
        const nextWidth = Math.round(entry.contentRect.width);
        const nextHeight = Math.round(entry.contentRect.height);
        if (nextWidth === width && nextHeight === height) return;
        width = nextWidth;
        height = nextHeight;
        frameId = window.requestAnimationFrame(() => {
          frameId = 0;
          if (!canFit(el)) return;
          fit.fit();
          if (wantsFocus && !el.contains(document.activeElement)) term.focus();
        });
      });
      observer.observe(el);
      const resized = term.onResize(({ cols, rows }) => send(resizeFrame(cols, rows)));
      term.focus();
      return () => {
        closed = true;
        window.clearTimeout(retry);
        window.clearInterval(beat);
        window.cancelAnimationFrame(frameId);
        window.cancelAnimationFrame(settleFrame);
        document.removeEventListener('click', onKeeperClick);
        observer.disconnect();
        el.removeEventListener('keydown', keepKeys);
        el.removeEventListener('focusout', onFocusOut);
        el.removeEventListener('focusin', onFocusIn);
        el.removeEventListener('pointerdown', onPointerDown);
        el.removeEventListener('touchstart', onTouchStart);
        el.removeEventListener('touchmove', onTouchMove);
        el.removeEventListener('touchend', onTouchEnd);
        el.removeEventListener('touchcancel', onTouchEnd);
        bottomRef.current = null;
        elementRef.current = null;
        setScrolled(false);
        title.dispose();
        input.dispose();
        resized.dispose();
        socket?.close();
        term.dispose();
      };
    }
    return () => {
      cancelAnimationFrame(mountFrame);
      dispose?.();
    };
  }, [open, url, host]);
  return { scrolled, toBottom, forwardWheel };
};
