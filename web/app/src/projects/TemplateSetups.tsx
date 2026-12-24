import { useEffect, useRef, useState } from "react";
import { Link, useNavigate } from "react-router";
import {
  type TemplateSetup,
  type TemplateSetupStatus,
  TemplateSetupAbandoned,
  TemplateSetupBlocked,
  TemplateSetupComplete,
  TemplateSetupPending,
} from "@/api/generated/domain";
import { pendingTemplateAttempts, useTemplateSetups } from "@/api/template-setups";
import { ReadError } from "@/components/read-error";
import { Spinner } from "@/components/spinner";
import { idle, largePill, pillClass, spinning } from "@/components/status-pill";
import { cn } from "@/lib/utils";

const looks = {
  [TemplateSetupPending]: { label: "In progress", tone: "text-progress", fill: "bg-progress-soft" },
  [TemplateSetupBlocked]: {
    label: "Blocked",
    tone: "text-destructive",
    fill: "bg-destructive-soft",
  },
  [TemplateSetupComplete]: { label: "Deployment queued", tone: "text-ok", fill: "bg-ok-soft" },
  [TemplateSetupAbandoned]: { label: "Abandoned", tone: idle, fill: "bg-secondary" },
} satisfies Record<TemplateSetupStatus, { label: string; tone: string; fill: string }>;

export function templateSetupPage(project: string, id: string) {
  return `/projects/${encodeURIComponent(project)}/template-setups/${encodeURIComponent(id)}`;
}

export function templateSetupLabel(setup: TemplateSetup) {
  return setup.apps.length === 1
    ? (setup.apps[0]?.name ?? setup.template_name)
    : setup.template_name;
}

export function TemplateSetupBadge({ setup, large }: { setup: TemplateSetup; large?: boolean }) {
  const { status } = setup;
  const { label, tone, fill } = looks[status] ?? {
    label: status,
    tone: idle,
    fill: "bg-secondary",
  };
  const pending = status === TemplateSetupPending;
  return (
    <span className={cn(pillClass, tone, large && [largePill, fill], pending && spinning)}>
      {pending && <Spinner className="size-3" />}
      {status === TemplateSetupComplete && setup.apps.length > 1 ? "Deployments queued" : label}
    </span>
  );
}

export function TemplateSetups({ projectId }: { projectId: string }) {
  const setups = useTemplateSetups(projectId);
  const navigate = useNavigate();
  const [unresolved] = useState(() => pendingTemplateAttempts(projectId));
  const checked = useRef(false);
  useEffect(() => {
    // Look up old attempts once, not as the current review submits new ones.
    if (!unresolved.size || checked.current || !setups.isFetchedAfterMount || !setups.data) return;
    checked.current = true;
    const recovered = setups.data.find(({ id }) => unresolved.has(id));
    if (recovered) void navigate(templateSetupPage(projectId, recovered.id), { replace: true });
  }, [navigate, projectId, setups.data, setups.isFetchedAfterMount, unresolved]);
  return (
    <>
      <ReadError query={setups} what="the Template Setups" />
      {!!setups.data?.length && (
        <section aria-labelledby="template-setups" className="grid gap-2">
          <h2 id="template-setups" className="m-0 text-sm font-semibold">
            Template Setups
          </h2>
          <ul className="m-0 list-none divide-y rounded-md border bg-card p-0">
            {setups.data.map((setup) => (
              <li
                key={setup.id}
                className="flex flex-wrap items-center justify-between gap-2 px-4 py-3"
              >
                <div className="min-w-0 wrap-anywhere">
                  <Link
                    to={templateSetupPage(projectId, setup.id)}
                    className="font-semibold text-primary underline"
                  >
                    {templateSetupLabel(setup)}
                  </Link>
                  <p className="m-0 text-meta text-muted-foreground">
                    {setup.apps.length === 1 ? setup.template_name : `${setup.apps.length} Apps`} ·
                    Revision {setup.identity.revision}
                  </p>
                </div>
                <TemplateSetupBadge setup={setup} />
              </li>
            ))}
          </ul>
        </section>
      )}
    </>
  );
}
