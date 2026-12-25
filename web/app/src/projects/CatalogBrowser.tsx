import { ArrowLeft } from "lucide-react";
import { useState } from "react";
import Markdown, { type Components } from "react-markdown";
import type { Catalog } from "@/api/generated/httpapi";
import { Button } from "@/components/ui/button";
import { TemplateReviewPanel } from "@/projects/TemplateReview";

function outboundUrl(value: string) {
  if (!/^https?:\/\//i.test(value)) return;
  const url = URL.parse(value);
  if (url && !url.username && !url.password && url.origin !== window.location.origin) {
    return url.href;
  }
}

const guideComponents: Components = {
  a: ({ href, children }) =>
    href ? (
      <a href={href} target="_blank" rel="noopener noreferrer" className="text-primary underline">
        {children}
      </a>
    ) : (
      <>{children}</>
    ),
};

function focus(element: HTMLElement | null) {
  element?.focus();
}

export function CatalogBrowser({
  projectId,
  templates,
}: {
  projectId: string;
  templates: Catalog["templates"];
}) {
  const [selection, setSelection] = useState<{
    slug: string;
    name: string;
    action: "guide" | "review";
    viewing: boolean;
  }>();
  const guide =
    selection?.viewing && selection.action === "guide"
      ? templates.find(({ slug }) => slug === selection.slug)
      : undefined;
  const reviewing = selection?.viewing && selection.action === "review";

  if (reviewing) {
    return (
      <TemplateReviewPanel
        projectId={projectId}
        slug={selection.slug}
        name={selection.name}
        onBack={() => setSelection({ ...selection, viewing: false })}
      />
    );
  }

  if (guide) {
    return (
      <section className="grid justify-items-start gap-3">
        <h3 ref={focus} tabIndex={-1} className="m-0 text-sm font-semibold">
          {guide.name} guide
        </h3>
        <Button
          variant="small"
          onClick={() =>
            setSelection({ slug: guide.slug, name: guide.name, action: "guide", viewing: false })
          }
        >
          <ArrowLeft data-icon="inline-start" aria-hidden="true" />
          Back to Templates
        </Button>
        <div className="min-w-0 max-w-[70ch] [&_blockquote]:border-s-2 [&_blockquote]:ps-3 [&_code]:font-mono [&_code]:text-code [&_:is(h1,h2,h3,h4,h5,h6)]:mt-4 [&_:is(h1,h2,h3,h4,h5,h6)]:mb-1 [&_:is(h1,h2,h3,h4,h5,h6)]:text-sm [&_:is(h1,h2,h3,h4,h5,h6)]:font-semibold [&_ol]:list-decimal [&_p]:my-2 [&_pre]:my-2 [&_pre]:overflow-x-auto [&_pre]:rounded-sm [&_pre]:bg-muted [&_pre]:p-3 [&_pre]:wrap-normal [&_ul]:list-disc [&_:is(ol,ul)]:ps-5">
          <Markdown
            skipHtml
            disallowedElements={["img"]}
            urlTransform={outboundUrl}
            components={guideComponents}
          >
            {guide.guide_markdown}
          </Markdown>
        </div>
      </section>
    );
  }

  const restoreToList = selection && !templates.some(({ slug }) => slug === selection.slug);
  if (templates.length === 0) {
    return (
      <p
        ref={restoreToList ? focus : undefined}
        tabIndex={-1}
        className="m-0 text-muted-foreground"
      >
        The Catalog has no Templates yet.
      </p>
    );
  }

  return (
    <ul
      ref={restoreToList ? focus : undefined}
      tabIndex={-1}
      aria-label="Catalog"
      className="m-0 list-none divide-y p-0"
    >
      {templates.map((template) => (
        <li key={template.slug} className="flex items-start gap-3 py-3 first:pt-0">
          {/* SVG in image mode cannot run scripts or load external resources. */}
          {template.icon_svg && (
            <img
              className="size-9 shrink-0 object-contain"
              alt=""
              src={`data:image/svg+xml,${encodeURIComponent(template.icon_svg)}`}
            />
          )}
          <div className="grid min-w-0 justify-items-start gap-1">
            <h3 className="m-0 text-sm font-semibold">{template.name}</h3>
            <p className="m-0 text-meta text-muted-foreground">{template.category}</p>
            <p className="m-0">{template.description}</p>
            <div className="flex flex-wrap gap-2">
              <Button
                ref={
                  template.slug === selection?.slug && selection.action === "guide"
                    ? focus
                    : undefined
                }
                variant="small"
                aria-label={`Read guide for ${template.name}`}
                onClick={() =>
                  setSelection({
                    slug: template.slug,
                    name: template.name,
                    action: "guide",
                    viewing: true,
                  })
                }
              >
                Read guide
              </Button>
              <Button
                ref={
                  template.slug === selection?.slug && selection.action === "review"
                    ? focus
                    : undefined
                }
                aria-label={`Deploy ${template.name}`}
                onClick={() =>
                  setSelection({
                    slug: template.slug,
                    name: template.name,
                    action: "review",
                    viewing: true,
                  })
                }
              >
                Deploy
              </Button>
            </div>
          </div>
        </li>
      ))}
    </ul>
  );
}
