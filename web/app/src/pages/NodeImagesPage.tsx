import { useParams } from "react-router";
import { isNotFound } from "@/api/apps";
import { LocalImageContainer, LocalImageDeployment } from "@/api/generated/domain";
import { useNodeImages } from "@/api/nodes";
import { Table, Td } from "@/components/panel";
import { ReadError } from "@/components/read-error";
import { Loading } from "@/components/spinner";
import { formatBytes } from "@/lib/format";
import { NotFoundPage, Page } from "@/shell/Page";

const back = { to: "/nodes", label: "Back to Nodes" };
const reasons = {
  [LocalImageContainer]: "Referenced by a container",
  [LocalImageDeployment]: "Needed by a Deployment",
};

export function NodeImagesPage() {
  const { nodeId = "" } = useParams();
  const images = useNodeImages(nodeId);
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
        images.data && (
          <p className="m-0 text-meta text-muted-foreground">{images.data.node_name}</p>
        )
      }
    >
      <ReadError query={images} what="Local images" inline />
      {!images.data && !images.error && <Loading what="Local images" />}
      {images.data && !images.error && (
        <Table
          label="Local images"
          stack="container"
          head={["Image ID", "Tags", { label: "Image size", num: true }, "Deletion eligibility"]}
          empty={images.data.images.length === 0 && "No Local images on this Node."}
        >
          {images.data.images.map((image) => (
            <tr key={image.id}>
              <Td mono className="max-w-[40ch] whitespace-normal [overflow-wrap:anywhere]">
                {image.id}
              </Td>
              <Td className="max-w-[48ch] whitespace-normal [overflow-wrap:anywhere]">
                {image.tags.length ? (
                  <ul className="m-0 list-none p-0 font-mono text-code">
                    {image.tags.map((tag) => (
                      <li key={tag}>{tag}</li>
                    ))}
                  </ul>
                ) : (
                  <span className="text-muted-foreground">Untagged</span>
                )}
              </Td>
              <Td num>
                <span className="mr-1 text-muted-foreground @min-[36rem]:hidden">Image size</span>
                {formatBytes(image.size_bytes)}
              </Td>
              <Td>{image.blocked_by ? reasons[image.blocked_by] : "Eligible"}</Td>
            </tr>
          ))}
        </Table>
      )}
    </Page>
  );
}
