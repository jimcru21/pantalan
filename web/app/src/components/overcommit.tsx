import type { NodeCapacity } from "@/api/generated/domain";
import { formatBytes } from "@/lib/format";

/**
 * The warning, which doesn't block, that all Databases' Sizes and Apps'
 * memory Limits would add up to more memory than the Node has once a
 * Database or an App that has `current` bytes now gets `bytes`.
 */
export function Overcommit({
  node,
  bytes,
  current = 0,
}: {
  node?: NodeCapacity;
  bytes: number;
  current?: number;
}) {
  const total = (node?.committed_memory ?? 0) - current + bytes;
  if (!node || total <= node.memory) return null;
  return (
    <p className="m-0 rounded-md border border-amber-500/50 bg-amber-500/10 px-3 py-2 text-meta">
      All Databases and Apps together would get {formatBytes(total)}, more memory than this Node has
      ({formatBytes(node.memory)}). They may be killed when they use it all.
    </p>
  );
}
