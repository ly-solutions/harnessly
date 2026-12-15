import { createContext, useContext, useLayoutEffect, useState, type ReactNode } from 'react';

export const LAUNCH_MIN_MS = 800;

interface ILaunch {
  start: (art: ReactNode) => () => void;
  started: () => boolean;
  cancel: () => void;
}
const LaunchContext = createContext<ILaunch | null>(null);

// The marker mounts only for a real wait. Preloading a chunk or rendering a cached
// page never mounts it. A handoff from Suspense to the data wait keeps the same art.
export function LaunchPending({ children }: { children: ReactNode }) {
  const launch = useContext(LaunchContext);
  useLayoutEffect(() => launch?.start(children), [launch, children]);
  return launch ? null : children;
}

export function LaunchFailed() {
  const launch = useContext(LaunchContext);
  useLayoutEffect(() => launch?.cancel(), [launch]);
  return null;
}

// A busy main thread can spend hundreds of milliseconds in the initial commit.
// Start counting only after the browser has had a frame to paint the artwork.
function useLaunchElapsed(active: boolean) {
  const [elapsed, setElapsed] = useState(false);
  useLayoutEffect(() => {
    if (!active || elapsed) return;
    let timer: number | undefined;
    let frame = requestAnimationFrame(() => {
      frame = requestAnimationFrame(() => {
        timer = window.setTimeout(() => setElapsed(true), LAUNCH_MIN_MS);
      });
    });
    return () => {
      cancelAnimationFrame(frame);
      window.clearTimeout(timer);
    };
  }, [active, elapsed]);
  return elapsed;
}

export function LaunchWindow({ children }: { children: ReactNode }) {
  const [art, setArt] = useState<ReactNode>(null);
  const [pending, setPending] = useState(false);
  const [launch] = useState(() => {
    let started = false;
    return {
      started: () => started,
      start: (node: ReactNode) => {
        started = true;
        setArt(node);
        setPending(true);
        return () => setPending(false);
      },
      cancel: () => setArt(null),
    };
  });
  const elapsed = useLaunchElapsed(art != null);
  const show = art != null && (pending || !elapsed);
  return (
    <LaunchContext.Provider value={launch}>
      {show && art}
      <div style={{ display: show ? 'none' : 'contents' }}>{children}</div>
    </LaunchContext.Provider>
  );
}

// Keep the real frame mounted and its handshake running. When the page chunk
// already showed the package splash, its window covers the minimum for both.
export function useFrameLaunch(key: string, loading: boolean, hasArtwork: boolean) {
  const page = useContext(LaunchContext);
  const [first] = useState(() => (loading && hasArtwork && !page?.started() ? key : null));
  const initial = key === first && hasArtwork;
  const elapsed = useLaunchElapsed(initial);
  return initial && !elapsed;
}
