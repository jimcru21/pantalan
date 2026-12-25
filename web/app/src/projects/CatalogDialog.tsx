import { useEffect, useRef } from "react";
import { useCatalog, useRefreshCatalog } from "@/api/catalog";
import { ApiError } from "@/api/client";
import { Modal } from "@/components/dialog";
import { FormAlert } from "@/components/form";
import { Loading } from "@/components/spinner";
import { Button } from "@/components/ui/button";
import { CatalogBrowser } from "@/projects/CatalogBrowser";

export function CatalogDialog({
  projectId,
  open,
  onClose,
}: {
  projectId: string;
  open: boolean;
  onClose: () => void;
}) {
  const cached = useCatalog(open);
  const refresh = useRefreshCatalog();
  const { mutate, isRefreshing } = refresh;
  const started = useRef(false);
  const catalog = cached.data;
  const confirmedAbsent = catalog === null && cached.isSuccess && cached.fetchStatus === "idle";
  useEffect(() => {
    if (open && confirmedAbsent && !started.current && !isRefreshing) {
      started.current = true;
      mutate();
    }
  }, [open, confirmedAbsent, isRefreshing, mutate]);

  const error = catalog ? refresh.error : (cached.error ?? refresh.error);
  const errorDetail = error instanceof ApiError ? error.message : "Pantalan did not answer.";
  const changed = refresh.data?.changed;
  const templateList = catalog?.templates;
  return (
    <Modal open={open} onClose={onClose} width="lg" lazy>
      {({ titleId, close }) => (
        <div className="grid max-h-[inherit] grid-rows-[auto_minmax(0,1fr)] gap-4 p-5">
          <div className="grid gap-4">
            <div className="flex items-center justify-between gap-3">
              <h2 id={titleId} className="m-0 text-xl font-semibold">
                Templates
              </h2>
              <Button variant="secondary" onClick={close}>
                Close
              </Button>
            </div>
            {catalog && (
              <div className="grid gap-2 wrap-anywhere">
                <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
                  <Button
                    variant="secondary"
                    disabled={isRefreshing}
                    focusableWhenDisabled
                    onClick={() => mutate()}
                  >
                    Refresh
                  </Button>
                  <p role="status" className="m-0 text-meta text-muted-foreground">
                    {isRefreshing
                      ? "Checking for Catalog updates…"
                      : changed === true
                        ? "Catalog updated."
                        : changed === false
                          ? "The Catalog is already current."
                          : null}
                  </p>
                </div>
                {!isRefreshing && refresh.error && (
                  <FormAlert>
                    Refresh failed: {errorDetail}. Showing the last verified Catalog.
                  </FormAlert>
                )}
              </div>
            )}
          </div>
          <div className="overflow-y-auto wrap-anywhere">
            {templateList ? (
              <CatalogBrowser projectId={projectId} templates={templateList} />
            ) : error && !cached.isFetching && !isRefreshing ? (
              <div className="grid justify-items-start gap-3">
                <FormAlert>Catalog unavailable: {errorDetail}</FormAlert>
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
