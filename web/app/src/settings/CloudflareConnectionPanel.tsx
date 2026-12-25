import { useRef, useState, type FormEvent, type ReactNode } from "react";
import {
  useCheckCloudflareToken,
  useCloudflareConnection,
  useRefreshCloudflareConnection,
  useRemoveCloudflareConnection,
  useSaveCloudflareConnection,
} from "@/api/cloudflare";
import {
  CloudflareDNSEdit,
  CloudflareSSLEdit,
  CloudflareZoneSettingsEdit,
  type CloudflareConnection,
  type CloudflarePermission,
} from "@/api/generated/domain";
import { ChevronRight } from "lucide-react";
import { pillClass } from "@/components/status-pill";
import { zoneOf } from "@/dns/zone";
import { Dialog } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  focusRing,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Facts } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { docs } from "@/lib/docs";
import { cn } from "@/lib/utils";
import { useSettingsDraft } from "@/settings/SettingsDraftGuard";
import { Reading, SettingsSection } from "@/settings/SettingsSection";

// What a token needs, each with what it lets Pantalan do.
const permissions = [
  [CloudflareDNSEdit, "Keeps the DNS records of Domains. Required."],
  [CloudflareSSLEdit, "Lets Domains use Cloudflare Origin CA."],
  [CloudflareZoneSettingsEdit, "Sets a zone's SSL mode to Full (strict) for Cloudflare Origin CA."],
] as const;

// What a token lacking each permission keeps Pantalan from doing.
const lacking: Record<CloudflarePermission, string> = {
  [CloudflareDNSEdit]: "Pantalan can't keep DNS records, so the token can't be saved.",
  [CloudflareSSLEdit]: "Domains can't use Cloudflare Origin CA.",
  [CloudflareZoneSettingsEdit]:
    "Pantalan can't set a zone's SSL mode to Full (strict) for Cloudflare Origin CA, nor check it.",
};

/**
 * The Cloudflare Connection: one Cloudflare account's API token, with
 * which Pantalan keeps the DNS records of the Domains in the zones it
 * sees. Set up, it lists those zones, each opening to its Domains, then
 * the token's account and missing permissions; not set up, the steps to
 * make and paste a token. A pasted token is checked at once; the token is
 * never shown back.
 */
