import { useEffect, useState } from "react";

/**
 * A wait that counts down each second: the whole seconds left (0 before it
 * starts and once it's over), and start(seconds).
 */
export function useCountdown(): [number, (seconds: number) => void] {
  const [wait, setWait] = useState<{ until: number; now: number } | null>(null);
  const until = wait?.until;
  useEffect(() => {
    if (until === undefined) return;
    const tick = setInterval(() => {
      const now = Date.now();
      setWait((w) => w && { ...w, now });
      if (now >= until) clearInterval(tick);
    }, 1000);
    return () => clearInterval(tick);
  }, [until]);

  const left = wait ? Math.max(0, Math.ceil((wait.until - wait.now) / 1000)) : 0;
  const start = (seconds: number) => {
    const now = Date.now();
    setWait({ until: now + seconds * 1000, now });
  };
  return [left, start];
}

// "45 s", "1 min 5 s", "15 min".
export function formatWait(seconds: number): string {
  const min = Math.floor(seconds / 60);
  const sec = seconds % 60;
  if (min === 0) return `${sec} s`;
  return sec === 0 ? `${min} min` : `${min} min ${sec} s`;
}
