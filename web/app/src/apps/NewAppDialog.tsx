import { useState } from "react";
import { useNavigate } from "react-router";
import { useCreateApp } from "@/api/app-mutations";
import { BuildImage } from "@/api/generated/domain";
import { useNodes } from "@/api/nodes";
import { newApp } from "@/apps/AppFields";
import { AppForm } from "@/apps/AppForm";
import { Modal, type DialogParts } from "@/components/dialog";

/**
 * The Project's New App: a modal dialog holding the App form, for an App
 * in this Project, on the Docker image tab when `image`. A created App
 * opens on its own page. The form mounts only while the dialog is open,
 * so it starts empty each time, with no earlier error, and nothing it
 * needs (GitHub Connections, repos) is fetched until then.
 */
export function NewAppDialog({
  projectId,
  image,
  open,
  onClose,
}: {
  projectId: string;
  image: boolean;
  open: boolean;
  onClose: () => void;
}) {
  return (
    <Modal open={open} onClose={onClose} width="lg" lazy>
      {(parts) => <NewApp projectId={projectId} image={image} {...parts} />}
    </Modal>
  );
}

function NewApp({
  projectId,
  image,
  titleId,
  close,
  isOpen,
}: { projectId: string; image: boolean } & DialogParts) {
  const create = useCreateApp();
  const navigate = useNavigate();
  const nodes = useNodes();
  const options = nodes.data?.filter((node) => node.can_place_app) ?? [];
  const [chosen, choose] = useState("");
  const nodeId = chosen || (options.length === 1 ? (options[0]?.id ?? "") : "");
  const placeholder =
    nodes.error && !nodes.data
      ? "Couldn't read the App Nodes"
      : !nodes.data
        ? "Reading the App Nodes…"
        : options.length
          ? "Choose an App Node"
          : "No App Nodes can be reached";
  return (
    <div className="grid gap-4 p-5">
      <h2 id={titleId} className="m-0 text-base font-semibold">
        New App
      </h2>
      <AppForm
        bare
        initial={{ ...newApp, project_id: projectId, ...(image && { build_type: BuildImage }) }}
        submitLabel="Create App"
        placement={{ options, value: nodeId, onChange: choose, placeholder }}
        onCancel={close}
        onSubmit={(settings) =>
          create.mutateAsync({ ...settings, node_id: nodeId }).then((app) => {
            // Closed while creating: the Admin backed out, so stay; the App shows in the list.
            if (!isOpen()) return;
            close();
            void navigate(`/apps/${encodeURIComponent(app.id)}`);
          })
        }
        error={create.error}
        pending={create.isPending}
      />
    </div>
  );
}
