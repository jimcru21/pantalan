import { clsx, type ClassValue } from "clsx";
import { extendTailwindMerge } from "tailwind-merge";

// Knows index.css's own font sizes, so text-meta replaces text-2xs instead
// of being taken for a colour and dropping text-muted-foreground.
const twMerge = extendTailwindMerge({ extend: { theme: { text: ["2xs", "meta", "code"] } } });

/** Joins class names, letting later Tailwind classes override earlier ones (shadcn/ui). */
export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}
