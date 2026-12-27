package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// DockerInventory is what one engine reports about its images and the
// immutable image IDs referenced by containers in any state.
type DockerInventory struct {
	Images               []DockerImage
	Used                 map[string]bool
	ContainerImages      map[string]string // exact container ID -> immutable image ID
	UnresolvedImageMount bool              // Docker cannot identify the mounted image by immutable ID
}

type DockerImage struct {
	ID                    string `json:"Id"`
	RepoTags, RepoDigests []string
	Size                  int64
	Containers            int
}

type ImageDocker interface {
	ReadLocalImages(context.Context) (DockerInventory, error)
	ContainerImageID(context.Context, string) (string, error)
	RemoveLocalImage(context.Context, string) error
}

type LinkedImageDocker func(func(context.Context) (io.ReadWriteCloser, error)) ImageDocker

// ImageDockerOnLink pins the inspection and removal to one Node agent link.
func (s *NodeService) ImageDockerOnLink(id string, open LinkedImageDocker) (ImageDocker, error) {
	link, err := s.link(id)
	if err != nil {
		return nil, err
	}
	return linkedImageEngine{open(link.DialDocker), link.Done()}, nil
}

type linkedImageEngine struct {
	ImageDocker
	done <-chan struct{}
}

func (d linkedImageEngine) linkError(err error) error {
	if err != nil {
		select {
		case <-d.done:
			return ErrNotConnected
		default:
		}
	}
	return err
}

func (d linkedImageEngine) ReadLocalImages(ctx context.Context) (DockerInventory, error) {
	out, err := d.ImageDocker.ReadLocalImages(ctx)
	return out, d.linkError(err)
}

func (d linkedImageEngine) ContainerImageID(ctx context.Context, container string) (string, error) {
	id, err := d.ImageDocker.ContainerImageID(ctx, container)
	return id, d.linkError(err)
}

func (d linkedImageEngine) RemoveLocalImage(ctx context.Context, id string) error {
	return d.linkError(d.ImageDocker.RemoveLocalImage(ctx, id))
}

func (s *NodeService) imageDocker(appNodes *AppNodes, linked LinkedImageDocker, n domain.Node) (ImageDocker, error) {
	if n.Role == domain.NodeRoleBuild {
		return s.ImageDockerOnLink(n.ID, linked)
	}
	node, err := appNodes.Reach(n.ID)
	if err != nil {
		return nil, err
	}
	docker, err := node.Docker()
	if err != nil {
		return nil, err
	}
	if docker.ImageDocker == nil {
		return nil, errors.New("no Docker image adapter")
	}
	return docker.ImageDocker()
}

// LocalImages reads only the selected Node, through the App Node seam for
// App Nodes and the Node agent's Docker link for the Build Node.
func (s *NodeService) LocalImages(ctx context.Context, appNodes *AppNodes, linked LinkedImageDocker, id string) (domain.LocalImageInventory, error) {
	n, err := s.Get(ctx, id)
	if err != nil {
		return domain.LocalImageInventory{}, err
	}
	docker, err := s.imageDocker(appNodes, linked, n)
	if err != nil {
		return domain.LocalImageInventory{}, imageEngineError(n, err)
	}
	images, _, err := s.localImages(ctx, docker, id)
	if err != nil {
		return domain.LocalImageInventory{}, imageEngineError(n, err)
	}
	return domain.LocalImageInventory{NodeName: n.Name, Images: images}, nil
}

func (s *NodeService) localImages(ctx context.Context, docker ImageDocker, id string) ([]domain.LocalImage, DockerInventory, error) {
	needed := s.turns.neededImages(id)
	snapshot, err := docker.ReadLocalImages(ctx)
	if err != nil {
		return nil, DockerInventory{}, err
	}
	if current := s.turns.neededImages(id); needed == nil {
		needed = current
	} else {
		maps.Copy(needed, current)
	}
	images := make([]domain.LocalImage, 0, len(snapshot.Images))
	byID := make(map[string]int, len(snapshot.Images))
	for _, row := range snapshot.Images {
		idx, found := byID[row.ID]
		if !found {
			idx = len(images)
			byID[row.ID] = idx
			images = append(images, domain.LocalImage{ID: row.ID, SizeBytes: row.Size, Tags: []string{}})
		}
		image := &images[idx]
		for _, tag := range row.RepoTags {
			if tag != "<none>:<none>" && !strings.Contains(tag, "@") {
				image.Tags = append(image.Tags, tag)
			}
		}
		switch {
		case snapshot.Used[image.ID] || row.Containers > 0:
			image.BlockedBy = domain.LocalImageContainer
		case image.BlockedBy == "" && snapshot.UnresolvedImageMount:
			image.BlockedBy = domain.LocalImageMount
		case image.BlockedBy == "" && len(needed) != 0 && (needsImage(needed, row.RepoTags) || needsImage(needed, row.RepoDigests)):
			image.BlockedBy = domain.LocalImageDeployment
		}
	}
	for i := range images {
		slices.Sort(images[i].Tags)
		images[i].Tags = slices.Compact(images[i].Tags)
	}
	slices.SortFunc(images, func(a, b domain.LocalImage) int { return strings.Compare(a.ID, b.ID) })
	return images, snapshot, nil
}

