import { Input } from "@ui-sdk/react/input";
import { ArrowLeft, ChevronDown } from "lucide-react";
import { useId, useState } from "react";
import { useTemplateReview } from "@/api/catalog";
import { ApiError } from "@/api/client";
import type { TemplateReview, TemplateReviewInput } from "@/api/generated/httpapi";
import { Field, FormAlert, inputClass } from "@/components/form";
import { Loading } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";

function focusHeading(heading: HTMLHeadingElement | null) {
  heading?.focus();
}

export function TemplateReviewPanel({
  projectId,
  slug,
  name,
  onBack,
}: {
  projectId: string;
  slug: string;
  name: string;
  onBack: () => void;
}) {
  const review = useTemplateReview(projectId, slug);
  return (
    <section className="grid gap-4">
      <h3 ref={focusHeading} tabIndex={-1} className="m-0 text-base font-semibold">
        Review {review.data?.declaration.name ?? name}
      </h3>
      <Button variant="small" className="justify-self-start" onClick={onBack}>
        <ArrowLeft data-icon="inline-start" aria-hidden="true" />
        Back to Templates
      </Button>
      {review.isPending || review.isFetching ? (
        <Loading what="the Template review" />
      ) : review.isError ? (
        <FormAlert>
          {review.error instanceof ApiError && review.error.status === 404
            ? "The Project or Template is no longer available. Go back to choose a Template from the current Catalog."
            : "Couldn't read this Template. Go back and try again."}
        </FormAlert>
      ) : review.data ? (
        <TemplateReviewDraft review={review.data} />
      ) : null}
    </section>
  );
}

type Choice = { label: string; value: string };
type DraftValues = Record<string, string>;

function initialDraft(review: TemplateReview): DraftValues {
  return Object.fromEntries(
    review.declaration.inputs
      .filter((input) => input.type !== "project")
      .map((input) => [
        input.name,
        input.type === "app-node" && review.app_nodes.length === 1
          ? (review.app_nodes[0]?.id ?? "")
          : String(input.default ?? ""),
      ]),
  );
}

function inputLabel(name: string) {
  return name
    .replaceAll("-", " ")
    .replace(/^[a-z]/, (letter) => letter.toUpperCase())
    .replace(/\bSmtp\b/i, "SMTP")
    .replace(/\bApp node\b/i, "App Node");
}

