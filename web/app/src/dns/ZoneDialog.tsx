// A Zone of the Cloudflare Connection: a row that opens it in a modal,
// where its DNS records are read from Cloudflare (ADR 0016) and changed.
// The modal holds one view at a time: the records, a record's form, or
// a delete's confirmation; Escape from the last two goes back to the
// records rather than closing, so nothing typed is lost.
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { Link } from "react-router";
import { ApiError } from "@/api/client";
import { DNSRecordManaged, type Domain, type ZoneRecord } from "@/api/generated/domain";
import { useDeleteZoneRecord, useSaveZoneRecord, useZoneRecords } from "@/api/zones";
import { DNSRecordBadge } from "@/apps/Domains";
import { CopyButton } from "@/components/copy-button";
import { Dialog } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Table, Td } from "@/components/panel";
import { clock, explain } from "@/components/read-error";
import { Spinner } from "@/components/spinner";
import { cn } from "@/lib/utils";

/** A Domain and the App it belongs to. */
export type AppDomain = { app: { id: string; name: string; project_id: string }; domain: Domain };

const editableTypes = ["A", "AAAA", "CNAME", "MX", "TXT", "SRV", "CAA"] as const;
const isAddress = (type: string) => type === "A" || type === "AAAA" || type === "CNAME";
const hasPriority = (type: string) => type === "MX" || type === "SRV";

const ttls: [number, string][] = [
  [1, "Auto"],
  [60, "1 minute"],
  [300, "5 minutes"],
  [1800, "30 minutes"],
  [3600, "1 hour"],
  [86400, "1 day"],
];
const ttlLabel = (ttl: number) => ttls.find(([s]) => s === ttl)?.[1] ?? `${ttl} s`;

/** "1 Domain", "2 Domains". */
export const count = (n: number, one: string) => `${n} ${one}${n === 1 ? "" : "s"}`;

/**
 * The row of Zone `zone` that opens it: its name, how many of `domains`
 * are in it, and how many of those need attention.
 */
export function ZoneDialog({
  zone,
  domains,
  attention,
  canEdit,
}: {
  zone: string;
  domains: AppDomain[];
  attention: number;
  canEdit: boolean;
}) {
  return (
    <Dialog
      label={
        <>
          <span className="max-w-full truncate font-mono text-code">{zone}</span>
          <span className="ml-auto flex shrink-0 items-center gap-3 text-meta whitespace-nowrap">
            {attention > 0 && <span className="text-warn">{attention} need attention</span>}
            <span className={cn(domains.length === 0 && "text-muted-foreground")}>
              {domains.length === 0 ? "No Domains" : count(domains.length, "Domain")}
            </span>
          </span>
        </>
      }
      openerClass={cn(
        "flex w-full min-w-0 cursor-pointer flex-wrap items-center justify-between gap-x-3 gap-y-0.5 border-b border-hairline px-4 py-2.5 text-left hover:bg-secondary",
        "outline-hidden focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-solid focus-visible:outline-ring",
        domains.length === 0 && "text-muted-foreground",
      )}
      width="log"
      described
      lazy
    >
      {(parts) => <ZoneBody zone={zone} domains={domains} canEdit={canEdit} {...parts} />}
    </Dialog>
  );
}

type View =
  | { kind: "records" }
  | { kind: "form"; record?: ZoneRecord }
  | { kind: "confirm"; record: ZoneRecord };

