import { useEffect, useId, useRef, useState } from "react";
import { inputClass, type FieldControl } from "@/components/form";
import { cn } from "@/lib/utils";

/**
 * A searchable, pick-only combobox: typing filters the options, and leaving
 * it shows the picked value again. The list is a popover anchored to the input, not a native
 * <datalist>, whose popup the browser misplaces over a modal <dialog> and
 * can't style; in the top layer, no scrolling Panel or dialog clips it.
 */
export function Pick({
  control,
  name,
  value,
  options,
  onPick,
  listLabel,
  className,
  disabled,
  pickOnExactMatch = true,
}: {
  control: FieldControl;
  name: string;
  value: string;
  options: string[];
  onPick: (option: string) => void;
  /** The accessible name of its list of options, such as "Branches". */
  listLabel: string;
  className?: string;
  disabled?: boolean;
  pickOnExactMatch?: boolean;
}) {
  const listId = useId();
  const list = useRef<HTMLUListElement>(null);
  const [query, setQuery] = useState(value);
  const [shown, setShown] = useState(value);
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(-1);
  const listed = open && !disabled && options.length > 0;
  // Optional: jsdom has no Popover API.
  useEffect(() => {
    list.current?.togglePopover?.(listed);
  }, [listed]);
  // A dashed ident per Pick, so each list anchors to its own input.
  const anchor = `--pick${listId.replace(/[^\w-]/g, "")}`;
  if (value !== shown) {
    // A new pick (or a new repo's default branch) replaces what was typed.
    setShown(value);
    setQuery(value);
  }
  // Untouched, it offers every option; typed into, the ones containing it.
  const typed = query === value ? "" : query.trim().toLowerCase();
  const matches = options.filter((o) => o.toLowerCase().includes(typed));

  const choose = (o: string) => {
    setQuery(o);
    setOpen(false);
    setActive(-1);
    onPick(o);
  };
  const move = (by: number) => {
    const next = matches.length ? (active + by + matches.length) % matches.length : -1;
    setOpen(true);
    setActive(next);
    list.current?.children[next]?.scrollIntoView?.({ block: "nearest" });
  };

  return (
    <div className="relative">
      <input
        {...control}
        name={name}
        disabled={disabled}
        role="combobox"
        aria-autocomplete="list"
        aria-expanded={listed}
        aria-controls={listId}
        aria-activedescendant={listed && active >= 0 ? `${listId}-${active}` : undefined}
        className={cn(inputClass, className)}
        style={{ anchorName: anchor }}
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
        value={query}
        onFocus={() => setOpen(true)}
        onClick={() => setOpen(true)}
        onChange={(e) => {
          setQuery(e.target.value);
          setOpen(true);
          setActive(-1);
          if (pickOnExactMatch) {
            const text = e.target.value.trim().toLowerCase();
            const hit = options.find((o) => o.toLowerCase() === text);
            if (hit !== undefined) onPick(hit);
          }
        }}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown") move(1);
          else if (e.key === "ArrowUp") move(-1);
          else if (e.key === "Enter" && open) {
            const option =
              matches[active] ??
              (!pickOnExactMatch && typed
                ? matches.find((o) => o.toLowerCase() === typed)
                : undefined);
            if (option !== undefined) choose(option);
          } else if (e.key === "Escape" && open) setOpen(false);
          else return;
          // Keeps Enter from submitting the form and Escape from closing the dialog.
          e.preventDefault();
        }}
        onBlur={() => {
          setOpen(false);
          setActive(-1);
          setQuery(value);
        }}
      />
      <ul
        ref={list}
        id={listId}
        role="listbox"
        aria-label={listLabel}
        popover="manual"
        hidden={!listed}
        style={{ positionAnchor: anchor }}
        className="inset-auto top-[anchor(bottom)] left-[anchor(left)] m-0 mt-1 max-h-64 w-[anchor-size(width)] overflow-y-auto rounded-sm border bg-popover p-1 text-popover-foreground shadow-dialog [position-try-fallbacks:flip-block]"
      >
        {matches.map((o, i) => (
          <li
            key={o}
            id={`${listId}-${i}`}
            role="option"
            aria-selected={o === value}
            // Keeps focus in the input, so its blur doesn't close the list first.
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => choose(o)}
            onMouseMove={() => setActive(i)}
            className={cn(
              "cursor-pointer truncate rounded-sm px-2.5 py-1.5",
              i === active && "bg-accent text-accent-foreground",
              o === value && "font-semibold",
            )}
          >
            {o}
          </li>
        ))}
        {matches.length === 0 && (
          <li className="px-2.5 py-1.5 text-meta text-muted-foreground">
            No match for “{query.trim()}”
          </li>
        )}
      </ul>
    </div>
  );
}