function TemplateReviewDraft({ review }: { review: TemplateReview }) {
  const { identity, project, declaration } = review;
  const [values, setValues] = useState(() => initialDraft(review));
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const advancedId = useId();
  const appNodes = review.app_nodes.map(({ id, name }) => ({ label: name, value: id }));
  const inputs = declaration.inputs.filter((input) => input.type !== "project");
  const advanced = inputs.filter((input) => input.group === "advanced");
  const placement = (input: string) => {
    const label = inputLabel(input);
    const node = appNodes.find(({ value }) => value === values[input]);
    return node ? `${label}: ${node.label}` : label;
  };
  const field = (input: TemplateReviewInput) => (
    <ReviewInput
      key={input.name}
      input={input}
      value={values[input.name] ?? ""}
      required={input.required || !!(input.requiredWith && values[input.requiredWith])}
      appNodes={appNodes}
      onChange={(value) => setValues((draft) => ({ ...draft, [input.name]: value }))}
    />
  );

  return (
    <div className="grid gap-5">
      <div className="grid gap-1">
        <p className="m-0">
          Project: <strong>{project.name}</strong>
        </p>
        <p className="m-0 text-meta text-muted-foreground">
          Catalog <code className="font-mono text-code">{identity.repository}</code> ·{" "}
          <code className="font-mono text-code">{identity.tag}</code> ·{" "}
          <span>Revision {identity.revision}</span>
        </p>
        <p className="m-0 text-meta text-muted-foreground">
          SHA-256 <code className="font-mono text-code">{identity.sha256}</code>
        </p>
        <p className="m-0 text-meta text-muted-foreground">
          Review only. No resources are created.
        </p>
      </div>
      <section className="grid gap-2 rounded-md border p-3">
        <h4 className="m-0 text-sm font-semibold">Proposed resources</h4>
        <ul className="m-0 grid list-none gap-2 p-0">
          {declaration.apps.map((app) => (
            <li key={app.name} className="grid gap-1">
              <div>
                App: <strong>{(app.displayName && values[app.displayName]) || app.name}</strong>
              </div>
              <code className="font-mono text-code text-muted-foreground">{app.image}</code>
              <p className="m-0 text-meta text-muted-foreground">{placement(app.node)}</p>
              {app.volumes?.length || app.domains?.length ? (
                <ul className="m-0 grid list-disc gap-1 ps-5 text-meta">
                  {app.volumes?.map(({ name, mountPath }) => (
                    <li key={`volume:${name}`}>
                      Volume: {name} · <code className="font-mono text-code">{mountPath}</code>
                    </li>
                  ))}
                  {app.domains?.map(({ name, scheme, hostname }) => (
                    <li key={`domain:${name}`}>
                      Domain: {name} ·{" "}
                      {values[hostname] ? (
                        <code className="font-mono text-code">
                          {scheme}://{values[hostname]}
                        </code>
                      ) : (
                        <span className="text-muted-foreground">
                          {scheme.toUpperCase()} · Set {inputLabel(hostname)}
                        </span>
                      )}
                    </li>
                  ))}
                </ul>
              ) : null}
            </li>
          ))}
          {declaration.databases?.map((database) => (
            <li key={database.name}>
              Database: <strong>{database.name}</strong> · {database.engine} {database.version}
              <p className="m-0 text-meta text-muted-foreground">{placement(database.node)}</p>
            </li>
          ))}
        </ul>
      </section>
      <section className="grid gap-3">
        <h4 className="m-0 text-sm font-semibold">Template inputs</h4>
        {!appNodes.length && (
          <FormAlert>
            No App Nodes can be reached. Connect a ready App Node before setting up this Template.
          </FormAlert>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          {inputs.filter((input) => input.group !== "advanced").map(field)}
        </div>
        {advanced.length > 0 && (
          <>
            <Button
              variant="secondary"
              className="group justify-self-start"
              aria-expanded={advancedOpen}
              aria-controls={advancedId}
              onClick={() => setAdvancedOpen((open) => !open)}
            >
              <ChevronDown
                className="group-aria-expanded:rotate-180"
                data-icon="inline-start"
                aria-hidden="true"
              />
              Advanced inputs
            </Button>
            <div id={advancedId} hidden={!advancedOpen}>
              <div className="grid gap-3 sm:grid-cols-2">{advanced.map(field)}</div>
            </div>
          </>
        )}
      </section>
    </div>
  );
}

function ReviewInput({
  input,
  value,
  required,
  appNodes,
  onChange,
}: {
  input: TemplateReviewInput;
  value: string;
  required: boolean;
  appNodes: Choice[];
  onChange: (value: string) => void;
}) {
  const { name, type, requiredWith } = input;
  const placeholder = type === "app-node" ? "Choose an App Node" : "Choose an option";
  const items =
    type === "app-node"
      ? appNodes
      : type === "boolean"
        ? [
            { label: "Yes", value: "true" },
            { label: "No", value: "false" },
          ]
        : input.choices?.map((choice) => ({ label: choice, value: choice }));
  const hint = requiredWith
    ? `Required when ${inputLabel(requiredWith)} is set.`
    : required
      ? "Required"
      : undefined;
  return (
    <Field label={inputLabel(name)} hint={hint}>
      {(control) =>
        items ? (
          <Select
            name={name}
            items={items}
            placeholder={items.length ? placeholder : "No eligible App Nodes"}
            value={value || null}
            onValueChange={(selected) => onChange(selected ?? "")}
            required={required}
            disabled={!items.length}
          >
            <SelectTrigger
              {...control}
              aria-required={required}
              className="min-h-10 w-full min-w-0"
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectGroup>
                {!input.required && <SelectItem value="">Not set</SelectItem>}
                {items.map(({ value, label }) => (
                  <SelectItem key={value} value={value}>
                    {label}
                  </SelectItem>
                ))}
              </SelectGroup>
            </SelectContent>
          </Select>
        ) : (
          <Input
            {...control}
            name={name}
            className={inputClass}
            type={
              type === "secret"
                ? "password"
                : type === "email"
                  ? "email"
                  : type === "integer" || type === "port"
                    ? "number"
                    : "text"
            }
            autoComplete={type === "secret" ? "new-password" : "off"}
            spellCheck={type === "hostname" || type === "secret" ? false : undefined}
            min={type === "port" ? 1 : undefined}
            max={type === "port" ? 65535 : undefined}
            required={required}
            value={value}
            onValueChange={onChange}
          />
        )
      }
    </Field>
  );
}