function ZoneBody({
  zone,
  domains,
  canEdit,
  titleId,
  descriptionId,
  close,
}: {
  zone: string;
  domains: AppDomain[];
  canEdit: boolean;
  titleId: string;
  descriptionId: string;
  close: () => void;
}) {
  const records = useZoneRecords(zone);
  const [view, setView] = useState<View>({ kind: "records" });
  const [filter, setFilter] = useState("");
  // What a screen reader hears once a change is made.
  const [said, setSaid] = useState("");
  // The control that gets focus back on the records: a record's Edit, or Add record.
  const focusKey = useRef<string>(undefined);
  const root = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (view.kind !== "records" || !focusKey.current || !records.data) return;
    root.current
      ?.querySelector<HTMLElement>(`[data-focus-key="${CSS.escape(focusKey.current)}"]`)
      ?.focus();
    focusKey.current = undefined;
  }, [view, records.data]);

  const back = (key?: string) => {
    focusKey.current = key ?? "add";
    setView({ kind: "records" });
  };
  // Escape from a form or a confirmation goes back to the records.
  useEffect(() => {
    const dialog = root.current?.closest("dialog");
    if (!dialog || view.kind === "records") return;
    const stay = (e: Event) => {
      e.preventDefault();
      focusKey.current = view.record?.id ?? "add";
      setView({ kind: "records" });
    };
    dialog.addEventListener("cancel", stay);
    return () => dialog.removeEventListener("cancel", stay);
  }, [view]);
  const domainOf = (r: { type: string; name: string }) =>
    isAddress(r.type) ? domains.find((d) => d.domain.hostname === r.name) : undefined;

  const shown = (records.data ?? [])
    .filter(
      (r) =>
        !filter || `${r.name} ${r.content}`.toLowerCase().includes(filter.trim().toLowerCase()),
    )
    .sort(
      (a, b) =>
        order(a.name, zone) - order(b.name, zone) ||
        a.name.localeCompare(b.name) ||
        a.type.localeCompare(b.type),
    );

  return (
    <div ref={root}>
      <div className="flex items-start justify-between gap-3 border-b px-5 pt-4 pb-3">
        <div className="grid min-w-0 gap-0.5">
          <h2 id={titleId} className="m-0 truncate font-mono text-base font-semibold">
            {zone}
          </h2>
          <p id={descriptionId} className="m-0 text-meta text-muted-foreground">
            {records.data && !records.error
              ? `${count(records.data.length, "record")}, read from Cloudflare at ${clock(records.dataUpdatedAt)}`
              : "Its DNS records, read from Cloudflare"}
          </p>
        </div>
        <button
          type="button"
          onClick={close}
          aria-label="Close"
          className="-mt-1 -mr-2 cursor-pointer rounded-sm px-2 text-xl leading-8 text-muted-foreground hover:bg-secondary hover:text-foreground"
        >
          ×
        </button>
      </div>
      <p role="status" className="sr-only">
        {said}
      </p>
      {view.kind === "form" && (
        <RecordForm
          zone={zone}
          record={view.record}
          domainOf={domainOf}
          onCancel={() => back(view.record?.id)}
          onSaved={(r) => {
            setSaid(`${view.record ? "Saved" : "Added"} the ${r.type} record ${r.name}.`);
            back(r.id);
          }}
        />
      )}
      {view.kind === "confirm" && (
        <ConfirmDelete
          zone={zone}
          record={view.record}
          domain={domainOf(view.record)}
          onCancel={() => back(view.record.id)}
          onDeleted={() => {
            setSaid(`Deleted the ${view.record.type} record ${view.record.name}.`);
            back();
          }}
        />
      )}
      {view.kind === "records" && (
        <div className="grid grid-cols-[minmax(0,1fr)] gap-3 py-4">
          {!canEdit && (
            <p className="mx-5 my-0 rounded-sm bg-warn-soft px-3 py-2.5 text-meta text-warn">
              The Cloudflare token lacks DNS Edit, so these records can only be read.{" "}
              <Link to="/settings#cloudflare" className="font-medium underline">
                Check its token
              </Link>
            </p>
          )}
          <div className="flex flex-wrap items-center justify-between gap-3 px-5">
            <input
              type="search"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              aria-label="Filter records"
              placeholder="Filter by name or content"
              className={cn(inputClass, "w-[min(20rem,100%)]")}
            />
            <button
              type="button"
              data-focus-key="add"
              disabled={!canEdit || !records.data || !!records.error}
              onClick={() => setView({ kind: "form" })}
              className={buttonClass.primary}
            >
              Add record
            </button>
          </div>
          {records.error ? (
            <div
              role="alert"
              className="mx-5 flex flex-wrap items-center justify-between gap-3 rounded-md bg-destructive-soft px-4 py-3 text-meta text-destructive"
            >
              <p className="m-0 max-w-[70ch]">
                {records.error instanceof ApiError && records.error.status === 502 ? (
                  `Cloudflare can't be reached, so no records are shown rather than old ones. It answered “${records.error.message}”.`
                ) : (
                  <>
                    Couldn't read the records of {zone}. {explain(records.error)}
                  </>
                )}
              </p>
              <button
                type="button"
                onClick={() => void records.refetch()}
                className={buttonClass.small}
              >
                {records.isFetching && <Spinner />}
                {records.isFetching ? "Trying…" : "Try again now"}
              </button>
            </div>
          ) : !records.data ? (
            <p className="m-0 flex items-center gap-2 px-5 py-6 text-meta text-muted-foreground">
              <Spinner /> Reading {zone} from Cloudflare…
            </p>
          ) : (
            <div className="min-w-0 overflow-x-auto border-t">
              <Table
                bare
                stack
                label={`DNS records of ${zone}`}
                head={["Type", "Name", "Content", "TTL", "Proxy", "Domain", "Actions"]}
                empty={
                  records.data.length === 0
                    ? "No records yet."
                    : shown.length === 0
                      ? `No record matches “${filter.trim()}”.`
                      : undefined
                }
              >
                {shown.map((r) => {
                  const d = domainOf(r);
                  return (
                    <tr key={r.id}>
                      <Td mono>{r.type}</Td>
                      <Td mono>
                        <Name name={r.name} zone={zone} />
                      </Td>
                      <Td mono className="max-sm:basis-full">
                        <span className="inline-flex max-w-[20rem] min-w-0 items-center gap-1 max-sm:max-w-full">
                          <span className="min-w-0 truncate" title={r.content}>
                            {hasPriority(r.type) && (
                              <span className="text-muted-foreground">{r.priority} </span>
                            )}
                            {r.content}
                          </span>
                          <CopyButton text={r.content} />
                        </span>
                      </Td>
                      <Td muted={r.ttl === 1}>{ttlLabel(r.ttl)}</Td>
                      <Td muted>{isAddress(r.type) ? (r.proxied ? "Proxied" : "DNS only") : ""}</Td>
                      <Td>
                        {d && (
                          <span className="inline-flex items-center gap-2">
                            <Link
                              to={`/apps/${d.app.id}/domains`}
                              className="font-medium text-primary hover:underline"
                            >
                              {d.app.name}
                            </Link>
                            <DNSRecordBadge status={d.domain.dns_record.status} />
                          </span>
                        )}
                      </Td>
                      <Td>
                        {r.editable ? (
                          <span className="inline-flex gap-2">
                            <button
                              type="button"
                              data-focus-key={r.id}
                              disabled={!canEdit}
                              onClick={() => setView({ kind: "form", record: r })}
                              aria-label={`Edit the ${r.type} record ${r.name}`}
                              className={buttonClass.small}
                            >
                              Edit
                            </button>
                            <button
                              type="button"
                              disabled={!canEdit}
                              onClick={() => setView({ kind: "confirm", record: r })}
                              aria-label={`Delete the ${r.type} record ${r.name}`}
                              className={buttonClass.dangerSmall}
                            >
                              Delete
                            </button>
                          </span>
                        ) : (
                          <span className="text-muted-foreground">Change it in Cloudflare</span>
                        )}
                      </Td>
                    </tr>
                  );
                })}
              </Table>
            </div>
          )}
        </div>
      )}
    </div>
  );
}

