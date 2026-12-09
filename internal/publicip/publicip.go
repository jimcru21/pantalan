// Package publicip finds the Node's Public IP: the IPv4 address the
// internet reaches it at.
package publicip

// Resolver answers what the Node's Public IP is right now, if known.
type Resolver struct {
	override string
}

// Deps are where a Resolver finds the Public IP.
type Deps struct {
	// Override is the Admin's PANTALAN_PUBLIC_IP, already checked to be
	// an IPv4; when set, the Resolver looks nothing up.
	Override string
}

func New(deps Deps) *Resolver {
	return &Resolver{override: deps.Override}
}

// IP is the Public IP, or "" while it is unknown. It never blocks.
func (r *Resolver) IP() string {
	return r.override
}
