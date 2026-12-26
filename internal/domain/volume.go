package domain

import (
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
)

// Volume is a path in an App's container whose files Pantalan keeps
// across Deployments, restarts and rollbacks (see GLOSSARY.md). Its files
// live in a Docker volume named after the App's and the Volume's IDs, so
// a new path, name or Project keeps them.
type Volume struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	// Removed is true once the Volume is removed: the next Deployment
	// doesn't mount it, and its files are deleted once that Deployment is
	// live. Until then the removal can be undone.
	Removed   bool      `json:"removed"`
	CreatedAt time.Time `json:"created_at"`
	// A restored empty Volume is data, not a request to seed it from the image.
	Restored bool `json:"-"`
}

// volumePath is the paths a Volume may have. Docker's --mount reads its
// value as comma-separated options, so a comma or a quote in a path could
// add options, a host path among them: those never get through.
var volumePath = regexp.MustCompile(`^(/[A-Za-z0-9._@+~-]+)+$`)

// CheckVolume refuses v's path unless it is a clean absolute path, outside
// what Docker manages (/proc, /sys, /dev), that neither is nor holds nor
// sits in the path of another of volumes (an App's) that isn't removed.
func CheckVolume(volumes []Volume, v Volume) error {
	p := v.Path
	if p == "/" {
		return InvalidField("path", "path can't be /: a Volume is a folder in the container, such as /data")
	}
	if !volumePath.MatchString(p) || path.Clean(p) != p {
		return InvalidField("path", fmt.Sprintf("path %q must be an absolute path such as /data: letters, digits and . _ - @ + ~ between slashes, with no . or .. and no trailing /", p))
	}
	for _, sys := range []string{"/proc", "/sys", "/dev"} {
		if within(p, sys) {
			return InvalidField("path", fmt.Sprintf("path %s is in %s, which Docker fills in for every container", p, sys))
		}
	}
	for _, o := range volumes {
		if o.ID != v.ID && !o.Removed && (within(p, o.Path) || within(o.Path, p)) {
			return ConflictingField("path", fmt.Sprintf("path %s overlaps the App's Volume at %s", p, o.Path))
		}
	}
	return nil
}

// within reports whether p is dir or a path in it.
func within(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// FindVolume returns the one of volumes that has ID id, and false when
// none has.
func FindVolume(volumes []Volume, id string) (Volume, bool) {
	for _, v := range volumes {
		if v.ID == id {
			return v, true
		}
	}
	return Volume{}, false
}
