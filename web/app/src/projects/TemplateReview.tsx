import { Input } from "@ui-sdk/react/input";
import { ArrowLeft, ChevronDown } from "lucide-react";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { useNavigate } from "react-router";
import { useInternalNamePreview, useTemplateReview } from "@/api/catalog";
import { ApiError } from "@/api/client";
import {
  TemplateBooleanFalse,
  TemplateBooleanTrue,
  TemplateFieldAttempt,
  TemplateFieldExtraEnv,
  TemplateFieldIdentity,
  TemplateFieldInputs,
  TemplateFieldName,
  TemplateFieldNames,
  TemplateFieldNode,
  TemplateGroupAdvanced,
  TemplateInputAppNode,
  TemplateInputBoolean,
  TemplateInputEmail,
  TemplateInputHostname,
  TemplateInputInteger,
  TemplateInputPort,
  TemplateInputProject,
  TemplateInputSecret,
  type TemplateDomainOptions,
  type TemplateSetupRecovery,
} from "@/api/generated/domain";
import type { TemplateReview, TemplateReviewInput } from "@/api/generated/httpapi";
import {
  forgetTemplateAttempt,
  rememberTemplateAttempt,
  useConfirmTemplateSetup,
} from "@/api/template-setups";
import { ConfirmDNSReplacement } from "@/components/domain-options";
import { errorsFor, Field, focusFieldOf, FormAlert, inputClass } from "@/components/form";
import { HostnameField } from "@/components/hostname-field";
import { Loading, Spinner } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { templateSetupPage } from "@/projects/TemplateSetups";
import { cn } from "@/lib/utils";
import { authorityField, dnsField, TemplateDomainReview } from "@/projects/TemplateDomainReview";
import { TemplateExtraEnv, type ExtraEnvDraft } from "@/projects/TemplateExtraEnv";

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
      <h3 ref={focusHeading} tabIndex={-1} className="m-0 text-sm font-semibold">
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
        <TemplateReviewDraft review={review.data} onFreshReview={() => void review.refetch()} />
      ) : null}
    </section>
  );
}

type Choice = { label: string; value: string };
type DraftValues = Record<string, string>;