/** The Zone itself sorts first, then its hostnames. */
const order = (name: string, zone: string) => (name === zone ? 0 : 1);

/** A record's name, the Zone's part of it muted. */
function Name({ name, zone }: { name: string; zone: string }) {
  if (name === zone || !name.endsWith(`.${zone}`)) return <>{name}</>;
  return (
    <>
      {name.slice(0, -zone.length - 1)}
      <span className="text-muted-foreground">.{zone}</span>
    </>
  );
}

/** Why changing a Domain's record matters, said before it is changed. */
function DomainNote({ children }: { children: ReactNode }) {
  return <p className="m-0 rounded-sm bg-warn-soft px-3 py-2.5 text-meta text-warn">{children}</p>;
}

const fields = ["type", "name", "content", "ttl", "priority", "proxied"] as const;

function RecordForm({
  zone,
  record,
  domainOf,
  onCancel,
  onSaved,
}: {
  zone: string;
  record?: ZoneRecord;
  domainOf: (r: { type: string; name: string }) => AppDomain | undefined;
  onCancel: () => void;
  onSaved: (r: ZoneRecord) => void;
}) {
  const save = useSaveZoneRecord(zone);
  const form = useRef<HTMLFormElement>(null);
  const first = useRef<HTMLSelectElement>(null);
  useEffect(() => first.current?.focus(), []);

  const [type, setType] = useState(record?.type ?? "A");
  const [sub, setSub] = useState(
    !record || record.name === zone ? "" : record.name.slice(0, -zone.length - 1),
  );
  const [content, setContent] = useState(record?.content ?? "");
  const srv = record?.type === "SRV" ? record.content.split(/\s+/) : [];
  const [weight, setWeight] = useState(srv[0] ?? "0");
  const [port, setPort] = useState(srv[1] ?? "");
  const [target, setTarget] = useState(srv[2] ?? "");
  const caa = record?.type === "CAA" ? /^(\d+)\s+(\S+)\s+"?(.*?)"?$/.exec(record.content) : null;
  const [flags, setFlags] = useState(caa?.[1] ?? "0");
  const [tag, setTag] = useState(caa?.[2] ?? "issue");
  const [value, setValue] = useState(caa?.[3] ?? "");
  const [priority, setPriority] = useState(String(record?.priority ?? 10));
  const [ttl, setTTL] = useState(record?.ttl ?? 1);
  const [proxied, setProxied] = useState(record?.proxied ?? false);

  const sub_ = sub.trim().replace(/\.$/, "");
  const name = !sub_ || sub_ === "@" ? zone : `${sub_}.${zone}`;
  const kept = record?.kept ? domainOf(record) : undefined;
  const beside = !record && isAddress(type) ? domainOf({ type, name }) : undefined;
  const { byField, other } = errorsFor(save.error, fields);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate(
      {
        id: record?.id,
        type,
        name,
        content:
          type === "SRV"
            ? `${weight.trim()} ${port.trim()} ${target.trim()}`
            : type === "CAA"
              ? `${flags.trim()} ${tag} "${value.trim()}"`
              : content,
        ttl,
        priority: hasPriority(type) ? Number(priority) : 0,
        proxied: isAddress(type) && proxied,
      },
      { onSuccess: onSaved, onError: (err) => focusFieldOf(form.current, err) },
    );
  };

  const text = (
    label: string,
    value: string,
    set: (v: string) => void,
    placeholder: string,
    hint?: string,
  ) => (
    <Field label={label} hint={hint} error={byField.content}>
      {(c) => (
        <input
          {...c}
          name="content"
          value={value}
          onChange={(e) => set(e.target.value)}
          placeholder={placeholder}
          spellCheck={false}
          className={cn(inputClass, "font-mono")}
        />
      )}
    </Field>
  );

  return (
    <form ref={form} onSubmit={submit} noValidate className="grid gap-4 px-5 py-4">
      <h3 className="m-0 text-sm font-semibold">
        {record ? (
          <>
            Edit the {record.type} record of <span className="font-mono">{record.name}</span>
          </>
        ) : (
          "Add a record"
        )}
      </h3>
      {kept && (
        <DomainNote>
          This is the A record Pantalan keeps for the Domain{" "}
          <span className="font-mono">{kept.domain.hostname}</span> of {kept.app.name}. Saving a
          change sets its DNS record by hand: Pantalan stops keeping it pointed at its App Node. The
          DNS page's Set by hand list lets Pantalan keep it again.
        </DomainNote>
      )}
      {beside && beside.domain.dns_record.status === DNSRecordManaged && (
        <DomainNote>
          Pantalan keeps an A record for the Domain{" "}
          <span className="font-mono">{beside.domain.hostname}</span>: another A, AAAA or CNAME
          record there puts it in conflict.
        </DomainNote>
      )}
      <div className="grid gap-4 sm:grid-cols-[10rem_minmax(0,1fr)]">
        <Field label="Type" error={byField.type}>
          {(c) => (
            <select
              {...c}
              ref={first}
              name="type"
              value={type}
              onChange={(e) => setType(e.target.value)}
              className={inputClass}
            >
              {editableTypes.map((t) => (
                <option key={t}>{t}</option>
              ))}
            </select>
          )}
        </Field>
        <Field
          label="Name"
          hint={`Leave it empty for ${zone} itself; * makes a wildcard.`}
          error={byField.name}
        >
          {(c) => (
            <div className="flex min-w-0">
              <input
                {...c}
                name="name"
                value={sub}
                onChange={(e) => setSub(e.target.value)}
                placeholder="www"
                spellCheck={false}
                className={cn(inputClass, "min-w-0 rounded-r-none font-mono")}
              />
              <span className="grid shrink-0 place-items-center rounded-r-sm border border-l-0 bg-secondary px-2.5 font-mono text-code text-muted-foreground">
                .{zone}
              </span>
            </div>
          )}
        </Field>
      </div>
      {type === "A" && text("IPv4 address", content, setContent, "203.0.113.7")}
      {type === "AAAA" && text("IPv6 address", content, setContent, "2001:db8::1")}
      {type === "CNAME" &&
        text(
          "Target",
          content,
          setContent,
          "shops.example.net",
          "The hostname this name is an alias of.",
        )}
      {type === "MX" && text("Mail server", content, setContent, "mail.example.com")}
      {type === "TXT" && (
        <Field label="Text" error={byField.content}>
          {(c) => (
            <textarea
              {...c}
              name="content"
              rows={3}
              value={content}
              onChange={(e) => setContent(e.target.value)}
              placeholder="v=spf1 include:_spf.example.net -all"
              spellCheck={false}
              className={cn(inputClass, "font-mono")}
            />
          )}
        </Field>
      )}
      {type === "SRV" && (
        <fieldset className="m-0 grid gap-1.5 border-0 p-0">
          <legend className="mb-1.5 p-0 text-meta font-medium">Service</legend>
          <div className="grid gap-3 sm:grid-cols-[6rem_6rem_minmax(0,1fr)]">
            <SmallInput
              label="Weight"
              name="content"
              value={weight}
              set={setWeight}
              invalid={!!byField.content}
            />
            <SmallInput
              label="Port"
              value={port}
              set={setPort}
              invalid={!!byField.content}
              placeholder="443"
            />
            <SmallInput
              label="Target"
              value={target}
              set={setTarget}
              invalid={!!byField.content}
              placeholder="sip.example.com"
              mono
            />
          </div>
          {byField.content && <p className="m-0 text-meta text-destructive">{byField.content}</p>}
        </fieldset>
      )}
      {type === "CAA" && (
        <fieldset className="m-0 grid gap-1.5 border-0 p-0">
          <legend className="mb-1.5 p-0 text-meta font-medium">
            Certificate authority authorization
          </legend>
          <div className="grid gap-3 sm:grid-cols-[6rem_10rem_minmax(0,1fr)]">
            <SmallInput
              label="Flags"
              name="content"
              value={flags}
              set={setFlags}
              invalid={!!byField.content}
            />
            <label className="grid gap-1.5 text-xs text-muted-foreground">
              Tag
              <select value={tag} onChange={(e) => setTag(e.target.value)} className={inputClass}>
                <option value="issue">issue</option>
                <option value="issuewild">issuewild</option>
                <option value="iodef">iodef</option>
              </select>
            </label>
            <SmallInput
              label="Value"
              value={value}
              set={setValue}
              invalid={!!byField.content}
              placeholder="letsencrypt.org"
              mono
            />
          </div>
          {byField.content && <p className="m-0 text-meta text-destructive">{byField.content}</p>}
        </fieldset>
      )}
      <div className="grid gap-4 sm:grid-cols-3">
        {hasPriority(type) && (
          <Field label="Priority" hint="Lower is tried first." error={byField.priority}>
            {(c) => (
              <input
                {...c}
                name="priority"
                inputMode="numeric"
                value={priority}
                onChange={(e) => setPriority(e.target.value)}
                className={cn(inputClass, "tabular-nums")}
              />
            )}
          </Field>
        )}
        <Field label="TTL" error={byField.ttl}>
          {(c) => (
            <select
              {...c}
              name="ttl"
              value={ttl}
              onChange={(e) => setTTL(Number(e.target.value))}
              className={inputClass}
            >
              {(ttls.some(([s]) => s === ttl)
                ? ttls
                : [...ttls, [ttl, ttlLabel(ttl)] as [number, string]]
              ).map(([s, label]) => (
                <option key={s} value={s}>
                  {label}
                </option>
              ))}
            </select>
          )}
        </Field>
        {isAddress(type) && (
          <div className="grid content-start gap-1.5">
            <span className="text-meta font-medium">Proxy</span>
            <label className="flex min-h-[2.375rem] items-center gap-2 text-meta">
              <input
                type="checkbox"
                name="proxied"
                checked={proxied}
                onChange={(e) => setProxied(e.target.checked)}
                className="size-4 accent-primary"
              />
              Through Cloudflare's proxy
            </label>
            {byField.proxied && <p className="m-0 text-meta text-destructive">{byField.proxied}</p>}
          </div>
        )}
      </div>
      {other && <FormAlert>{other}</FormAlert>}
      <div className="flex flex-wrap justify-end gap-2">
        <button type="button" onClick={onCancel} className={buttonClass.secondary}>
          Cancel
        </button>
        <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
          {save.isPending && <Spinner />}
          {save.isPending ? "Saving…" : record ? "Save record" : "Add record"}
        </button>
      </div>
    </form>
  );
}

