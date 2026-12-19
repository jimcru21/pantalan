/**
 * The shape of a status badge: the glossary word after a dot, both in the
 * status's colour. The dot is filled for a settled status and a ring for
 * an idle one (`idle`), so the shape still tells them apart without colour.
 * A badge with a spinner hides its dot (`spinning`).
 */
export const pillClass =
  "inline-flex items-center gap-1.5 text-meta font-medium whitespace-nowrap before:size-2 before:flex-none before:rounded-full before:border-[1.5px] before:border-current before:bg-current";

/** An idle status's colours: grey, with a ring for a dot. */
export const idle = "text-muted-foreground before:bg-transparent";
/** Hides the dot of a badge showing a spinner instead. */
export const spinning = "before:hidden";

/** The shape of the larger badge in a page's header. */
export const largePill = "h-6.5 rounded-full px-2.5";
