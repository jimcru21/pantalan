import { useId, useRef, useState } from "react";
import { Switch, SwitchThumb } from "@ui-sdk/react/switch";
import {
  DockerProtectionActive,
  DockerProtectionFailed,
  DockerProtectionOff,
  type Firewall,
  type PublishedPort,
  type PublishedPortException,
} from "@/api/generated/domain";
import { useChangeDockerProtection } from "@/api/nodes";
import { Modal } from "@/components/dialog";
import { buttonClass } from "@/components/form";
import { Alert, Panel, Table, Td } from "@/components/panel";
import { Spinner } from "@/components/spinner";
import { idle, pillClass, spinning } from "@/components/status-pill";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

const setting = "Block direct access to Docker-published ports";

export function DockerPublishedPorts({ nodeId, firewall }: { nodeId: string; firewall: Firewall }) {
  const {
    published_containers: containers,
    containers_error: error,
    docker_protection: protection,
  } = firewall;
  const change = useChangeDockerProtection(nodeId);
  const description = useId();
  const control = useRef<HTMLButtonElement>(null);
  const [disabling, setDisabling] = useState(false);
  const [grant, setGrant] = useState<{ name: string; exception: PublishedPortException }>();
  const grantOpener = useRef<HTMLElement>(null);
  if (!protection && !error && containers.length === 0) return null;

  const active = protection?.state === DockerProtectionActive;
  const canGrant =
    grant &&
    active &&
    !protection.exceptions.some((exception) => sameBinding(exception, grant.exception)) &&
    containers.some(
      ({ id, name, ports }) =>
        id === grant.exception.container_id &&
        name === grant.name &&
        ports.some((binding) => sameBinding({ container_id: id, binding }, grant.exception)),
    );
  const label = protection && protection.state.charAt(0).toUpperCase() + protection.state.slice(1);
  const tone = active
    ? "text-ok"
    : protection?.state === DockerProtectionFailed
      ? "text-destructive"
      : protection?.state === DockerProtectionOff
        ? idle
        : "text-warn";
  return (
    <Panel title="Ports Docker publishes">
      {protection && (
        <div className="grid gap-3 p-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <label className="flex items-center gap-3 font-semibold">
              <Switch
                ref={control}
                checked={protection.enabled}
                disabled={change.isPending}
                aria-describedby={description}
                onCheckedChange={(enabled, details) => {
                  details.cancel();
                  if (enabled) change.mutate({ enabled });
                  else setDisabling(true);
                }}
                className="inline-flex h-5 w-9 shrink-0 cursor-pointer items-center rounded-full bg-muted-foreground/60 p-0.5 focus-visible:ring-3 focus-visible:ring-ring disabled:cursor-default disabled:opacity-60 data-checked:bg-primary"
              >
                <SwitchThumb className="size-4 rounded-full bg-card transition-transform data-checked:translate-x-4 motion-reduce:transition-none" />
              </Switch>
              {setting}
            </label>
            <span role="status" className={cn(pillClass, change.isPending ? spinning : tone)}>
              {change.isPending ? (
                <>
                  <Spinner /> Applying…
                </>
              ) : (
                label
              )}
            </span>
          </div>
          <p id={description} className="m-0 max-w-[70ch]">
            {active
              ? "Remote connections to these bindings are blocked unless you allow a Published port exception. Host Firewall rules do not grant exceptions."
              : protection.enabled
                ? "Protection is enabled but not verified. Do not rely on it to block direct connections."
                : "Docker can forward these ports ahead of the Firewall. Turn on protection to block direct access without changing host Firewall rules."}
          </p>
          {protection.reason && <Alert>{protection.reason}</Alert>}
          {protection.enabled && !active && protection.state !== DockerProtectionOff && (
            <button
              type="button"
              className={cn(buttonClass.small, "justify-self-start")}
              disabled={change.isPending}
              onClick={() => change.mutate({ enabled: true })}
            >
              Verify protection again
            </button>
          )}
        </div>
      )}
      {error ? (
        <Alert>This Node's containers couldn't be read: {error}</Alert>
      ) : protection ? (
        <Table
          bare
          stack="container"
          label="Ports Docker publishes"
          head={["Container", "Published binding", "Published port exception"]}
          empty={containers.length === 0 && "No containers publish on non-loopback addresses."}
        >
          {containers.flatMap((container) =>
            container.ports.map((binding) => {
              const exception = container.id ? { container_id: container.id, binding } : undefined;
              const allowed =
                exception && protection.exceptions.some((e) => sameBinding(e, exception));
              const canChange =
                exception &&
                binding.address &&
                binding.container_port &&
                (binding.protocol === "tcp" || binding.protocol === "udp");
              const port = bindingLabel(binding);
              return (
                <tr key={`${container.id ?? container.name}:${port}`}>
                  <Td mono>{container.name}</Td>
                  <Td mono className="whitespace-normal">
                    {port}
                  </Td>
                  <Td>
                    {canChange && active ? (
                      <Button
                        variant={allowed ? "dangerSmall" : "small"}
                        disabled={change.isPending}
                        aria-label={`${allowed ? "Revoke direct access to" : "Allow direct access to"} ${container.name} ${port}`}
                        onClick={(event) => {
                          if (allowed) change.mutate({ exception, allow: false });
                          else {
                            grantOpener.current = event.currentTarget;
                            change.reset();
                            setGrant({ name: container.name, exception });
                          }
                        }}
                      >
                        {allowed ? "Revoke direct access" : "Allow direct access"}
                      </Button>
                    ) : allowed ? (
                      "Saved"
                    ) : (
                      "—"
                    )}
                  </Td>
                </tr>
              );
            }),
          )}
        </Table>
      ) : (
        <>
          <p className="m-0 max-w-[70ch] p-4">
            Docker can forward these containers' ports ahead of the Firewall, even when it denies
            the host port.
          </p>
          <Table
            bare
            label="Ports Docker publishes"
            head={["Container", { label: "Ports", num: true }]}
          >
            {containers.map((c) => (
              <tr key={c.name}>
                <Td mono>{c.name}</Td>
                <Td num mono className="whitespace-normal">
                  {c.ports.map(bindingLabel).join(", ")}
                </Td>
              </tr>
            ))}
          </Table>
        </>
      )}
      {change.error && !grant && <Alert>{change.error.message}</Alert>}
      <Modal
        open={!!grant}
        onClose={() => {
          setGrant(undefined);
          grantOpener.current?.focus();
        }}
        width="sm"
        described
        lazy
      >
        {({ titleId, descriptionId, close }) =>
          grant && (
            <div className="grid gap-4 p-5">
              <h2 id={titleId} className="m-0 text-sm font-semibold">
                Allow direct access to this binding?
              </h2>
              <div id={descriptionId} className="grid gap-2 text-meta">
                <p className="m-0 [overflow-wrap:anywhere]">
                  Container <span className="font-mono text-code">{grant.name}</span>, binding{" "}
                  <span className="font-mono text-code">
                    {bindingLabel(grant.exception.binding)}
                  </span>
                  .
                </p>
                <p className="m-0">
                  Pantalan will stop blocking direct remote connections to this binding. This
                  doesn’t change host Firewall rules or verify that outside connections can reach
                  it.
                </p>
              </div>
              {change.error ? (
                <Alert>{change.error.message}</Alert>
              ) : (
                !canGrant &&
                !change.isPending && (
                  <Alert>
                    This binding or its protection changed. Close this review and check the current
                    row.
                  </Alert>
                )
              )}
              <div className="flex flex-wrap justify-end gap-2">
                <Button variant="secondary" onClick={close}>
                  {change.isPending ? "Close" : "Cancel"}
                </Button>
                <Button
                  disabled={!canGrant || change.isPending}
                  data-agent-confirm={`Allows direct remote access through Pantalan’s protection for ${grant.name} ${bindingLabel(grant.exception.binding)}.`}
                  onClick={() =>
                    change.mutate({ exception: grant.exception, allow: true }, { onSuccess: close })
                  }
                >
                  {change.isPending && <Spinner />}Grant binding exception
                </Button>
              </div>
            </div>
          )
        }
      </Modal>
      <Modal
        open={disabling}
        described
        lazy
        width="md"
        onClose={() => {
          setDisabling(false);
          control.current?.focus();
        }}
      >
        {({ titleId, descriptionId, close }) => (
          <div className="grid gap-4 p-5">
            <h2 id={titleId} className="m-0 text-sm font-semibold">
              Turn off Docker published port protection?
            </h2>
            <p id={descriptionId} className="m-0 text-meta">
              Remote connections may reach Docker-published ports even if the host Firewall denies
              them.
            </p>
            {change.error && <Alert>{change.error.message}</Alert>}
            <div className="flex justify-end gap-2">
              <button type="button" onClick={close} className={buttonClass.secondary}>
                Cancel
              </button>
              <button
                type="button"
                disabled={change.isPending}
                onClick={() => change.mutate({ enabled: false }, { onSuccess: close })}
                className={buttonClass.dangerConfirm}
              >
                {change.isPending && <Spinner />}
                Turn off
              </button>
            </div>
          </div>
        )}
      </Modal>
    </Panel>
  );
}

function bindingLabel(p: PublishedPort) {
  const host = p.address?.includes(":") ? `[${p.address}]` : p.address;
  return `${host ? `${host}:` : ""}${p.port}/${p.protocol}${p.container_port ? ` → ${p.container_port}` : ""}`;
}

function sameBinding(a: PublishedPortException, b: PublishedPortException) {
  return (
    a.container_id === b.container_id &&
    a.binding.address === b.binding.address &&
    a.binding.port === b.binding.port &&
    a.binding.protocol === b.binding.protocol &&
    a.binding.container_port === b.binding.container_port
  );
}
