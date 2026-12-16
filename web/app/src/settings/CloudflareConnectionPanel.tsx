import { useRef, useState, type FormEvent, type ReactNode } from "react";
import {
  useCheckCloudflareToken,
  useCloudflareConnection,
  useRemoveCloudflareConnection,
  useSaveCloudflareConnection,
} from "@/api/cloudflare";
import {
  CloudflareDNSEdit,
  CloudflareSSLEdit,
  CloudflareZoneSettingsRead,
  type CloudflareConnection,
  type CloudflarePermission,
} from "@/api/generated/domain";
import { Dialog } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { Facts } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { docs } from "@/lib/docs";
import { cn } from "@/lib/utils";
import { Reading, SettingsSection } from "@/settings/SettingsSection";

// What a token lacking each permission keeps Pantalan from doing.
const lacking: Record<CloudflarePermission, string> = {
  [CloudflareDNSEdit]: "Pantalan can't keep DNS records, so the token can't be saved.",
  [CloudflareSSLEdit]: "Domains can't use Cloudflare Origin CA.",
  [CloudflareZoneSettingsRead]: "Pantalan can't check a zone's SSL mode.",
};

/**
 * The Cloudflare Connection: one Cloudflare account's API token, with
 * which Pantalan keeps the DNS records of the Domains in the zones it
 * sees. A pasted token is checked at once; the token is never shown back.
 */
export function CloudflareConnectionPanel() {
  const query = useCloudflareConnection();
  const current = query.data;
  const conn = current?.connection;
  const [replacing, setReplacing] = useState(false);
  const [saved, setSaved] = useState(false);

  return (
    <SettingsSection
      id="cloudflare"
      title="Cloudflare Connection"
      description={
        <>
          <p>
            An API token for one Cloudflare account. Pantalan keeps the DNS records of the Domains
            in the zones the token sees, and touches no other record.
          </p>
          <p>
            The token needs {CloudflareDNSEdit}. With {CloudflareSSLEdit}, Domains can use
            Cloudflare Origin CA; with {CloudflareZoneSettingsRead}, Pantalan checks a zone's SSL
            mode.
          </p>
        </>
      }
      learn={{ href: docs.cloudflareTokens, label: "Make a token in Cloudflare" }}
      api="/api/v1/cloudflare-connection"
    >
      {!current ? (
        <Reading query={query} what="the Cloudflare Connection" />
      ) : (
        <>
          {conn ? (
            <TokenFacts token={conn} domains={current.domains} />
          ) : (
            <p className="m-0 px-4 pt-3 text-meta">No Cloudflare Connection is set up.</p>
          )}
          {conn && !replacing ? (
            <div className="flex flex-wrap items-center gap-2 border-t px-4 py-3">
              <button
                type="button"
                onClick={() => {
                  setSaved(false);
                  setReplacing(true);
                }}
                className={buttonClass.secondary}
              >
                Replace token
              </button>
              {saved && (
                <p role="status" className="m-0 text-meta text-muted-foreground">
                  Token saved.
                </p>
              )}
              <RemoveButton domains={current.domains} />
            </div>
          ) : (
            <TokenForm
              replacing={!!conn}
              onDone={(ok) => {
                setSaved(ok);
                setReplacing(false);
              }}
            />
          )}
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
            <ul className="m-0 list-none p-0 font-mono text-code">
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
                  <ul className="m-0 list-none p-0 font-mono text-code">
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
function RemoveButton({ domains }: { domains: string[] }) {
  const remove = useRemoveCloudflareConnection();
  return (
    <Dialog
      label="Remove"
      openerLabel="Remove Cloudflare Connection"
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
              <ul className="my-1 pl-5 font-mono text-code">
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
              onClick={() => remove.mutate(undefined, { onSuccess: close })}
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
