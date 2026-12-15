package domain

// CloudflareConnection is the one Cloudflare account whose DNS records
// and Origin CA certificates Pantalan keeps, through an API token, with
// what Pantalan learned when it checked the token. The token never
// leaves Pantalan's Node (ADR 0015): no API answer carries it.
type CloudflareConnection struct {
	AccountID   string `json:"account_id"`
	AccountName string `json:"account_name"`
	// Zones are the zones the token sees: Pantalan keeps the DNS records
	// of the Domains in them.
	Zones []CloudflareZone `json:"zones"`
	// MissingPermissions are the Cloudflare permissions Pantalan uses
	// that the token lacks.
	MissingPermissions []CloudflarePermission `json:"missing_permissions"`
	Token              string                 `json:"-"`
}

// CloudflareZone is a zone in Cloudflare: a domain and every hostname
// under it.
type CloudflareZone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CloudflarePermission is a permission of a Cloudflare API token that
// Pantalan uses, named as Cloudflare's dashboard names it.
type CloudflarePermission string

const (
	// CloudflareDNSEdit writes the Domains' DNS records. A Cloudflare
	// Connection needs it.
	CloudflareDNSEdit CloudflarePermission = "DNS Edit"
	// CloudflareSSLEdit gets Cloudflare Origin CA certificates.
	CloudflareSSLEdit CloudflarePermission = "SSL and Certificates Edit"
	// CloudflareZoneSettingsRead reads a zone's SSL mode.
	CloudflareZoneSettingsRead CloudflarePermission = "Zone Settings Read"
)