export function CloudflareConnectionPanel() {
  const query = useCloudflareConnection();
  const refresh = useRefreshCloudflareConnection();
  const current = query.data;
  const conn = current?.connection;
  const [replacing, setReplacing] = useState(false);
  const [saved, setSaved] = useState(false);

  // Each zone the token sees, with the Domains in it.
  const zones = (conn?.zones ?? []).map((z) => ({
    name: z.name,
    domains: (current?.domains ?? []).filter((d) => zoneOf(conn?.zones ?? [], d) === z.name),
  }));

  return (
    <SettingsSection
      id="cloudflare"
      title="Cloudflare Connection"
      description={
        <p>
          An API token for one Cloudflare account. Pantalan keeps the DNS records of the Domains in
          the zones the token sees, and touches no other record.
        </p>
      }
      api="/api/v1/cloudflare-connection"
    >
      {!current ? (
        <Reading query={query} what="the Cloudflare Connection" />
      ) : conn ? (
        <>
          <div>
            {zones.map((z) => (
              <details key={z.name} className="group border-t border-hairline first:border-t-0">
                <summary
                  className={cn(
                    focusRing,
                    "grid cursor-pointer list-none grid-cols-[auto_minmax(0,1fr)_auto] items-baseline gap-x-2.5 px-4 py-2.5 hover:bg-secondary focus-visible:-outline-offset-2 [&::-webkit-details-marker]:hidden",
                  )}
                >
                  <ChevronRight
                    aria-hidden
                    className="size-3.5 shrink-0 self-center text-muted-foreground transition-transform duration-(--duration-hover) group-open:rotate-90 motion-reduce:transition-none"
                  />
                  <span className="min-w-0 font-mono text-code wrap-anywhere">{z.name}</span>
                  <span className="text-meta text-muted-foreground tabular-nums">
                    {z.domains.length === 1 ? "1 Domain" : `${z.domains.length} Domains`}
                  </span>
                </summary>
                <ul className="m-0 grid list-none gap-1 pt-0 pr-4 pb-3 pl-10">
                  {z.domains.length ? (
                    z.domains.map((d) => (
                      <li key={d} className="font-mono text-code [overflow-wrap:anywhere]">
                        {d}
                      </li>
                    ))
                  ) : (
                    <li className="text-meta text-muted-foreground">No Domain in this zone yet.</li>
                  )}
                </ul>
              </details>
            ))}
            {zones.length === 0 && (
              <p className="m-0 px-4 py-3 text-meta text-muted-foreground">
                None: the token sees no zone.
              </p>
            )}
          </div>
          <div className="flex flex-wrap items-baseline gap-x-3 gap-y-1 border-t px-4 py-3 wrap-anywhere">
            <span className="text-meta font-semibold">Token</span>
            <span className="text-meta">{conn.account_name}</span>
            {conn.missing_permissions.length > 0 && (
              <span className={cn(pillClass, "text-warn")}>
                Missing {conn.missing_permissions.join(", ")}
              </span>
            )}
          </div>
          {replacing ? (
            <TokenForm
              replacing
              onDone={(ok) => {
                setSaved(ok);
                setReplacing(false);
              }}
            />
          ) : (
            <div className="flex flex-wrap items-center gap-2 border-t px-4 py-3">
              <button
                type="button"
                onClick={() => {
                  setSaved(false);
                  refresh.mutate();
                }}
                disabled={refresh.isPending}
                className={buttonClass.secondary}
              >
                {refresh.isPending && <Spinner />}
                {refresh.isPending ? "Refreshing…" : "Refresh zones"}
              </button>
              <button
                type="button"
                onClick={() => {
                  setSaved(false);
                  refresh.reset();
                  setReplacing(true);
                }}
                disabled={refresh.isPending}
                className={buttonClass.secondary}
              >
                Replace token
              </button>
              <RemoveButton
                domains={current.domains}
                disabled={refresh.isPending}
                onRemoved={refresh.reset}
              />
              {(saved || refresh.isSuccess) && (
                <p role="status" className="m-0 w-full text-meta text-muted-foreground">
                  {saved ? "Token saved." : "Zones refreshed."}
                </p>
              )}
              {refresh.error && (
                <FormAlert className="w-full">
                  Couldn't refresh zones: {refresh.error.message}
                </FormAlert>
              )}
            </div>
          )}
        </>
      ) : (
        <>
          <ol className="m-0 grid gap-3.5 py-3.5 pr-4 pl-9">
            <li className="pl-1 marker:font-semibold marker:text-muted-foreground">
              <a href={docs.cloudflareTokens} target="_blank" rel="noreferrer">
                Make an API token in Cloudflare
              </a>{" "}
              with these permissions:
              <ul className="m-0 mt-1.5 grid list-none gap-1 p-0 text-meta">
                {permissions.map(([p, does]) => (
                  <li key={p}>
                    <span className="font-medium">{p}</span>
                    <span className="text-muted-foreground">: {does}</span>
                  </li>
                ))}
              </ul>
            </li>
            <li className="pl-1 marker:font-semibold marker:text-muted-foreground">
              Paste it below. Pantalan checks it with Cloudflare at once.
            </li>
          </ol>
          <TokenForm replacing={false} onDone={setSaved} />
        </>
      )}
    </SettingsSection>
  );
}

/**
 * What Cloudflare said a token can do: its account, zones and missing
 * permissions; and for the saved one, the Domains that depend on it.
 */
function TokenFacts({ token, domains }: { token: CloudflareConnection; domains?: string[] }) {
  return (
    <Facts
      facts={[
        ["Account", token.account_name],
        [
          "Zones",
          token.zones.length ? (
            <ul className="m-0 list-none p-0 font-mono text-code [overflow-wrap:anywhere]">
              {token.zones.map((z) => (
                <li key={z.id}>{z.name}</li>
              ))}
            </ul>
          ) : (
            "None: the token sees no zone."
          ),
        ],
        ...(domains
          ? [
              [
                "Domains",
                domains.length ? (
                  <ul className="m-0 list-none p-0 font-mono text-code [overflow-wrap:anywhere]">
                    {domains.map((d) => (
                      <li key={d}>{d}</li>
                    ))}
                  </ul>
                ) : (
                  "None yet"
                ),
              ] as [string, ReactNode],
            ]
          : []),
        [
          "Missing permissions",
          token.missing_permissions.length ? (
            <ul className="m-0 list-none p-0 text-warn">
              {token.missing_permissions.map((p) => (
                <li key={p}>{`${p}: ${lacking[p] ?? ""}`}</li>
              ))}
            </ul>
          ) : (
            "None"
          ),
        ],
      ]}
    />
  );
}

