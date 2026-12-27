import { useRef, useState } from "react";
import { useParams } from "react-router";
import { isNotFound } from "@/api/apps";
import {
  LocalImageContainer,
  LocalImageDeployment,
  LocalImageMount,
  type LocalImage,
} from "@/api/generated/domain";
import { useDeleteLocalImage, useNodeImages } from "@/api/nodes";
import { Modal } from "@/components/dialog";
import { FormAlert } from "@/components/form";
import { Table, Td } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Loading, Spinner } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import { formatBytes } from "@/lib/format";
import { NotFoundPage, Page } from "@/shell/Page";

const back = { to: "/nodes", label: "Back to Nodes" };
const reasons = {
  [LocalImageContainer]: "Referenced by a container",
  [LocalImageMount]: "Docker cannot identify which image a container mounts",
  [LocalImageDeployment]: "Needed by a Deployment",
};

export function NodeImagesPage() {
  const { nodeId = "" } = useParams();
  return <NodeImages key={nodeId} nodeId={nodeId} />;
}

function NodeImages({ nodeId }: { nodeId: string }) {
  const images = useNodeImages(nodeId);
  const remove = useDeleteLocalImage(nodeId);
  const [confirm, setConfirm] = useState<{ image: LocalImage; nodeName: string }>();
  const opener = useRef<HTMLElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const inventory = images.data;
  if (isNotFound(images.error)) {
    return (
      <NotFoundPage title="Node not found" back={back}>
        This Node may have been removed.
      </NotFoundPage>
    );
  }
  return (
    <Page
      title="Images"
      up={back}
      meta={
        inventory && <p className="m-0 text-meta text-muted-foreground">{inventory.node_name}</p>
      }
    >
      <ReadError query={images} what="Local images" inline />
      {!confirm && remove.error && <FormAlert>{remove.error.message}</FormAlert>}
      {!inventory && !images.error && <Loading what="Local images" layout="rows" />}
      {inventory && !images.error && (
        <Table
          label="Local images"
          stack="container"
          head={["Image ID", "Tags", { label: "Image size", num: true }, "Deletion eligibility"]}
          empty={inventory.images.length === 0 && "No Local images on this Node."}
        >
          {inventory.images.map((image) => (
            <tr key={image.id}>
              <Td mono className="max-w-[40ch] whitespace-normal [overflow-wrap:anywhere]">
                {image.id}
              </Td>
              <Td className="max-w-[48ch] whitespace-normal [overflow-wrap:anywhere]">
                <ImageTags tags={image.tags} />
              </Td>
              <Td num>
                <span className="mr-1 text-muted-foreground @min-[36rem]:hidden">Image size</span>
                {formatBytes(image.size_bytes)}
              </Td>
              <Td>
                {image.image_retained && (
                  <span className="block text-muted-foreground">Retained for rollback</span>
                )}
                {image.blocked_by ? (
                  reasons[image.blocked_by]
                ) : (
                  <div className="flex items-center justify-between gap-3">
                    Eligible
                    <Button
                      variant="dangerSmall"
                      aria-label={`Delete image ${image.id}`}
                      disabled={remove.isPending}
                      onClick={(event) => {
                        opener.current = event.currentTarget;
                        remove.reset();
                        setConfirm({ image, nodeName: inventory.node_name });
                      }}
                    >
                      Delete
                    </Button>
                  </div>
                )}
              </Td>
            </tr>
          ))}
        </Table>
      )}
      <Modal
        open={confirm !== undefined}
        onClose={() => {
          setConfirm(undefined);
          (opener.current?.isConnected && !remove.isPending
            ? opener.current
            : document.getElementById("main")
          )?.focus();
        }}
        initialFocus={cancel}
        width="lg"
        described
        lazy
      >
        {({ titleId, descriptionId, close }) =>
          confirm && (
            <div className="grid gap-4 p-5">
              <h2 id={titleId} className="m-0 text-base font-semibold">
                Delete Local image?
              </h2>
              <p id={descriptionId} className="m-0 text-meta">
                Delete this image and its listed tags from this Node only.
                {confirm.image.image_retained &&
                  " This removes the retained copy and may make rollback to this image unavailable."}
              </p>
              <dl className="m-0 grid gap-2 text-meta [overflow-wrap:anywhere]">
                <dt className="font-semibold">Node</dt>
                <dd className="m-0">{confirm.nodeName}</dd>
                <dt className="font-semibold">Image ID</dt>
                <dd className="m-0 font-mono text-code">{confirm.image.id}</dd>
                <dt className="font-semibold">Tags</dt>
                <dd className="m-0">
                  <ImageTags tags={confirm.image.tags} />
                </dd>
              </dl>
              {remove.error && <FormAlert>{remove.error.message}</FormAlert>}
              <div className="flex flex-wrap justify-end gap-2">
                <Button ref={cancel} variant="secondary" onClick={close}>
                  {remove.error ? "Close" : "Cancel"}
                </Button>
                <Button
                  variant="dangerConfirm"
                  data-agent-confirm={
                    confirm.image.image_retained
                      ? `Deletes the retained image ${confirm.image.id} from ${confirm.nodeName}; rollback may become unavailable`
                      : `Deletes image ${confirm.image.id} from ${confirm.nodeName}`
                  }
                  disabled={remove.isPending || remove.isError}
                  onClick={() =>
                    remove.mutate(
                      {
                        id: confirm.image.id,
                        tags: confirm.image.tags,
                        allow_rollback_loss: confirm.image.image_retained || undefined,
                      },
                      { onSuccess: close },
                    )
                  }
                >
                  {remove.isPending && <Spinner />}
                  {remove.isPending ? "Deleting…" : "Delete Local image"}
                </Button>
              </div>
            </div>
          )
        }
      </Modal>
    </Page>
  );
}

function ImageTags({ tags }: { tags: string[] }) {
  return tags.length ? (
    <ul className="m-0 list-none p-0 font-mono text-code">
      {tags.map((tag) => (
        <li key={tag}>{tag}</li>
      ))}
    </ul>
  ) : (
    <span className="text-muted-foreground">Untagged</span>
  );
}
