package service

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// DockerInventory is what one engine reports about its images and the
// immutable image IDs referenced by containers in any state.
type DockerInventory struct {
	Images []DockerImage
	Used   map[string]bool
}

type DockerImage struct {
	ID                    string `json:"Id"`
	RepoTags, RepoDigests []string
	Size                  int64
	Containers            int
}

// LinkedImageReader reads inventory over a Node agent's Docker stream.
type LinkedImageReader func(context.Context, func(context.Context) (io.ReadWriteCloser, error)) (DockerInventory, error)

// ReadLinkedImages pins the inventory read to the selected Node's current link.
func (s *NodeService) ReadLinkedImages(ctx context.Context, id string, read LinkedImageReader) (DockerInventory, error) {
	link, err := s.link(id)
	if err != nil {
		return DockerInventory{}, err
	}
	out, err := read(ctx, link.DialDocker)
	if err != nil {
		select {
		case <-link.Done():
			return DockerInventory{}, fmt.Errorf("Node %s can't be reached: %w", id, ErrNotConnected)
		default:
		}
	}
	return out, err
}

// LocalImages reads only the selected Node, through the App Node seam for
// App Nodes and the Node agent's Docker link for the Build Node.
func (s *NodeService) LocalImages(ctx context.Context, appNodes *AppNodes, linked LinkedImageReader, id string) (domain.LocalImageInventory, error) {
	n, err := s.Get(ctx, id)
	if err != nil {
		return domain.LocalImageInventory{}, err
	}
	needed := s.turns.neededImages(id)
	var snapshot DockerInventory
	if n.Role == domain.NodeRoleBuild {
		snapshot, err = s.ReadLinkedImages(ctx, id, linked)
	} else {
		node, reachErr := appNodes.Reach(id)
		if reachErr != nil {
			return domain.LocalImageInventory{}, fmt.Errorf("the App Node %s can't be reached: %w", n.Name, reachErr)
		}
		docker, dockerErr := node.Docker()
		if dockerErr != nil {
			return domain.LocalImageInventory{}, dockerErr
		}
		if docker.ReadLocalImages == nil {
			return domain.LocalImageInventory{}, fmt.Errorf("no Docker inventory reader on %s", n.Name)
		}
		snapshot, err = docker.ReadLocalImages(ctx)
	}
	if err != nil {
		return domain.LocalImageInventory{}, fmt.Errorf("read Local images on %s: %w", n.Name, err)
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
		case image.BlockedBy == "" && len(needed) != 0 && (needsImage(needed, row.RepoTags) || needsImage(needed, row.RepoDigests)):
			image.BlockedBy = domain.LocalImageDeployment
		}
	}
	for i := range images {
		slices.Sort(images[i].Tags)
		images[i].Tags = slices.Compact(images[i].Tags)
	}
	slices.SortFunc(images, func(a, b domain.LocalImage) int { return strings.Compare(a.ID, b.ID) })
	return domain.LocalImageInventory{NodeName: n.Name, Images: images}, nil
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
