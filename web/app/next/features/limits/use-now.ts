// The clock of what tells the limits: their times are minutes, so it moves once in half a minute.
import { useEffect, useState } from 'react';

const TICK_MS = 30_000;

export const useNow = (): number => {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), TICK_MS);
    return () => window.clearInterval(timer);
  }, []);
  return now;
};
