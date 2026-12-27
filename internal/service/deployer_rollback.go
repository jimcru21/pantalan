package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/pantalan/pantalan/internal/domain"
)

// Rollback queues a successful Git Deployment's exact image, using the App's
// current runtime settings without fetching or changing its configured Source.
func (d *Deployer) Rollback(ctx context.Context, appID, deploymentID string) (domain.Deployment, error) {
	d.starting.RLock()
	defer d.starting.RUnlock()
	app, err := d.deploymentApp(ctx, appID, false)
	if err != nil {
		return domain.Deployment{}, err
	}
	target, err := d.appDeployment(ctx, appID, deploymentID)
	if err != nil {
		return domain.Deployment{}, err
	}
	if (target.BuildType != domain.BuildDockerfile && target.BuildType != domain.BuildRailpack) ||
		(target.Status != domain.DeploymentLive && target.Status != domain.DeploymentSuperseded) {
		return domain.Deployment{}, fmt.Errorf("%w: select a successful Git Deployment to roll back to", domain.ErrConflict)
	}
	id := target.ImageID
	if !fullLocalImageID.MatchString(id) {
		unknown := fmt.Errorf("%w: Deployment %s has no verified image ID and its original container is not available on the current App Node", domain.ErrConflict, target.ID)
		if target.ContainerID == "" || recoveryNodeID(target.NodeID) != recoveryNodeID(app.NodeID) {
			return domain.Deployment{}, unknown
		}
		rt, err := d.runtimeOn(ctx, app.NodeID)
		if err != nil {
			return domain.Deployment{}, fmt.Errorf("reach the current App Node to verify the original container: %w", err)
		}
		id, err = rt.ContainerImageID(ctx, target.ContainerID)
		if errors.Is(err, domain.ErrNotFound) {
			return domain.Deployment{}, unknown
		}
		if err != nil {
			return domain.Deployment{}, fmt.Errorf("verify the original container: %w", err)
		}
		if !fullLocalImageID.MatchString(id) {
			return domain.Deployment{}, unknown
		}
		if err := d.deps.Deployments.RememberDeploymentImage(ctx, target.ID, id, d.now().UTC()); err != nil {
			return domain.Deployment{}, fmt.Errorf("record the original container's image ID: %w", err)
		}
	}
	registryImage := target.RegistryImage
	if registryImage == "" && target.Image == localImage(appID, target.ID) {
		// Legacy builds may have been pushed under their original Deployment tag.
		registryImage = target.Image
	}
	return d.enqueue(ctx, domain.Deployment{
		AppID: appID, Ref: target.Ref, Commit: target.Commit, RollbackOf: target.ID,
		ImageID: id, RegistryImage: registryImage, HTTPHealthCheck: app.HealthCheck(),
		BuildType: target.BuildType, RepoURL: target.RepoURL,
		DockerfilePath: target.DockerfilePath, DockerContext: target.DockerContext, BuildStage: target.BuildStage,
	})
}

func deploymentStartImage(dep domain.Deployment) string {
	if dep.RollbackOf != "" {
		return dep.ImageID
	}
	return dep.Image
}

func (d *Deployer) restoreGitImage(ctx context.Context, dep *domain.Deployment, node domain.Node, rt Runtime, logs io.Writer, turns *DeploymentTurns) error {
	if err := turns.AppNode(ctx, node); err != nil {
		return err
	}
	fmt.Fprintf(logs, "==> rolling back to Deployment %s (image %s); no Source fetch or build\n", dep.RollbackOf, dep.ImageID)
	id, err := rt.ImageID(ctx, dep.ImageID)
	if err == nil {
		if id != dep.ImageID {
			return fmt.Errorf("the Local rollback image does not match: expected %s, got %s", dep.ImageID, id)
		}
		// An extra tag can prevent Docker from deleting this image by ID later.
		dep.Image = id
		fmt.Fprintln(logs, "==> using the exact image on the current App Node")
		return nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("inspect the rollback image on the current App Node: %w", err)
	}
	fmt.Fprintln(logs, "==> the exact image is missing on the current App Node")
	if d.deps.RecoverGitImage == nil {
		return fmt.Errorf("the rollback image is unavailable; choose another Deployment or explicitly redeploy the commit")
	}
	refs, err := d.deps.Deployments.GitImageRegistryRefs(ctx, dep.AppID, dep.ImageID)
	if err != nil {
		return fmt.Errorf("find registry references for the rollback image: %w", err)
	}
	if ref := dep.RegistryImage; ref != "" {
		refs = slices.DeleteFunc(refs, func(candidate string) bool { return candidate == ref })
		refs = slices.Insert(refs, 0, ref)
	}
	if len(refs) == 0 {
		return fmt.Errorf("the rollback image is unavailable; choose another Deployment or explicitly redeploy the commit")
	}
	dep.Image = localImage(dep.AppID, dep.ID)
	req := BuildRequest{AppID: dep.AppID, Image: dep.Image, Logs: logs, Node: node, Runtime: rt, turns: turns}
	if err := d.deps.RecoverGitImage(ctx, req, refs, func(ref string) error {
		id, err := rt.ImageID(ctx, dep.Image)
		if err == nil && id == dep.ImageID {
			dep.RegistryImage = ref
			fmt.Fprintln(logs, "==> verified the recovered image on the current App Node")
			return nil
		}
		if rmErr := rt.RemoveImage(context.WithoutCancel(ctx), dep.Image); rmErr != nil && !errors.Is(rmErr, domain.ErrNotFound) {
			fmt.Fprintf(logs, "==> could not remove the unverified rollback image tag: %v\n", rmErr)
		}
		if err != nil {
			return fmt.Errorf("could not verify the recovered rollback image: %w", err)
		}
		return fmt.Errorf("the recovered rollback image does not match: expected %s, got %s", dep.ImageID, id)
	}); err != nil {
		return fmt.Errorf("the rollback image is unavailable: %w; choose another Deployment or explicitly redeploy the commit", err)
	}
	return nil
}