function initialDraft(review: TemplateReview): DraftValues {
  return Object.fromEntries(
    review.declaration.inputs
      .filter((input) => input.type !== TemplateInputProject)
      .map((input) => [
        input.name,
        input.type === TemplateInputAppNode && review.app_nodes.length === 1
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
    .replace(/\bUrl\b/i, "URL")
    .replace(/\bApp node\b/i, "App Node");
}

function DatabaseInternalName({ name }: { name: string }) {
  const preview = useInternalNamePreview(name);
  return (
    <p className="m-0 text-meta text-muted-foreground" aria-live="polite">
      Internal name:{" "}
      {preview.data?.internal_name ? (
        <code className="font-mono text-code">{preview.data.internal_name}</code>
      ) : preview.isFetching ? (
        "Checking…"
      ) : preview.isError ? (
        "Couldn’t preview"
      ) : (
        "Not set"
      )}
    </p>
  );
}

function TemplateReviewDraft({
  review,
  onFreshReview,
}: {
  review: TemplateReview;
  onFreshReview: () => void;
}) {
  const { identity, project, declaration } = review;
  const [values, setValues] = useState(() => initialDraft(review));
  const databases = declaration.databases ?? [];
  const nameFields = [
    ...declaration.apps
      .filter((app) => !app.displayName)
      .map(({ name }) => ({ name, kind: "App" })),
    ...databases.map(({ name }) => ({ name, kind: "Database" })),
  ];
  const [names, setNames] = useState<DraftValues>(() =>
    Object.fromEntries(nameFields.map(({ name }) => [name, name])),
  );
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [extraEnv, setExtraEnv] = useState(() => new Map<string, ExtraEnvDraft[]>());
  const [recovery, setRecovery] = useState<{ id: string; entries: TemplateSetupRecovery[] }>();
  const [pending, setPending] = useState(false);
  const [confirmError, setConfirmError] = useState<unknown>();
  const submission = useRef<AbortController>(null);
  const form = useRef<HTMLFormElement>(null);
  const [domainOptions, setDomainOptions] = useState<Record<string, TemplateDomainOptions>>({});
  const [dnsConflict, setDNSConflict] = useState<{
    input: string;
    hostname: string;
    message: string;
    token: string;
  }>();
  const confirm = useConfirmTemplateSetup(project.id);
  const navigate = useNavigate();
  const canConfirm = !review.setup_blocker;
  const stale =
    confirmError instanceof ApiError &&
    confirmError.status === 409 &&
    confirmError.field === TemplateFieldIdentity;
  const advancedId = useId();
  const appNodes = review.app_nodes.map(({ id, name }) => ({ label: name, value: id }));
  const inputs = declaration.inputs.filter((input) => input.type !== TemplateInputProject);
  const placementReady =
    appNodes.length > 0 &&
    inputs.every(
      ({ type, name }) =>
        type !== TemplateInputAppNode || appNodes.some(({ value }) => value === values[name]),
    );
  const singleApp =
    declaration.apps.length === 1 && databases.length === 0 ? declaration.apps[0] : undefined;
  const domains = declaration.apps.flatMap((app) =>
    (app.domains ?? []).map((domain) => ({ ...domain, app: app.name, node: app.node })),
  );
  const nameErrorField = (key: string) =>
    singleApp ? TemplateFieldName : TemplateFieldNames + key;
  const inputErrorField = (key: string) =>
    key === singleApp?.displayName
      ? TemplateFieldName
      : key === singleApp?.node
        ? TemplateFieldNode
        : TemplateFieldInputs + key;
  const { byField, other } = errorsFor(confirmError, [
    ...nameFields.map(({ name }) => nameErrorField(name)),
    ...inputs.map(({ name }) => inputErrorField(name)),
    ...declaration.apps.map(({ name }) => TemplateFieldExtraEnv + name),
    ...domains.flatMap(({ hostname }) => [authorityField(hostname), dnsField(hostname)]),
  ]);
  const advanced = inputs.filter(
    (input) =>
      input.group === TemplateGroupAdvanced && !domains.some((d) => d.hostname === input.name),
  );
  useEffect(() => () => submission.current?.abort(), []);
  useEffect(() => {
    if (confirmError && !dnsConflict) focusFieldOf(form.current, confirmError);
  }, [confirmError, dnsConflict]);
  const placement = (input: string) => {
    const label = inputLabel(input);
    const node = appNodes.find(({ value }) => value === values[input]);
    return `${label}: ${node?.label ?? "Not selected"}`;
  };
  const confirmSetup = async (options: Record<string, TemplateDomainOptions>) => {
    if (!canConfirm || !placementReady || stale || submission.current) return;
    const attempt = rememberTemplateAttempt(project.id, identity.slug);
    const controller = new AbortController();
    submission.current = controller;
    setPending(true);
    setConfirmError(undefined);
    try {
      const result = await confirm(
        attempt,
        {
          identity,
          inputs: values,
          names,
          domain_options: Object.keys(options).length ? options : undefined,
          extra_env: extraEnv.size
            ? Object.fromEntries(
                Array.from(extraEnv, ([app, rows]) => [
                  app,
                  rows.map(({ name, value }) => ({ name, value })),
                ]),
              )
            : undefined,
        },
        controller.signal,
      );
      if (controller.signal.aborted) return;
      if (result.recovery?.length) {
        setValues({});
        setExtraEnv(new Map());
        setRecovery({ id: result.setup.id, entries: result.recovery });
      } else {
        void navigate(templateSetupPage(project.id, result.setup.id));
      }
    } catch (error) {
      if (controller.signal.aborted) return;
      setConfirmError(error);
      if (error instanceof ApiError) {
        if (error.status === 409 && error.field === TemplateFieldAttempt) {
          void navigate(templateSetupPage(project.id, attempt));
          return;
        }
        if (error.status === 400 || error.status === 409) {
          forgetTemplateAttempt(project.id, identity.slug, attempt);
        }
        if (advanced.some(({ name }) => error.field === inputErrorField(name)))
          setAdvancedOpen(true);
        const conflict =
          error.status === 409 &&
          domains.find(({ hostname }) => error.field === dnsField(hostname));
        if (conflict && error.dnsConflictToken) {
          setDNSConflict({
            input: conflict.hostname,
            hostname: values[conflict.hostname] ?? "",
            message: error.message,
            token: error.dnsConflictToken,
          });
        }
      }
    } finally {
      submission.current = null;
      if (!controller.signal.aborted) setPending(false);
    }
  };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    void confirmSetup(domainOptions);
  };
  const field = (input: TemplateReviewInput) => {
    const errorField = inputErrorField(input.name);
    const error = byField[errorField];
    const domain = domains.find(({ hostname }) => hostname === input.name);
    return (
      <div key={input.name} className="grid min-w-0 gap-3">
        <ReviewInput
          input={input}
          isDomain={!!domain}
          name={errorField}
          value={values[input.name] ?? ""}
          required={input.required || !!(input.requiredWith && values[input.requiredWith])}
          disabled={pending}
          error={error}
          appNodes={appNodes}
          onChange={(value) => {
            if (!stale && (error || domain || input.type === TemplateInputAppNode))
              setConfirmError(undefined);
            if (domain || input.type === TemplateInputAppNode) {
              setDNSConflict(undefined);
              setDomainOptions((previous) => {
                const next = { ...previous };
                if (domain) delete next[input.name];
                else {
                  for (const { node, hostname } of domains) {
                    const option = next[hostname];
                    if (node === input.name && option?.replace_dns_record === true) {
                      next[hostname] = { certificate_authority: option.certificate_authority };
                    }
                  }
                }
                return next;
              });
            }
            setValues((draft) => ({ ...draft, [input.name]: value }));
          }}
        />
        {canConfirm && domain && (
          <TemplateDomainReview
            declaration={domain}
            label={singleApp ? domain.name : `${domain.app} · ${domain.name}`}
            hostname={values[input.name] ?? ""}
            options={domainOptions[input.name]}
            error={confirmError}
            disabled={pending}
            onChange={(option) => {
              if (!stale) setConfirmError(undefined);
              setDomainOptions((previous) => ({ ...previous, [input.name]: option }));
            }}
          />
        )}
      </div>
    );
  };

  if (recovery) {
    return (
      <section className="grid gap-3">
        <h4 ref={focusHeading} tabIndex={-1} className="m-0 text-sm font-semibold">
          Save your recovery values now
        </h4>
        <p className="m-0 text-meta">
          These values won't be shown again. If you lose one, replace it in the App’s Env vars and
          deploy again.
        </p>
        <div className="grid gap-3" data-agent-hidden>
          {recovery.entries.map(({ app, name, value }) => (
            <Field key={`${app}:${name}`} label={`${name} for ${app}`}>
              {(control) => (
                <Input
                  {...control}
                  className={cn(inputClass, "font-mono text-code")}
                  value={value}
                  readOnly
                  autoComplete="off"
                  spellCheck={false}
                  onFocus={(event) => event.currentTarget.select()}
                />
              )}
            </Field>
          ))}
        </div>
        <Button
          className="justify-self-start"
          data-agent-confirm="Closes the one-time recovery values."
          onClick={() => {
            setRecovery(undefined);
            void navigate(templateSetupPage(project.id, recovery.id));
          }}
        >
          Continue to Setup
        </Button>
      </section>
    );
  }

  return (
    <form ref={form} className="grid gap-5" onSubmit={submit}>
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
          {!canConfirm
            ? "Review only. No resources are created."
            : databases.length > 0
              ? "Setup creates these resources and waits for every Database to run before queuing any App’s first Deployment. Setup continues if you leave."
              : "Confirm to create the resources below and queue each App’s first Deployment. Setup continues if you leave."}
        </p>
      </div>
      <section className="grid gap-2 rounded-md border p-3">
        <h4 className="m-0 text-sm font-semibold">Proposed resources</h4>
        <ul className="m-0 grid list-none gap-2 p-0">
          {declaration.apps.map((app) => (
            <li key={app.name} className="grid gap-1">
              <div>
                App:{" "}
                <strong>
                  {(app.displayName ? values[app.displayName] : names[app.name]) || app.name}
                </strong>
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
          {databases.map((database) => (
            <li key={database.name} className="grid gap-1">
              <div>
                Database: <strong>{names[database.name] || database.name}</strong> ·{" "}
                {database.engine} {database.version}
              </div>
              <p className="m-0 text-meta text-muted-foreground">{placement(database.node)}</p>
              <DatabaseInternalName name={names[database.name] ?? database.name} />
              {database.username && (
                <p className="m-0 text-meta text-muted-foreground">
                  User <code className="font-mono text-code">{database.username}</code> · Database{" "}
                  <code className="font-mono text-code">{database.databaseName}</code>
                </p>
              )}
              {database.persistence !== undefined && (
                <p className="m-0 text-meta text-muted-foreground">
                  Persistence {database.persistence ? "on" : "off"}
                </p>
              )}
            </li>
          ))}
        </ul>
      </section>
      <section className="grid gap-3">
        <h4 className="m-0 text-sm font-semibold">Template inputs</h4>
        {canConfirm && databases.length > 0 && (
          <p className="m-0 text-meta text-muted-foreground">
            Use the Database’s Internal name shown above in any connection URL you enter. If you
            change its name, update the URL too.
          </p>
        )}
        {!appNodes.length && (
          <FormAlert>
            No App Nodes can be reached. Connect a ready App Node before setting up this Template.
          </FormAlert>
        )}
        <div className="grid gap-3 sm:grid-cols-2">
          {canConfirm &&
            nameFields.map(({ name: key, kind }) => {
              const field = nameErrorField(key);
              const error = byField[field];
              return (
                <Field
                  key={key}
                  label={singleApp ? "App name" : `${kind} name for ${key}`}
                  error={error}
                >
                  {(control) => (
                    <Input
                      {...control}
                      name={field}
                      className={inputClass}
                      value={names[key] ?? ""}
                      disabled={pending}
                      onValueChange={(value) => {
                        if (error) setConfirmError(undefined);
                        setNames((draft) => ({ ...draft, [key]: value }));
                      }}
                      required
                      autoComplete="off"
                    />
                  )}
                </Field>
              );
            })}
          {inputs.filter((input) => !advanced.includes(input)).map(field)}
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
            {!advancedOpen && advanced.some(({ name, required }) => required && !values[name]) && (
              <p className="m-0 text-meta text-muted-foreground">
                Some advanced inputs are required.
              </p>
            )}
            <fieldset id={advancedId} hidden={!advancedOpen} disabled={!advancedOpen}>
              <div className="grid gap-3 sm:grid-cols-2">{advanced.map(field)}</div>
            </fieldset>
          </>
        )}
      </section>
      {canConfirm && (
        <section className="grid gap-3">
          <h4 className="m-0 text-sm font-semibold">Extra Env vars and secrets</h4>
          <p className="m-0 text-meta text-muted-foreground">
            Add values each App needs. Change declared settings through the Template inputs above.
          </p>
          {declaration.apps.map(({ name, displayName }) => {
            const field = TemplateFieldExtraEnv + name;
            return (
              <TemplateExtraEnv
                key={name}
                app={(displayName ? values[displayName] : names[name]) || name}
                field={field}
                rows={extraEnv.get(name) ?? []}
                error={byField[field]}
                disabled={pending}
                onChange={(rows) => {
                  if (!stale && byField[field]) setConfirmError(undefined);
                  setExtraEnv((draft) => new Map(draft).set(name, rows));
                }}
              />
            );
          })}
        </section>
      )}
      {review.setup_blocker ? (
        <p className="m-0 rounded-md border p-3 text-meta text-muted-foreground">
          {review.setup_blocker}
        </p>
      ) : (
        <div className="grid justify-items-start gap-3 border-t pt-4">
          {other && <FormAlert>{other}</FormAlert>}
          {confirmError !== undefined &&
            (!(confirmError instanceof ApiError) || confirmError.status >= 500) && (
              <p className="m-0 text-meta text-muted-foreground">
                The result may be unknown. Confirm again to reopen the same attempt, or check the
                Project’s Template Setups.
              </p>
            )}
          {stale ? (
            <Button type="button" onClick={onFreshReview}>
              Review current Template
            </Button>
          ) : (
            <Button
              type="submit"
              disabled={!placementReady || pending}
              data-agent-confirm={
                databases.length > 0
                  ? "Creates the reviewed resources and queues first Deployments once the Databases are running."
                  : "Creates the reviewed resources and queues each App’s first Deployment."
              }
            >
              {pending && <Spinner />}
              {pending ? "Confirming…" : "Confirm Setup"}
            </Button>
          )}
        </div>
      )}
      <ConfirmDNSReplacement
        conflict={dnsConflict}
        onClose={() => setDNSConflict(undefined)}
        onAnswer={(replace) => {
          if (!dnsConflict) return;
          const { input, token } = dnsConflict;
          const options = {
            ...domainOptions,
            [input]: {
              ...domainOptions[input],
              replace_dns_record: replace,
              dns_conflict_token: replace ? token : undefined,
            },
          };
          setDomainOptions(options);
          void confirmSetup(options);
        }}
      />
    </form>
  );
}

function ReviewInput({
  input,
  isDomain,
  name,
  value,
  required,
  disabled,
  error,
  appNodes,
  onChange,
}: {
  input: TemplateReviewInput;
  isDomain: boolean;
  name: string;
  value: string;
  required: boolean;
  disabled: boolean;
  error?: string;
  appNodes: Choice[];
  onChange: (value: string) => void;
}) {
  const { type, requiredWith } = input;
  const placeholder = type === TemplateInputAppNode ? "Choose an App Node" : "Choose an option";
  const items =
    type === TemplateInputAppNode
      ? appNodes
      : type === TemplateInputBoolean
        ? [
            { label: "Yes", value: TemplateBooleanTrue },
            { label: "No", value: TemplateBooleanFalse },
          ]
        : input.choices?.map((choice) => ({ label: choice, value: choice }));
  const hint = requiredWith
    ? `Required when ${inputLabel(requiredWith)} is set.`
    : required
      ? "Required"
      : undefined;
  const label = inputLabel(input.name);
  if (isDomain) {
    return (
      <HostnameField
        name={name}
        label={label}
        zoneLabel={`${label}: Cloudflare zone`}
        inputClassName="text-code"
        hostname={value}
        required={required}
        disabled={disabled}
        error={error}
        hint={hint}
        onChange={onChange}
      />
    );
  }
  return (
    <Field label={label} hint={hint} error={error}>
      {(control) =>
        items ? (
          <Select
            name={name}
            items={items}
            placeholder={items.length ? placeholder : "No eligible App Nodes"}
            value={value || null}
            onValueChange={(selected) => onChange(selected ?? "")}
            required={required}
            disabled={disabled || !items.length}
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
            className={cn(
              inputClass,
              (type === TemplateInputHostname || type === TemplateInputPort) &&
                "font-mono text-code",
            )}
            disabled={disabled}
            type={
              type === TemplateInputSecret
                ? "password"
                : type === TemplateInputEmail
                  ? "email"
                  : type === TemplateInputInteger || type === TemplateInputPort
                    ? "number"
                    : "text"
            }
            autoComplete={type === TemplateInputSecret ? "new-password" : "off"}
            spellCheck={
              type === TemplateInputHostname || type === TemplateInputSecret ? false : undefined
            }
            min={type === TemplateInputPort ? 1 : undefined}
            max={type === TemplateInputPort ? 65535 : undefined}
            required={required}
            value={value}
            onValueChange={onChange}
          />
        )
      }
    </Field>
  );
}
