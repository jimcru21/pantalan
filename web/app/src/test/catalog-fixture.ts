import type { Catalog } from "../api/generated/httpapi";

export const vaultwardenCatalog: Catalog = {
  repository: "jimcru21/pantalan-templates",
  tag: "catalog-v1.2.3",
  sha256: "a".repeat(64),
  templates: [
    {
      slug: "vaultwarden",
      name: "Vaultwarden",
      category: "Security",
      description: "A self-hosted password manager.",
      icon_svg:
        '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle cx="8" cy="8" r="6"/></svg>',
      icon_attribution: "Vaultwarden contributors",
      icon_license: "MIT",
      guide_markdown: "Getting started",
    },
  ],
};
