import { useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Input } from "@ui-sdk/react/input";
import { Textarea } from "@ui-sdk/react/textarea";
import { request } from "@/api/client";
import { NodeReady, NodeRoleApp, PantalanSSHKeyID } from "@/api/generated/domain";
import type { ReenrollNodeRequest } from "@/api/generated/httpapi";
import type { RecoveryNodeInspection } from "@/api/generated/service";
import { useNodeDetail } from "@/api/nodes";
import { recoveryPath } from "@/api/paths";
import { refreshRecovery } from "@/api/recovery";
import { useSSHKeys } from "@/api/ssh-keys";
import { Dialog, type DialogParts } from "@/components/dialog";
import {
  buttonClass,
  errorsFor,
  Field,
  focusFieldOf,
  FormAlert,
  inputClass,
} from "@/components/form";
import { ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { Button } from "@/components/ui/button";

interface Props {
  node: RecoveryNodeInspection;
  disabled: boolean;
}

export function ReenrollNode({ node, disabled }: Props) {
  if (node.state !== NodeReady) return null;
  return (
    <div>
      <Dialog
        label="Re-enroll Node"
        openerLabel={`Re-enroll Node ${node.node_id}`}
        openerClass={buttonClass.dangerSmall}
        openerDisabled={disabled}
        width="lg"
        described
        lazy
      >
        {(parts) => <ReenrollForm {...parts} node={node} disabled={disabled} />}
      </Dialog>
    </div>
  );
}

function ReenrollForm({ node, disabled, titleId, descriptionId, close }: Props & DialogParts) {
  const client = useQueryClient();
  const detail = useNodeDetail(node.node_id);
  const keys = useSSHKeys();
  const [selected, setKey] = useState<string>();
  const key =
    selected ?? (keys.data?.some((k) => k.id === PantalanSSHKeyID) ? PantalanSSHKeyID : "");
  const change = useMutation({
    mutationFn: (json: ReenrollNodeRequest) =>
      request<void>(`${recoveryPath}/nodes/${encodeURIComponent(node.node_id)}/reenroll`, {
        method: "POST",
        json,
      }),
    gcTime: 0,
    onSettled: () => refreshRecovery(client),
  });
  const { byField, other } = errorsFor(change.error, [
    "agent_address",
    "host_key",
    "ssh_key_id",
    "private_key",
  ]);
  const n = detail.data;
  return (
    <form
      className="grid gap-4 p-5 wrap-anywhere"
      onSubmit={(event) => {
        event.preventDefault();
        if (disabled || change.isPending) return;
        const form = event.currentTarget;
        const data = new FormData(form);
        change.mutate(
          {
            agent_address: String(data.get("agent_address")).trim(),
            host_key: String(data.get("host_key")).trim(),
            ...(key ? { ssh_key_id: key } : { private_key: String(data.get("private_key")) }),
          },
          { onSuccess: close, onError: (error) => focusFieldOf(form, error) },
        );
      }}
    >
      <h2 id={titleId} className="m-0 text-xl font-semibold">
        Re-enroll Node <code className="font-mono text-code">{node.node_id}</code>
      </h2>
      <p className="m-0" id={descriptionId}>
        Only continue if the surviving Node’s secret or Dashboard key pin no longer matches.
        Pantalan replaces both and restarts the Node agent. Containers and data stay in place.
      </p>
      {node.role === NodeRoleApp && (
        <p className="m-0 text-warn">
          Restarting clears the agent’s in-memory routes. Traffic may stop until you review the
          workloads and publish routes again.
        </p>
      )}
      {other && <FormAlert>{other}</FormAlert>}
      {detail.error ? (
        <ReadError query={detail} what="the registered SSH address" inline />
      ) : !n || keys.isPending ? (
        <Loading what="the registered SSH address and keys" />
      ) : (
        <>
          <p className="m-0">
            Registered SSH endpoint:{" "}
            <code className="font-mono text-code">
              {n.ssh_user}@{n.address}:{n.ssh_port}
            </code>
          </p>
          <Field
            label="SSH host key fingerprint"
            hint={
              <>
                From the surviving Node’s trusted console, run{" "}
                <code className="font-mono text-code">
                  ssh-keygen -lf /etc/ssh/ssh_host_ecdsa_key.pub
                </code>{" "}
                or check the negotiated host key. Paste the SHA256: fingerprint.
              </>
            }
            error={byField.host_key}
          >
            {(c) => (
              <Input
                {...c}
                name="host_key"
                required
                autoComplete="off"
                spellCheck={false}
                className={inputClass}
              />
            )}
          </Field>
          <Field label="Sign in with" error={byField.ssh_key_id}>
            {(c) => (
              <select
                {...c}
                name="ssh_key_id"
                value={key}
                onChange={(e) => setKey(e.target.value)}
                className={inputClass}
              >
                {keys.data?.map((k) => (
                  <option key={k.id} value={k.id}>
                    {k.name}
                  </option>
                ))}
                <option value="">Paste a private key for this request only</option>
              </select>
            )}
          </Field>
          {keys.error && <ReadError query={keys} what="the saved SSH keys" inline />}
          {!key && (
            <Field label="Private key without a passphrase" error={byField.private_key}>
              {(c) => (
                <Textarea
                  {...c}
                  name="private_key"
                  required
                  data-agent-secret
                  autoComplete="off"
                  spellCheck={false}
                  rows={4}
                  className={inputClass}
                />
              )}
            </Field>
          )}
          <Field
            label="Replacement Dashboard address"
            hint="Enter the host and port the agent can reach, such as 203.0.113.7:8443."
            error={byField.agent_address}
          >
            {(c) => (
              <Input
                {...c}
                name="agent_address"
                required
                autoComplete="off"
                spellCheck={false}
                className={inputClass}
              />
            )}
          </Field>
        </>
      )}
      <div className="flex flex-wrap justify-end gap-2">
        <Button type="button" variant="secondary" onClick={close}>
          {change.isPending ? "Close" : "Cancel"}
        </Button>
        <Button
          type="submit"
          variant="dangerConfirm"
          data-agent-confirm={`Replaces trust and restarts the Node agent on ${node.node_id}`}
          disabled={disabled || !n || !!detail.error || keys.isPending || change.isPending}
        >
          {change.isPending ? "Waiting for the Node agent…" : "Replace trust and restart agent"}
        </Button>
      </div>
    </form>
  );
}
