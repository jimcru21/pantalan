import { useAppNodeCapacity } from "@/api/nodes";
import { Overcommit } from "@/components/overcommit";
import { formatBytes } from "@/lib/format";

export function SelectedNodeCapacity({ nodeId, bytes = 0 }: { nodeId: string; bytes?: number }) {
  const capacity = useAppNodeCapacity(nodeId);
  if (!nodeId) return null;
  const node = capacity.data;
  return (
    <div className="grid gap-1.5">
      <p className="m-0 text-meta text-muted-foreground" role="status">
        {node ? (
          <>
            {node.cpus} CPU · {formatBytes(node.memory)} of memory ·{" "}
            {formatBytes(node.committed_memory)} committed
          </>
        ) : capacity.isError ? (
          "Couldn't read this App Node's capacity."
        ) : (
          "Reading App Node capacity…"
        )}
      </p>
      <Overcommit node={node} bytes={bytes} />
    </div>
  );
}
