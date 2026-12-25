import { ApiError } from "@/api/client";
import { useCloudflareConnection } from "@/api/cloudflare";
import {
  AuthorityCloudflareOriginCA,
  AuthorityLetsEncrypt,
  AuthorityLetsEncryptStaging,
  AuthorityNone,
  TemplateFieldAuthority,
  TemplateFieldReplaceDNS,
  TemplateSchemeHTTPS,
  type TemplateDomainOptions,
} from "@/api/generated/domain";
import type { TemplateReviewDomain } from "@/api/generated/httpapi";
import { certificateAuthorities, originCAUnavailable } from "@/components/domain-options";
import { Field } from "@/components/form";
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { zoneOf } from "@/dns/zone";

export const dnsField = (input: string) => TemplateFieldReplaceDNS + input;
export const authorityField = (input: string) => TemplateFieldAuthority + input;

type Choice = { label: string; value: string; disabled?: boolean };
const dnsChoices = [
  { value: "cloudflare", label: "Managed in Cloudflare" },
  { value: "manual", label: "Set by hand" },
];

export function TemplateDomainReview({
  declaration,
  label,
  hostname,
  options,
  error,
  disabled,
  onChange,
}: {
  declaration: TemplateReviewDomain;
  label: string;
  hostname: string;
  options?: TemplateDomainOptions;
  error: unknown;
  disabled: boolean;
  onChange: (options: TemplateDomainOptions) => void;
}) {
  const connection = useCloudflareConnection().data?.connection;
  const zone = zoneOf(connection?.zones ?? [], hostname.trim().toLowerCase());
  const originCA = originCAUnavailable(connection, hostname.trim().toLowerCase());
  const authority = options?.certificate_authority ?? AuthorityLetsEncrypt;
  const authorities = certificateAuthorities.flatMap((choice) => {
    if (choice.value === AuthorityNone) return [];
    if (choice.value !== AuthorityCloudflareOriginCA || !originCA) return [choice];
    return [{ ...choice, label: `${choice.label}: ${originCA}`, disabled: true }];
  });
  const manual = !zone || options?.replace_dns_record === false;
  const apiError = error instanceof ApiError ? error : undefined;
  const dnsName = dnsField(declaration.hostname);
  const authorityName = authorityField(declaration.hostname);
  return (
    <div className="grid gap-3">
      {zone ? (
        <DomainChoice
          label={`DNS for ${label}`}
          name={dnsName}
          value={manual ? "manual" : "cloudflare"}
          choices={dnsChoices}
          disabled={disabled}
          error={apiError?.field === dnsName ? apiError.message : undefined}
          hint={
            manual
              ? "Point its DNS A record at the App Node’s Public IP."
              : `Cloudflare Zone: ${zone}.`
          }
          onChange={(value) =>
            onChange({
              certificate_authority: options?.certificate_authority,
              replace_dns_record: value === "manual" ? false : undefined,
            })
          }
        />
      ) : (
        <p className="m-0 text-meta text-muted-foreground">
          Set DNS by hand: point its A record at the App Node’s Public IP.
        </p>
      )}
      {declaration.scheme === TemplateSchemeHTTPS && (
        <DomainChoice
          label={`Certificate authority for ${label}`}
          name={authorityName}
          value={authority}
          choices={authorities}
          disabled={disabled}
          error={apiError?.field === authorityName ? apiError.message : undefined}
          hint={
            authority === AuthorityCloudflareOriginCA
              ? "Cloudflare must proxy this Domain. Pantalan sets the entire Zone to Full (strict)."
              : authority === AuthorityLetsEncryptStaging
                ? "Browsers don’t trust Certificates from Let's Encrypt staging."
                : "The Deployment does not wait for DNS or the Certificate."
          }
          onChange={(value) => onChange({ ...options, certificate_authority: value })}
        />
      )}
    </div>
  );
}

function DomainChoice({
  label,
  name,
  value,
  choices,
  disabled,
  hint,
  error,
  onChange,
}: {
  label: string;
  name: string;
  value: string;
  choices: Choice[];
  disabled: boolean;
  hint: string;
  error?: string;
  onChange: (value: string) => void;
}) {
  return (
    <Field label={label} error={error} hint={hint}>
      {(control) => (
        <Select
          name={name}
          items={choices}
          value={value}
          disabled={disabled}
          onValueChange={(selected) => selected && onChange(selected)}
        >
          <SelectTrigger {...control} className="min-h-10 w-full min-w-0">
            <SelectValue />
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            <SelectGroup>
              {choices.map((choice) => (
                <SelectItem key={choice.value} value={choice.value} disabled={choice.disabled}>
                  {choice.label}
                </SelectItem>
              ))}
            </SelectGroup>
          </SelectContent>
        </Select>
      )}
    </Field>
  );
}
