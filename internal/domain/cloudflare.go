package domain

import (
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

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

// Zone is the zone hostname is in: the one of c's zones whose name is
// the longest suffix of hostname. It is false when c sees none.
func (c CloudflareConnection) Zone(hostname string) (CloudflareZone, bool) {
	var found CloudflareZone
	for _, z := range c.Zones {
		name := strings.ToLower(z.Name)
		if (hostname == name || strings.HasSuffix(hostname, "."+name)) && len(name) > len(found.Name) {
			found = z
		}
	}
	return found, found.ID != ""
}

// CloudflareZone is a zone in Cloudflare: a domain and every hostname
// under it.
type CloudflareZone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ZoneRecord is one DNS record of a Zone, as Cloudflare holds it
// (ADR 0016: Pantalan keeps no copy). Content is its value as a zone
// file writes it after the priority: an address, a hostname or the text,
// "weight port target" for SRV, and `flags tag "value"` for CAA.
type ZoneRecord struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	// Name is the hostname it is for, the Zone's name included.
	Name    string `json:"name"`
	Content string `json:"content"`
	// TTL is in seconds; 1 is Cloudflare's automatic.
	TTL int `json:"ttl"`
	// Priority is an MX or SRV record's; 0 for the other types.
	Priority int `json:"priority"`
	// Proxied is whether it goes through Cloudflare's proxy, as only A,
	// AAAA and CNAME records can.
	Proxied bool `json:"proxied"`
	// Kept is true when it is the A record Pantalan keeps for a Domain:
	// changing or deleting it sets that Domain's record by hand.
	Kept bool `json:"kept"`
	// Editable is true when Pantalan can change it: its type is one of
	// EditableRecordTypes. Other records are shown as they are.
	Editable bool `json:"editable"`
}

// EditableRecordTypes are the types of the records the Admin changes
// from the Dashboard; changing the others is left to Cloudflare's.
var EditableRecordTypes = []string{"A", "AAAA", "CNAME", "MX", "TXT", "SRV", "CAA"}

// AddressRecordType reports whether a record of type t says where its
// name is, as a Domain's DNS record does: A, AAAA or CNAME.
func AddressRecordType(t string) bool { return t == "A" || t == "AAAA" || t == "CNAME" }

// ValidateZoneRecord checks r as a record Pantalan may write in the Zone
// named zone, tidying its type, name and content and setting the TTL it
// leaves out to automatic. A name may be any hostname in the Zone,
// wildcards and underscores included.
func ValidateZoneRecord(zone string, r *ZoneRecord) error {
	r.Type = strings.ToUpper(strings.TrimSpace(r.Type))
	r.Name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.Name), "."))
	r.Content = strings.TrimSpace(r.Content)
	zone = strings.ToLower(zone)
	if r.TTL == 0 {
		r.TTL = 1
	}
	switch {
	case !slices.Contains(EditableRecordTypes, r.Type):
		return InvalidField("type", "Type must be one of "+strings.Join(EditableRecordTypes, ", "))
	case r.Name != zone && !strings.HasSuffix(r.Name, "."+zone):
		return InvalidField("name", fmt.Sprintf("Name must be %s or end in .%s", zone, zone))
	case r.Content == "":
		return InvalidField("content", "Content is required")
	case r.TTL != 1 && (r.TTL < 60 || r.TTL > 86400):
		return InvalidField("ttl", "TTL must be 1 (automatic) or 60 to 86400 seconds")
	case r.Proxied && !AddressRecordType(r.Type):
		return InvalidField("proxied", "Only A, AAAA and CNAME records can go through Cloudflare's proxy")
	case r.Priority < 0 || r.Priority > 65535:
		return InvalidField("priority", "Priority must be 0 to 65535")
	}
	if r.Type != "MX" && r.Type != "SRV" {
		r.Priority = 0
	}
	switch r.Type {
	case "A":
		if ip, err := netip.ParseAddr(r.Content); err != nil || !ip.Is4() {
			return InvalidField("content", "An A record's content must be an IPv4 address")
		}
	case "AAAA":
		if ip, err := netip.ParseAddr(r.Content); err != nil || !ip.Is6() || ip.Is4In6() {
			return InvalidField("content", "An AAAA record's content must be an IPv6 address")
		}
	case "SRV":
		if _, _, _, err := SRVParts(r.Content); err != nil {
			return err
		}
	case "CAA":
		if _, _, _, err := CAAParts(r.Content); err != nil {
			return err
		}
	}
	return nil
}

// SRVParts are the weight, port and target of an SRV record's content,
// "weight port target".
func SRVParts(content string) (weight, port int, target string, err error) {
	f := strings.Fields(content)
	if len(f) == 3 {
		weight, err1 := strconv.Atoi(f[0])
		port, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil && weight >= 0 && weight <= 65535 && port >= 0 && port <= 65535 {
			return weight, port, f[2], nil
		}
	}
	return 0, 0, "", InvalidField("content", `An SRV record's content must be "weight port target", such as "5 443 sip.example.com"`)
}

// CAAParts are the flags, tag and value of a CAA record's content,
// `flags tag "value"`, the value's quotes taken off.
func CAAParts(content string) (flags int, tag, value string, err error) {
	f := strings.SplitN(strings.TrimSpace(content), " ", 3)
	if len(f) == 3 {
		flags, err := strconv.Atoi(f[0])
		value := strings.Trim(strings.TrimSpace(f[2]), `"`)
		if err == nil && flags >= 0 && flags <= 255 && f[1] != "" && value != "" {
			return flags, f[1], value, nil
		}
	}
	return 0, "", "", InvalidField("content", `A CAA record's content must be 'flags tag "value"', such as '0 issue "letsencrypt.org"'`)
}

// CloudflareSSLMode is a zone's SSL mode as Cloudflare's API names it
// (off, flexible, full, strict), or SSLModeUnchecked. Anything but
// SSLModeStrict is a warning for a Domain on Cloudflare Origin CA: in
// flexible, Cloudflare reaches it over plain HTTP and the redirect to
// HTTPS loops. Pantalan never changes it.
type CloudflareSSLMode string

const (
	// SSLModeStrict is "Full (strict)" in Cloudflare's dashboard.
	SSLModeStrict CloudflareSSLMode = "strict"
	// SSLModeUnchecked: the mode couldn't be read, as when the token
	// lacks Zone Settings Edit.
	SSLModeUnchecked CloudflareSSLMode = "unchecked"
)

// CloudflarePermission is a permission of a Cloudflare API token that
// Pantalan uses, named as Cloudflare's dashboard names it.
type CloudflarePermission string

const (
	// CloudflareDNSEdit writes the Domains' DNS records. A Cloudflare
	// Connection needs it.
	CloudflareDNSEdit CloudflarePermission = "DNS Edit"
	// CloudflareSSLEdit gets Cloudflare Origin CA certificates.
	CloudflareSSLEdit CloudflarePermission = "SSL and Certificates Edit"
	// CloudflareZoneSettingsEdit reads a zone's SSL mode and sets it to
	// Full (strict) for Cloudflare Origin CA.
	CloudflareZoneSettingsEdit CloudflarePermission = "Zone Settings Edit"
)
