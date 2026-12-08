import { useNavigate, useParams } from "react-router";
import { useCreateApp } from "@/api/app-mutations";
import { AppForm, newApp } from "@/apps/AppForm";
import { Page } from "@/shell/Page";

/** The create form, for an App in the Project the address names. A created App opens on its own page. */
export function NewAppPage() {
  const { projectId = "" } = useParams();
  const create = useCreateApp();
  const navigate = useNavigate();
  const projectPath = `/projects/${encodeURIComponent(projectId)}`;

  return (
    <Page title="New App" up={{ to: projectPath, label: "Back to the Project" }}>
      <AppForm
        initial={{ ...newApp, project_id: projectId }}
        submitLabel="Create App"
        cancelTo={projectPath}
        onSubmit={(settings) =>
          create
            .mutateAsync(settings)
            .then((app) => navigate(`/apps/${encodeURIComponent(app.id)}`))
        }
        error={create.error}
        pending={create.isPending}
      />
    </Page>
  );
}