/** Pastes a token, which is checked at once, and saves it. */
function TokenForm({
  replacing,
  onDone,
}: {
  replacing: boolean;
  onDone: (saved: boolean) => void;
}) {
  const check = useCheckCloudflareToken();
  const save = useSaveCloudflareConnection();
  const [token, setToken] = useState("");
  const form = useRef<HTMLFormElement>(null);
  const { byField, other } = errorsFor(save.error ?? check.error, ["token"]);
  useSettingsDraft("cloudflare", token !== "");

  function submit(event: FormEvent) {
    event.preventDefault();
    save.mutate(
      { token },
      {
        onSuccess: () => {
          setToken("");
          check.reset();
          onDone(true);
        },
        onError: (err) => focusFieldOf(form.current, err),
      },
    );
  }

  return (
    <form
      ref={form}
      noValidate
      onSubmit={submit}
      className={cn("grid gap-3 px-4 py-3", replacing && "border-t")}
    >
      {other && <FormAlert>{other}</FormAlert>}
      <Field
        label={replacing ? "New API token" : "API token"}
        error={byField.token}
        hint="Pasting it checks it with Cloudflare. Nothing is saved until you save."
      >
        {(c) => (
          <input
            {...c}
            name="token"
            type="password"
            value={token}
            onChange={(e) => {
              setToken(e.target.value);
              check.reset();
              save.reset();
            }}
            onPaste={(e) => {
              const pasted = e.clipboardData.getData("text").trim();
              if (!pasted) return;
              e.preventDefault();
              setToken(pasted);
              save.reset();
              check.mutate({ token: pasted });
            }}
            autoComplete="off"
            spellCheck={false}
            className={cn(inputClass, "font-mono")}
          />
        )}
      </Field>
      {check.isPending && (
        <p className="m-0 text-meta text-muted-foreground">
          <Spinner className="mr-2" />
          Checking the token with Cloudflare…
        </p>
      )}
      {check.data && (
        <div className="rounded-sm border">
          <TokenFacts token={check.data} />
        </div>
      )}
      <div className="flex gap-2">
        <button type="submit" disabled={save.isPending} className={buttonClass.primary}>
          {save.isPending && <Spinner />}
          Save token
        </button>
        {replacing && (
          <button type="button" onClick={() => onDone(false)} className={buttonClass.secondary}>
            Cancel
          </button>
        )}
      </div>
    </form>
  );
}

/**
 * Removes the Connection after asking, listing the Domains whose DNS
 * records Pantalan keeps through it; every DNS record stays as it is.
 */
function RemoveButton({
  domains,
  disabled,
  onRemoved,
}: {
  domains: string[];
  disabled: boolean;
  onRemoved: () => void;
}) {
  const remove = useRemoveCloudflareConnection();
  return (
    <Dialog
      label="Remove"
      openerLabel="Remove Cloudflare Connection"
      openerDisabled={disabled}
      openerClass={cn(buttonClass.danger, "ms-auto")}
      width="md"
      described
      onOpen={() => remove.reset()}
    >
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Remove the Cloudflare Connection?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            Pantalan stops touching your Cloudflare account. Every DNS record stays as it is, and
            you keep them yourself from then on.
          </p>
          {domains.length > 0 && (
            <div className="text-meta">
              <p className="m-0">
                These Domains depend on it, for their DNS records or their Cloudflare Origin CA
                Certificates:
              </p>
              <ul className="my-1 pl-5 font-mono text-code [overflow-wrap:anywhere]">
                {domains.map((d) => (
                  <li key={d}>{d}</li>
                ))}
              </ul>
            </div>
          )}
          {remove.error && (
            <FormAlert>Couldn't remove the Connection: {remove.error.message}</FormAlert>
          )}
          <div className="flex justify-end gap-2">
            <button type="button" onClick={close} className={buttonClass.secondary}>
              Cancel
            </button>
            <button
              type="button"
              onClick={() =>
                remove.mutate(undefined, {
                  onSuccess: () => {
                    onRemoved();
                    close();
                  },
                })
              }
              disabled={remove.isPending}
              className={buttonClass.dangerConfirm}
            >
              {remove.isPending && <Spinner />}
              {remove.isPending ? "Removing…" : "Remove Connection"}
            </button>
          </div>
        </div>
      )}
    </Dialog>
  );
}
