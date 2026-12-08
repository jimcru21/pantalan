// PROTOTYPE (throwaway): the floating bar that flips ?variant= on a page.
// Lives on the prototype/projects-dashboard branch only; never ships.
import { useEffect } from "react";
import { useSearchParams } from "react-router";

export function PrototypeSwitcher({ variants }: { variants: { key: string; name: string }[] }) {
  const [params, setParams] = useSearchParams();
  const i = Math.max(
    0,
    variants.findIndex((v) => v.key === (params.get("variant") ?? variants[0]!.key)),
  );
  const go = (step: number) => {
    const next = variants[(i + step + variants.length) % variants.length]!;
    setParams(
      (p) => {
        p.set("variant", next.key);
        return p;
      },
      { replace: true },
    );
  };
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const t = e.target as HTMLElement;
      if (t.closest("input, textarea, select, [contenteditable]")) return;
      if (e.key === "ArrowLeft") go(-1);
      if (e.key === "ArrowRight") go(1);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  });
  if (!import.meta.env.DEV) return null;
  return (
    <div className="fixed bottom-4 left-1/2 z-50 flex -translate-x-1/2 items-center gap-3 rounded-full bg-black px-4 py-2 text-sm text-white shadow-lg">
      <button
        type="button"
        className="cursor-pointer px-1"
        onClick={() => go(-1)}
        aria-label="Previous variant"
      >
        ←
      </button>
      <span>
        PROTOTYPE {variants[i]!.key} ({variants[i]!.name})
      </span>
      <button
        type="button"
        className="cursor-pointer px-1"
        onClick={() => go(1)}
        aria-label="Next variant"
      >
        →
      </button>
    </div>
  );
}