function SmallInput({
  label,
  name,
  value,
  set,
  invalid,
  placeholder,
  mono,
}: {
  label: string;
  name?: string;
  value: string;
  set: (v: string) => void;
  invalid: boolean;
  placeholder?: string;
  mono?: boolean;
}) {
  return (
    <label className="grid gap-1.5 text-xs text-muted-foreground">
      {label}
      <input
        name={name}
        value={value}
        onChange={(e) => set(e.target.value)}
        aria-invalid={invalid || undefined}
        placeholder={placeholder}
        spellCheck={false}
        className={cn(inputClass, "text-foreground", mono && "font-mono")}
      />
    </label>
  );
}

function ConfirmDelete({
  zone,
  record,
  domain,
  onCancel,
  onDeleted,
}: {
  zone: string;
  record: ZoneRecord;
  domain?: AppDomain;
  onCancel: () => void;
  onDeleted: () => void;
}) {
  const remove = useDeleteZoneRecord(zone);
  const cancel = useRef<HTMLButtonElement>(null);
  useEffect(() => cancel.current?.focus(), []);
  return (
    <div className="grid gap-4 px-5 py-4">
      <h3 className="m-0 text-sm font-semibold">
        Delete the {record.type} record of <span className="font-mono">{record.name}</span>?
      </h3>
      <p className="m-0 font-mono text-code [overflow-wrap:anywhere]">
        {record.name} {record.type} {hasPriority(record.type) && `${record.priority} `}
        {record.content}
      </p>
      {record.kept && domain ? (
        <DomainNote>
          This is the A record Pantalan keeps for the Domain{" "}
          <span className="font-mono">{domain.domain.hostname}</span> of {domain.app.name}. Deleting
          it sets its DNS record by hand, and the Domain is unreachable until a record points it
          somewhere again.
        </DomainNote>
      ) : (
        <p className="m-0 text-meta text-muted-foreground">
          Cloudflare stops answering it at once. Pantalan keeps no copy to bring it back.
        </p>
      )}
      {remove.error && <FormAlert>{remove.error.message}</FormAlert>}
      <div className="flex flex-wrap justify-end gap-2">
        <button ref={cancel} type="button" onClick={onCancel} className={buttonClass.secondary}>
          Cancel
        </button>
        <button
          type="button"
          disabled={remove.isPending}
          onClick={() => remove.mutate(record.id, { onSuccess: onDeleted })}
          className={buttonClass.dangerConfirm}
        >
          {remove.isPending && <Spinner />}
          {remove.isPending ? "Deleting…" : "Delete record"}
        </button>
      </div>
    </div>
  );
}
