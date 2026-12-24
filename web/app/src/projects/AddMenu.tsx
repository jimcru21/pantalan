import { useEffect, useRef, useState } from "react";
import { ChevronDown, Container, Database, GitBranch, LayoutTemplate, Plus } from "lucide-react";
import { NewAppDialog } from "@/apps/NewAppDialog";
import { buttonClass } from "@/components/form";
import { NewDatabaseDialog } from "@/databases/NewDatabaseDialog";
import { CatalogDialog } from "@/projects/CatalogDialog";

const choices = [
  { key: "github", Icon: GitBranch, title: "GitHub repository" },
  { key: "image", Icon: Container, title: "Docker image" },
  { key: "database", Icon: Database, title: "Database" },
  { key: "templates", Icon: LayoutTemplate, title: "Templates" },
] as const;

type Choice = (typeof choices)[number]["key"];

/**
 * A Project's Add: each choice opens its own dialog. The menu closes on
 * a choice, on Escape or on a click outside; a dialog gives focus back to Add.
 */
export function AddMenu({ projectId }: { projectId: string }) {
  const [menu, setMenu] = useState(false);
  const [open, setOpen] = useState<Choice>();
  const root = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    if (!menu) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      setMenu(false);
      button.current?.focus();
    };
    const onPointer = (e: PointerEvent) => {
      if (!root.current?.contains(e.target as Node)) setMenu(false);
    };
    document.addEventListener("keydown", onKey);
    document.addEventListener("pointerdown", onPointer);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("pointerdown", onPointer);
    };
  }, [menu]);

  const close = () => {
    setOpen(undefined);
    button.current?.focus();
  };

  return (
    <div ref={root} className="relative">
      <button
        ref={button}
        type="button"
        aria-expanded={menu}
        className={buttonClass.primary}
        onClick={() => setMenu((m) => !m)}
      >
        <Plus aria-hidden className="size-4" />
        Add
        <ChevronDown aria-hidden className="size-4" />
      </button>
      {menu && (
        <ul
          aria-label="Add"
          className="absolute right-0 z-20 m-0 mt-1 grid w-56 list-none rounded-md border bg-card p-1 shadow-card"
        >
          {choices.map(({ key, Icon, title }) => (
            <li key={key}>
              <button
                type="button"
                className="flex w-full cursor-pointer items-center gap-2.5 rounded-sm px-2.5 py-2 text-left hover:bg-secondary focus-visible:bg-secondary focus-visible:outline-none"
                onClick={() => {
                  setMenu(false);
                  setOpen(key);
                }}
              >
                <Icon aria-hidden className="size-4 text-muted-foreground" />
                {title}
              </button>
            </li>
          ))}
        </ul>
      )}
      <NewAppDialog
        projectId={projectId}
        image={open === "image"}
        open={open === "github" || open === "image"}
        onClose={close}
      />
      <NewDatabaseDialog projectId={projectId} open={open === "database"} onClose={close} />
      <CatalogDialog projectId={projectId} open={open === "templates"} onClose={close} />
    </div>
  );
}
