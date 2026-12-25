import { Input } from "@ui-sdk/react/input";
import { useId, useState, type ReactNode } from "react";
import { useCloudflareConnection } from "@/api/cloudflare";
import { Field, inputClass } from "@/components/form";
import { Pick } from "@/components/pick";
import { zoneOf } from "@/dns/zone";
import { cn } from "@/lib/utils";

const anotherDomain = "Another domain";

function subdomainOf(hostname: string, zone: string) {
  const normalized = hostname.trim().toLowerCase();
  if (normalized === zone) return "@";
  if (normalized.endsWith(`.${zone}`)) return hostname.trimEnd().slice(0, -zone.length - 1);
}

function zoneHostname(prefix: string, zone: string) {
  if (!prefix) return "";
  return prefix === "@" ? zone : `${prefix}.${zone}`;
}

export function HostnameField({
  name = "hostname",
  label = "Hostname",
  zoneLabel = "Cloudflare zone",
  hostname,
  onChange,
  error,
  required,
  disabled,
  hint,
  zoneHint,
  inputClassName,
}: {
  name?: string;
  label?: string;
  zoneLabel?: string;
  hostname: string;
  onChange: (hostname: string) => void;
  error?: string;
  required?: boolean;
  disabled?: boolean;
  hint?: ReactNode;
  zoneHint?: (zone: string) => ReactNode;
  inputClassName?: string;
}) {
  const zones = useCloudflareConnection().data?.connection?.zones ?? [];
  const zoneId = useId();
  // Until a mode is chosen, interpret the full draft without rewriting it when Zones arrive.
  const [picked, setPicked] = useState<string>();
  const zone =
    picked === ""
      ? ""
      : (zones.find(({ name }) => name === picked)?.name ??
        (hostname ? zoneOf(zones, hostname) : (zones[0]?.name ?? "")));
  const prefix = zone ? (subdomainOf(hostname, zone) ?? "") : "";

  return (
    <Field
      label={label}
      error={error}
      hint={
        zone ? (
          <>
            Enter <span className="font-mono">@</span> for the zone itself, or a subdomain like{" "}
            <span className="font-mono">www</span>. {zoneHint ? zoneHint(zone) : hint}
          </>
        ) : (
          hint
        )
      }
    >
      {(control) => (
        <div
          className={cn(
            zones.length > 0 &&
              "grid grid-cols-[minmax(0,1fr)_auto_minmax(0,min(55%,14rem))] items-center gap-1.5",
          )}
        >
          <Input
            {...control}
            name={name}
            value={zone ? prefix : hostname}
            onValueChange={(value) => {
              if (zones.length) setPicked(zone);
              onChange(zone ? zoneHostname(value, zone) : value);
            }}
            placeholder={zone ? "shop" : "shop.example.com"}
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            required={required}
            disabled={disabled}
            className={cn(
              inputClass,
              inputClassName,
              "border-dashed bg-transparent px-4 font-mono",
            )}
          />
          {zones.length > 0 && (
            <>
              <span aria-hidden className="font-mono text-muted-foreground">
                {zone && prefix !== "@" && "."}
              </span>
              <div>
                <label htmlFor={zoneId} className="sr-only">
                  {zoneLabel}
                </label>
                <Pick
                  control={{ id: zoneId }}
                  name={`${name}.zone`}
                  value={zone || anotherDomain}
                  options={[...zones.map(({ name }) => name), anotherDomain]}
                  listLabel="Cloudflare zones"
                  className={cn(inputClassName, "font-mono")}
                  disabled={disabled}
                  onPick={(choice) => {
                    const next = choice === anotherDomain ? "" : choice;
                    if (next === zone) return;
                    setPicked(next);
                    if (!next) return;
                    if (zone) {
                      const full = zoneHostname(prefix, next);
                      if (full !== hostname) onChange(full);
                    } else if (hostname && subdomainOf(hostname, next) === undefined) {
                      onChange("");
                    }
                  }}
                />
              </div>
            </>
          )}
        </div>
      )}
    </Field>
  );
}
