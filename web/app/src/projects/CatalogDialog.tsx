import { useEffect, useRef } from "react";
import { useCatalog, useRefreshCatalog } from "@/api/catalog";
import { ApiError } from "@/api/client";
import { Modal } from "@/components/dialog";
import { FormAlert } from "@/components/form";
import { Loading } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import { CatalogBrowser } from "@/projects/CatalogBrowser";

export function CatalogDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const cached = useCatalog(open);
  const refresh = useRefreshCatalog();
  const { mutate } = refresh;
  const started = useRef(false);
  const catalog = cached.data;
  useEffect(() => {
    if (open && catalog === null && !started.current) {
      started.current = true;
      mutate();
    }
  }, [open, catalog, mutate]);

  const error = cached.error ?? refresh.error;
  const templateList = catalog?.templates;
  return (
    <Modal open={open} onClose={onClose} width="lg" lazy>
      {({ titleId, close }) => (
        <div className="grid max-h-[inherit] grid-rows-[auto_minmax(0,1fr)] gap-4 p-5">
          <div className="flex items-center justify-between gap-3">
            <h2 id={titleId} className="m-0 text-base font-semibold">
              Templates
            </h2>
            <Button variant="secondary" onClick={close}>
              Close
            </Button>
          </div>
          <div className="overflow-y-auto wrap-anywhere">
            {templateList ? (
              <CatalogBrowser templates={templateList} />
            ) : error && !cached.isFetching && !refresh.isPending ? (
              <div className="grid justify-items-start gap-3">
                <FormAlert>
                  Catalog unavailable:{" "}
                  {error instanceof ApiError
                    ? error.message
                    : "Pantalan could not load the Catalog."}
                </FormAlert>
                <Button
                  variant="secondary"
                  onClick={() => {
                    if (cached.isError) void cached.refetch();
                    else mutate();
                  }}
                >
                  Refresh
                </Button>
              </div>
            ) : (
              <Loading what="the Catalog" />
            )}
          </div>
        </div>
      )}
    </Modal>
  );
}
