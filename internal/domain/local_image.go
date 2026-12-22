package domain

// LocalImageBlock names what currently prevents deleting a Local image.
type LocalImageBlock string

const (
	LocalImageContainer  LocalImageBlock = "container"
	LocalImageDeployment LocalImageBlock = "deployment"
)

// LocalImage is an image in a single Node's Docker engine. Its size isn't
// an estimate of the space deletion would free.
type LocalImage struct {
	ID        string          `json:"id"`
	Tags      []string        `json:"tags"`
	SizeBytes int64           `json:"size_bytes"`
	BlockedBy LocalImageBlock `json:"blocked_by,omitempty"`
}

// LocalImageInventory is a successful read of the selected Node's Docker.
type LocalImageInventory struct {
	NodeName string       `json:"node_name"`
	Images   []LocalImage `json:"images"`
}
