import { useRef } from "react";
import {
  AuthorityCloudflareOriginCA,
  AuthorityLetsEncrypt,
  AuthorityLetsEncryptStaging,
  AuthorityNone,
  CloudflareSSLEdit,
} from "@/api/generated/domain";
import { Modal } from "@/components/dialog";
import { Button } from "@/components/ui/button";
import { zoneOf } from "@/dns/zone";

export const certificateAuthorities = [
  { value: AuthorityNone, label: "None" },
  { value: AuthorityLetsEncrypt, label: "Let's Encrypt" },
  { value: AuthorityLetsEncryptStaging, label: "Let's Encrypt staging" },
  { value: AuthorityCloudflareOriginCA, label: "Cloudflare Origin CA" },
];

export function originCAUnavailable(
  connection: { zones: { name: string }[]; missing_permissions: string[] } | null | undefined,
  hostname: string,
) {
  if (!zoneOf(connection?.zones ?? [], hostname))
    return "needs a Cloudflare Connection that sees its zone";
  if (connection?.missing_permissions.includes(CloudflareSSLEdit))
    return "the Cloudflare token lacks SSL and Certificates Edit";
  return "";
}

export function ConfirmDNSReplacement({
  conflict,
  onClose,
  onAnswer,
}: {
  conflict?: { hostname: string; message: string };
  onClose: () => void;
  onAnswer: (replace: boolean) => void;
}) {
  const cancel = useRef<HTMLButtonElement>(null);
  return (
    <Modal open={!!conflict} onClose={onClose} width="sm" described lazy initialFocus={cancel}>
      {({ titleId, descriptionId, close }) => (
        <div className="grid gap-4 p-5">
          <h2 id={titleId} className="m-0 text-base font-semibold">
            Replace the DNS record of{" "}
            <span className="font-mono">{conflict?.hostname.trim().toLowerCase()}</span>?
          </h2>
          <p id={descriptionId} className="m-0 text-meta">
            {conflict?.message} Pantalan can replace it with its own{" "}
            <span className="font-mono">A</span> record at the Public IP of the App Node, or you
            keep it and set the record by hand.
          </p>
          <div className="flex flex-wrap justify-end gap-2">
            <Button ref={cancel} type="button" variant="secondary" onClick={close}>
              Cancel
            </Button>
            <Button
              type="button"
              variant="secondary"
              onClick={() => {
                close();
                onAnswer(false);
              }}
            >
              Keep it
            </Button>
            <Button
              type="button"
              variant="dangerConfirm"
              data-agent-confirm={`Replaces the conflicting DNS records for ${conflict?.hostname}.`}
              onClick={() => {
                close();
                onAnswer(true);
              }}
            >
              Replace it
            </Button>
          </div>
        </div>
      )}
    </Modal>
  );
}
