import { NodeRoleApp, NodeRoleBuild } from "@/api/generated/domain";

export const nodeRoles: Record<string, string> = {
  [NodeRoleApp]: "App Node",
  [NodeRoleBuild]: "Build Node",
};