var (
	fullLocalImageID      = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	ErrLocalImageBusy     = fmt.Errorf("%w: the Node is busy; try again when its work finishes", domain.ErrConflict)
	ErrLocalImageChanged  = fmt.Errorf("%w: the Local image or its tags changed; reload the inventory and confirm again", domain.ErrConflict)
	ErrLocalImageRetained = fmt.Errorf("%w: this Local image is retained for Git rollback; confirm the loss of rollback before deleting it", domain.ErrConflict)
	ErrLocalImageInUse    = fmt.Errorf("%w: the Local image is in use", domain.ErrConflict)
	ErrLocalImageDocker   = errors.New("Docker image operation failed")
)

// DeleteLocalImage rechecks the confirmation and usage on one engine while
// holding its Node turn. An optional check revalidates the caller's policy
// against the current image and Docker evidence before deletion; it must not acquire that turn.
func (s *NodeService) DeleteLocalImage(ctx context.Context, appNodes *AppNodes, linked LinkedImageDocker, nodeID, imageID string, tags []string, check func(domain.LocalImage, DockerInventory) error) error {
	return s.deleteLocalImage(ctx, appNodes, linked, nodeID, imageID, tags, check, nil)
}

func (s *NodeService) deleteLocalImage(ctx context.Context, appNodes *AppNodes, linked LinkedImageDocker, nodeID, imageID string, tags []string, check func(domain.LocalImage, DockerInventory) error, removed func() error) error {
	if !fullLocalImageID.MatchString(imageID) {
		return domain.InvalidField("image", "enter the full image ID from the inventory")
	}
	if tags == nil {
		return domain.InvalidField("tags", "confirm all tags, or use an empty array for an untagged image")
	}
	n, err := s.Get(ctx, nodeID)
	if err != nil {
		return err
	}
	release, ok := s.turns.tryAlone(n.ID)
	if !ok {
		return ErrLocalImageBusy
	}
	defer release()
	docker, err := s.imageDocker(appNodes, linked, n)
	if err != nil {
		return imageEngineError(n, err)
	}
	images, snapshot, err := s.localImages(ctx, docker, n.ID)
	if err != nil {
		return imageEngineError(n, err)
	}
	i := slices.IndexFunc(images, func(image domain.LocalImage) bool { return image.ID == imageID })
	confirmed := slices.Clone(tags)
	slices.Sort(confirmed)
	if i < 0 || !slices.Equal(images[i].Tags, slices.Compact(confirmed)) {
		return ErrLocalImageChanged
	}
	image := images[i]
	switch image.BlockedBy {
	case domain.LocalImageContainer:
		return fmt.Errorf("%w: referenced by a container", ErrLocalImageInUse)
	case domain.LocalImageMount:
		return fmt.Errorf("%w: Docker cannot identify which image a container mounts", ErrLocalImageInUse)
	case domain.LocalImageDeployment:
		return fmt.Errorf("%w: needed by a Deployment; try again when it finishes", ErrLocalImageInUse)
	}
	if check != nil {
		if err := check(image, snapshot); err != nil {
			return err
		}
	}
	if err := docker.RemoveLocalImage(ctx, imageID); err != nil {
		return imageEngineError(n, err)
	}
	if removed != nil {
		return removed()
	}
	return nil
}

func imageEngineError(n domain.Node, err error) error {
	if errors.Is(err, ErrNotConnected) {
		return fmt.Errorf("Node %s can't be reached: %w", cmp.Or(n.Name, n.ID), ErrNotConnected)
	}
	return fmt.Errorf("%w on %s: %w", ErrLocalImageDocker, n.Name, err)
}

func needsImage(needed map[string]int, refs []string) bool {
	return slices.ContainsFunc(refs, func(ref string) bool { return needed[imageReference(ref)] != 0 })
}

// imageReference equates Docker's familiar and fully qualified names, and
// treats a missing tag as latest unless the pull is pinned by digest.
func imageReference(ref string) string {
	name := domain.ImageName(ref)
	suffix := ref[len(name):]
	if _, digest, ok := strings.Cut(suffix, "@"); ok {
		suffix = "@" + digest
	} else if suffix == "" {
		suffix = ":latest"
	}
	switch domain.ImageRegistry(name) {
	case "":
		if !strings.Contains(name, "/") {
			name = "library/" + name
		}
		name = "docker.io/" + name
	case "index.docker.io":
		name = "docker.io/" + strings.TrimPrefix(name, "index.docker.io/")
	}
	if path, ok := strings.CutPrefix(name, "docker.io/"); ok && !strings.Contains(path, "/") {
		name = "docker.io/library/" + path
	}
	return name + suffix
}

func (t *Turns) needImage(node, ref string) func() {
	ref = imageReference(ref)
	t.mu.Lock()
	needed := t.images[node]
	if needed == nil {
		needed = map[string]int{}
		t.images[node] = needed
	}
	needed[ref]++
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		needed[ref]--
		if needed[ref] == 0 {
			delete(needed, ref)
		}
		if len(needed) == 0 {
			delete(t.images, node)
		}
	}
}

func (t *Turns) neededImages(node string) map[string]int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return maps.Clone(t.images[node])
}
