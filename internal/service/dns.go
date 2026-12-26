package service

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// recoverDNSTimeout bounds how long startup waits on Cloudflare to read
// the Domains' DNS records.
const recoverDNSTimeout = 30 * time.Second

// DNSService keeps the DNS record of each Domain in a zone the Cloudflare
// Connection sees: an A record pointing at the Public IP of the App Node
// serving the Domain (Serving), marked as managed by Pantalan, and proxied through
// Cloudflare on Cloudflare Origin CA only. It creates or
// adopts the record when the Domain is added and deletes it when the
// Domain is removed, and never changes or deletes a record without the
// marker. Which Domains' records it keeps is held in memory only:
// Recover rebuilds it at startup from Cloudflare.
type DNSService struct {
	apps          AppRepository
	projects      ProjectRepository
	connections   CloudflareConnections
	cloudflare    Cloudflare
	appNodes      *AppNodes
	serving       *Serving
	notifications *NotificationService
	after         func(time.Duration) <-chan time.Time
	stopping      <-chan struct{}
	log           *slog.Logger
	recoveryMode  bool

	writing sync.Mutex // one Domain's records changed at a time
	mu      sync.Mutex
	// records is, by hostname, how each record Pantalan keeps stands,
	// managed or failed; a removed Domain's stays failed until its
	// record is deleted. A retry runs only while its failed one is here.
	records map[string]*domain.DNSRecord
	// sslModes are the zones' SSL modes, by zone ID, as last read.
	sslModes map[string]sslModeRead
	// turns is, by hostname, the last turn taken at changing its record
	// (turn), closed once it is over.
	turns map[string]chan struct{}
}

// sslModeRead is a zone's SSL mode and when it was read.
type sslModeRead struct {
	mode domain.CloudflareSSLMode
	at   time.Time
}

// sslModeFresh is how long a zone's SSL mode is shown before it is read
// again.
const sslModeFresh = time.Minute

type DNSDeps struct {
	Apps        AppRepository
	Projects    ProjectRepository
	Connections CloudflareConnections
	Cloudflare  Cloudflare
	// AppNodes are asked for their Public IPs.
	AppNodes *AppNodes
	// Serving says which App Node serves a Domain.
	Serving *Serving
	// Notifications records a Notification for each failed write; nil
	// records none.
	Notifications *NotificationService
	// After times the retries; nil means time.After.
	After func(time.Duration) <-chan time.Time
	// Stopping closes when Pantalan stops; no retry runs after it.
	Stopping <-chan struct{}
	Log      *slog.Logger
	// RecoveryMode allows only reviewed, explicit Domain DNS changes.
	RecoveryMode bool
}

func NewDNSService(deps DNSDeps) *DNSService {
	if deps.After == nil {
		deps.After = time.After
	}
	return &DNSService{
		apps: deps.Apps, projects: deps.Projects, connections: deps.Connections, cloudflare: deps.Cloudflare,
		appNodes: deps.AppNodes, serving: deps.Serving, notifications: deps.Notifications, after: deps.After,
		stopping: deps.Stopping, log: deps.Log, recoveryMode: deps.RecoveryMode,
		records: map[string]*domain.DNSRecord{}, sslModes: map[string]sslModeRead{}, turns: map[string]chan struct{}{},
	}
}

// Recover rebuilds, at startup, how each Domain's DNS record stands, as
// KeepAll does: records left stale are synced and failed ones retried.
// A Domain whose App Node's Public IP isn't known yet, such as an added
// App Node whose Node agent hasn't connected, shows managed while it has
// a marked A record, and is kept once it connects (Reached). Call it
// once, after Serving is rebuilt and before the handlers run.
func (s *DNSService) Recover(ctx context.Context) error {
	if s.recoveryMode {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, recoverDNSTimeout)
	defer cancel()
	return s.keepEach(ctx, func(app domain.App, d domain.Domain) {
		switch {
		case d.ManualDNSRecord:
		case s.appNodes.PublicIP(ctx, s.serving.Node(ctx, app)) != "" &&
			(!waitsForCertificate(d) || s.serving.certs.servesOn(s.serving.Node(ctx, app), d.Hostname)):
			s.Keep(ctx, d.Hostname)
		case s.serving.holdsDomain(app.ID, d.Hostname) || s.marked(ctx, d.Hostname):
			s.set(d.Hostname, &domain.DNSRecord{Status: domain.DNSRecordManaged})
		}
	})
}

// Reached keeps the DNS records of the Domains served on added App Node
// node once its Node agent has connected, its Public IP now known. One
// that waits for its Certificate (see Switch) is kept only once node
// holds it; until then, its Certificate being issued there switches it.
func (s *DNSService) Reached(ctx context.Context, node string) {
	if s.recoveryMode {
		return
	}
	err := s.keepEach(ctx, func(app domain.App, d domain.Domain) {
		if !d.ManualDNSRecord && s.serving.Node(ctx, app) == node && (!waitsForCertificate(d) || s.serving.certs.servesOn(node, d.Hostname)) {
			s.Keep(ctx, d.Hostname)
		}
	})
	if err != nil {
		s.log.Error("keep the DNS records of a connected App Node", "node", node, "err", err)
	}
}

// marked reports whether Domain hostname has an A record Pantalan marked.
func (s *DNSService) marked(ctx context.Context, hostname string) bool {
	conn, zone, ok, err := s.zone(ctx, hostname)
	if !ok || err != nil {
		return false
	}
	records, err := s.cloudflare.Records(ctx, conn.Token, zone.ID, hostname)
	if err != nil {
		s.log.Warn("read a Domain's DNS records", "hostname", hostname, "err", err)
	}
	return slices.ContainsFunc(records, func(r CloudflareRecord) bool { return r.Managed && r.Type == "A" })
}

// Keep points the A record of Domain hostname at the Public IP of the App
// Node serving it when its zone is one the
// Connection sees: it creates the record, or adopts one already pointing
// there by marking it. A Domain whose hostname has another A, AAAA or
// CNAME record has a conflict (see Conflict), which it leaves to the
// Admin. A failure turns the record failed and is retried (see fail).
//
// shortcut: the first attempt waits on Cloudflare, so adding a Domain
// does too; move it to the background if that wait is ever felt.
func (s *DNSService) Keep(ctx context.Context, hostname string) {
	s.keepRecord(ctx, hostname, nil)
}

// Replace is Keep, the Admin having confirmed that the records of
// hostname in conflict are replaced: it deletes them first.
func (s *DNSService) Replace(ctx context.Context, hostname string) {
	var approval string
	s.keepRecord(ctx, hostname, &approval)
}

func (s *DNSService) keepRecord(ctx context.Context, hostname string, approval *string) *domain.DNSRecord {
	if s.recoveryMode {
		return nil
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	return s.keepAfter(ctx, hostname, 0, approval)
}

// Conflict says what the records of Domain hostname, of app, that Keep
// would leave to the Admin point at, such as "a
// CNAME record pointing at shops.example.net"; "" when there are none,
// or when Cloudflare can't say (Keep then finds out).
func (s *DNSService) Conflict(ctx context.Context, app domain.App, hostname string) string {
	p, _, err := s.plan(ctx, s.serving.Node(ctx, app), hostname)
	if err != nil {
		s.log.Warn("read a Domain's DNS records", "hostname", hostname, "err", err)
	}
	return describeConflict(p.conflicts)
}

// keepAfter retries provider failures, not conflicts. A retry may delete only
// the set approved on the first attempt. Call it with s.writing held.
func (s *DNSService) keepAfter(ctx context.Context, hostname string, delay time.Duration, approval *string) *domain.DNSRecord {
	r, node, held, err := s.keep(ctx, hostname, approval)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			select {
			case <-s.stopping:
				return nil // Startup and Node reconnect reconcile the record again.
			default:
			}
		}
		s.log.Warn("keep a Domain's DNS record", "hostname", hostname, "err", err)
		if approval != nil && *approval == "" {
			approval = nil // A failed read can't grant replacement consent on retry.
		}
		s.fail(hostname, delay, "can't keep its DNS record pointing at its Public IP", err, func(delay time.Duration) {
			s.keepAfter(context.Background(), hostname, delay, approval)
		})
		return nil
	}
	s.set(hostname, r)
	if !held {
		s.serving.dnsSettled(context.WithoutCancel(ctx), hostname, node)
	}
	return r
}

// keep returns the record's state, the Node it was synced to, and whether
// a managed A record still points away from that Node due to a conflict.
func (s *DNSService) keep(ctx context.Context, hostname string, approval *string) (_ *domain.DNSRecord, node string, held bool, err error) {
	app, dom, err := appWithDomain(ctx, s.apps, hostname)
	if errors.Is(err, domain.ErrNotFound) || err == nil && dom.ManualDNSRecord {
		return nil, "", false, nil
	} else if err != nil {
		return nil, "", false, err
	}
	node = s.serving.Node(ctx, app)
	if slices.Contains(app.FencedVolumeNodes, node) || len(app.FencedVolumeNodes) != 0 && app.VolumeStartRequired && approval == nil {
		return nil, node, false, nil
	}
	p, ok, err := s.plan(ctx, node, hostname)
	if !ok || err != nil {
		return nil, node, false, err
	}
	if p.managedElsewhere && len(app.FencedVolumeNodes) != 0 {
		// A retry approved against the source address cannot take over DNS.
		if approval == nil || *approval != "" && *approval != p.conflictToken(hostname) {
			var elsewhere []CloudflareRecord
			for _, record := range p.records {
				if record.Managed && record.Type == "A" && record.Content != p.ip {
					elsewhere = append(elsewhere, record)
				}
			}
			return &domain.DNSRecord{Status: domain.DNSRecordConflict, Conflict: describeConflict(elsewhere)}, node, true, nil
		}
		if *approval == "" {
			*approval = p.conflictToken(hostname)
		}
	}
	if len(p.conflicts) > 0 {
		if approval == nil {
			return &domain.DNSRecord{Status: domain.DNSRecordConflict, Conflict: describeConflict(p.conflicts)}, node, p.managedElsewhere, nil
		}
		token := p.conflictToken(hostname)
		if *approval == "" {
			*approval = token // An ordinary Domain replacement runs synchronously.
		} else if *approval != token {
			return &domain.DNSRecord{Status: domain.DNSRecordConflict, Conflict: describeConflict(p.conflicts)}, node, p.managedElsewhere, nil
		}
	}
	for _, r := range p.conflicts {
		if err := s.cloudflare.DeleteRecord(ctx, p.conn.Token, p.zone.ID, r.ID); err != nil {
			return nil, node, false, err
		}
	}
	if !p.inSync {
		if err := s.cloudflare.WriteRecord(ctx, p.conn.Token, p.zone.ID, p.id, hostname, p.ip, p.proxied); err != nil {
			return nil, node, false, err
		}
	}
	return &domain.DNSRecord{Status: domain.DNSRecordManaged}, node, false, nil
}

// dnsPlan is how the records of a Domain stand against the A record
// Pantalan keeps for it.
type dnsPlan struct {
	conn domain.CloudflareConnection
	zone domain.CloudflareZone
	ip   string // the Public IP of its App Node
	// proxied is whether its record goes through Cloudflare's proxy.
	proxied bool
	// id is the A record to overwrite, marked or already at ip; "" for a
	// new one. inSync is true when a marked one is as it should be.
	id               string
	inSync           bool
	managedElsewhere bool
	// conflicts are the records only the Admin may have replaced: another
	// A record, a CNAME or an AAAA one.
	conflicts []CloudflareRecord
	records   []CloudflareRecord
}

func (p dnsPlan) conflictToken(hostname string) string {
	slices.SortFunc(p.records, func(a, b CloudflareRecord) int { return cmp.Compare(a.ID, b.ID) })
	b, _ := json.Marshal(p.records) // Only strings and bools; always encodes.
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(b, "\x00%s\x00%s\x00%s", p.zone.ID, hostname, p.ip)))
}

// plan reads how the records of Domain hostname, served on App Node
// node, stand; false when its zone is none the Connection sees.
func (s *DNSService) plan(ctx context.Context, node, hostname string) (dnsPlan, bool, error) {
	conn, zone, ok, err := s.zone(ctx, hostname)
	if !ok || err != nil {
		return dnsPlan{}, ok, err
	}
	p := dnsPlan{conn: conn, zone: zone, ip: s.appNodes.PublicIP(ctx, node)}
	if p.ip == "" {
		// PublicIP also returns empty when cancellation interrupts a Node read.
		if err := ctx.Err(); err != nil {
			return dnsPlan{}, true, err
		}
		return dnsPlan{}, true, errors.New("its App Node's Public IP is unknown")
	}
	if p.proxied, err = s.proxied(ctx, hostname); err != nil {
		return dnsPlan{}, true, err
	}
	records, err := s.cloudflare.Records(ctx, conn.Token, zone.ID, hostname)
	if err != nil {
		return dnsPlan{}, true, err
	}
	p.records = records
	for _, r := range records {
		if r.Type != "A" || !r.Managed && r.Content != p.ip {
			p.conflicts = append(p.conflicts, r)
			continue
		}
		p.id = cmp.Or(p.id, r.ID)
		p.managedElsewhere = p.managedElsewhere || r.Managed && r.Content != p.ip
		p.inSync = p.inSync || r.Managed && r.Content == p.ip && r.Proxied == p.proxied
	}
	return p, true, nil
}

// describeConflict says what records point at, as Conflict does.
func describeConflict(records []CloudflareRecord) string {
	said := make([]string, len(records))
	for i, r := range records {
		article := "a"
		if strings.HasPrefix(r.Type, "A") {
			article = "an"
		}
		said[i] = fmt.Sprintf("%s %s record pointing at %s", article, r.Type, r.Content)
	}
	return strings.Join(said, " and ")
}

// EditRecords makes edit, the Admin's change of a Zone's records, between
// Pantalan's own changes of them, then settles the Domains it touched,
// as edit says: unkept is the Domain whose kept A record it changed or
// deleted, which turns set by hand (ADR 0016), and names are the
// hostnames whose A, AAAA or CNAME records it changed, whose Domains are
// kept again: their records may be in conflict now, or no longer. A
// Domain the Admin already sets by hand is left as it is.
func (s *DNSService) EditRecords(ctx context.Context, edit func() (unkept string, names []string, err error)) error {
	if s.recoveryMode {
		return domain.ConflictingField("dns", "change DNS records independently at Cloudflare during recovery")
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	unkept, names, err := edit()
	if err != nil {
		return err
	}
	for _, name := range append([]string{unkept}, names...) {
		if name == "" {
			continue
		}
		_, d, err := appWithDomain(ctx, s.apps, name)
		if errors.Is(err, domain.ErrNotFound) || err == nil && d.ManualDNSRecord {
			continue
		} else if err != nil {
			return err
		}
		if name != unkept {
			s.keepAfter(ctx, name, 0, nil)
			continue
		}
		if err := s.apps.SetManualDNSRecord(ctx, name, true); err != nil {
			return err
		}
		s.set(name, nil)
		s.serving.dnsSettled(context.WithoutCancel(ctx), name, "")
	}
	return nil
}

// KeepAll is Keep for every Domain of every App but those whose record
// the Admin kept (domain.Domain.ManualDNSRecord), as when the Cloudflare
// Connection is set up or its token replaced: a Domain in a zone it no
// longer sees turns manual. Every zone with a Domain on Cloudflare
// Origin CA, its record kept or not, goes on Full (strict), once (see
// putZoneOnStrict).
//
// shortcut: it waits on Cloudflare for every Domain in turn; move it to
// the background if saving a token with many Domains is ever felt slow.
func (s *DNSService) KeepAll(ctx context.Context) error {
	if s.recoveryMode {
		return nil
	}
	strict := map[string]bool{} // the zones put on Full (strict), by ID
	return s.keepEach(ctx, func(_ domain.App, d domain.Domain) {
		if !d.ManualDNSRecord {
			s.Keep(ctx, d.Hostname)
		}
		if !isOriginCA(d) {
			return
		}
		if _, zone, ok, err := s.zone(ctx, d.Hostname); ok && err == nil && !strict[zone.ID] {
			strict[zone.ID] = true
			s.putZoneOnStrict(ctx, d.Hostname)
		}
	})
}

// keepEach has keep called with each Domain of each App, and its App,
// those whose record the Admin kept (domain.Domain.ManualDNSRecord)
// too.
func (s *DNSService) keepEach(ctx context.Context, keep func(app domain.App, d domain.Domain)) error {
	apps, err := s.apps.ListApps(ctx)
	if err != nil {
		return fmt.Errorf("list apps: %w", err)
	}
	for _, app := range apps {
		for _, d := range app.Domains {
			keep(app, d)
		}
	}
	return nil
}

// Forget leaves the DNS record of every Domain to the Admin, touching
// none, as when the Cloudflare Connection is removed; it stops every
// retry.
func (s *DNSService) Forget() {
	if s.recoveryMode {
		return
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	s.mu.Lock()
	names := slices.Collect(maps.Keys(s.records))
	clear(s.records)
	s.mu.Unlock()
	for _, name := range names {
		s.serving.dnsSettled(context.Background(), name, "")
	}
}

// Changed returns the change of the records of an App's Domains,
// changed from before to after, that its caller runs once it lets go of
// Serving's changing: a removed Domain's record is deleted, and one
// added is handled by addRecord,
// unless the Admin keeps it; one switching to or from Cloudflare Origin
// CA is kept proxied accordingly, and one added on it or switching to it
// puts its zone on Full (strict) (see putZoneOnStrict). Call it with
// Serving's changing held: each hostname's turn is taken then, so the
// records of one change in the order of the changes, as when a hostname
// is removed then added again.
func (s *DNSService) Changed(before, after []domain.Domain, addRecord func(context.Context, string)) (run func(context.Context)) {
	if s.recoveryMode {
		return func(context.Context) {}
	}
	type job struct {
		hostname string
		do       func(context.Context, string)
		turn     func(func())
	}
	var jobs []job
	add := func(hostname string, do func(context.Context, string)) {
		jobs = append(jobs, job{hostname, do, s.turn(hostname)})
	}
	for _, b := range before {
		if _, ok := domain.FindDomain(after, b.Hostname); !ok {
			add(b.Hostname, s.Drop)
		}
	}
	for _, a := range after {
		b, had := domain.FindDomain(before, a.Hostname)
		switch {
		case !had && a.ManualDNSRecord:
		case !had:
			add(a.Hostname, addRecord)
		case isOriginCA(a) != isOriginCA(b) && s.manages(a.Hostname):
			add(a.Hostname, s.Keep)
		}
		if isOriginCA(a) && (!had || !isOriginCA(b)) {
			add(a.Hostname, s.putZoneOnStrict)
		}
	}
	return func(ctx context.Context) {
		for _, j := range jobs {
			j.turn(func() { j.do(ctx, j.hostname) })
		}
	}
}

// turn takes hostname's turn at changing its record, behind those taken
// before, and returns run, which does work in it once they are over.
// Every turn taken must be run.
func (s *DNSService) turn(hostname string) (run func(work func())) {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, mine := s.turns[hostname], make(chan struct{})
	s.turns[hostname] = mine
	return func(work func()) {
		if before != nil {
			<-before
		}
		work()
		s.mu.Lock()
		defer s.mu.Unlock()
		close(mine)
		if s.turns[hostname] == mine {
			delete(s.turns, hostname)
		}
	}
}

// Switch points the record Pantalan keeps of each of domains, now served
// on another App Node, at the Public IP of that App Node, as Keep does. A Domain whose record it
// doesn't keep is left as it is, and one getting a Cloudflare Origin CA
// Certificate switches only once its new App Node holds it (SwitchDomain):
// Cloudflare's proxy would fail on a Node without it.
func (s *DNSService) Switch(ctx context.Context, domains []domain.Domain) {
	for _, d := range domains {
		if !waitsForCertificate(d) {
			s.SwitchDomain(ctx, d.Hostname)
		}
	}
}

// waitsForCertificate reports whether d's record switches to a new App
// Node only once that Node holds its Certificate: one on Cloudflare
// Origin CA does.
func waitsForCertificate(d domain.Domain) bool {
	return d.GetsCertificate() && isOriginCA(d)
}

// SwitchDomain points the record Pantalan keeps of Domain hostname at the
// Public IP of the App Node serving it now, as Keep does; a record it
// doesn't keep is left as it is.
func (s *DNSService) SwitchDomain(ctx context.Context, hostname string) {
	if s.manages(hostname) {
		s.Keep(ctx, hostname)
	}
}

// Drop deletes the marked records of Domain hostname, removed, and no
// other. A failure is retried (see fail) until hostname is kept again.
func (s *DNSService) Drop(ctx context.Context, hostname string) {
	if s.recoveryMode {
		return
	}
	s.writing.Lock()
	defer s.writing.Unlock()
	s.dropAfter(ctx, hostname, 0)
}

// dropAfter is Drop, retrying a failure delay after the one before, 0
// for none. Call it with s.writing held.
func (s *DNSService) dropAfter(ctx context.Context, hostname string, delay time.Duration) {
	s.set(hostname, nil)
	if err := s.drop(ctx, hostname); err != nil {
		s.log.Warn("delete a removed Domain's DNS record", "hostname", hostname, "err", err)
		s.fail(hostname, delay, "was removed, but its DNS record can't be deleted", err, func(delay time.Duration) {
			s.dropAfter(context.Background(), hostname, delay)
		})
		return
	}
	s.serving.dnsSettled(context.WithoutCancel(ctx), hostname, "")
}

// fail turns hostname's record failed with err, notifies that hostname
// what, and has retry run, with its delay, after twice the delay before,
// from firstRetry up to lastRetry, as Certificates are, unless the
// record changes meanwhile. Call it with s.writing held.
func (s *DNSService) fail(hostname string, delay time.Duration, what string, err error, retry func(delay time.Duration)) {
	delay = min(max(2*delay, firstRetry), lastRetry)
	r := &domain.DNSRecord{Status: domain.DNSRecordFailed, Error: err.Error()}
	s.mu.Lock()
	s.records[hostname] = r
	s.mu.Unlock()
	s.notify(hostname, what, err)
	due := s.after(delay)
	go func() {
		if !fires(due, s.stopping) {
			return
		}
		s.writing.Lock()
		defer s.writing.Unlock()
		s.mu.Lock()
		current := s.records[hostname] == r
		s.mu.Unlock()
		if current {
			retry(delay)
		}
	}()
}

// notify records the Notification that hostname what; each retry that
// fails calls it, and the hourly limit keeps that to one an hour.
func (s *DNSService) notify(hostname, what string, failure error) {
	if s.notifications == nil {
		return
	}
	ctx := context.Background()
	subject := domain.NotificationSubject{ID: hostname, Name: hostname}
	message := fmt.Sprintf("%s %s: %v", hostname, what, failure)
	if app, _, err := appWithDomain(ctx, s.apps, hostname); err == nil {
		project := projectName(ctx, s.projects, app.ProjectID)
		subject.ProjectID, subject.ProjectName, subject.AppID = app.ProjectID, project, app.ID
		message = fmt.Sprintf("%s of %s in %s %s: %v", hostname, app.Name, project, what, failure)
	} else if !errors.Is(err, domain.ErrNotFound) {
		s.log.Error("find the App of a DNS record notification", "hostname", hostname, "err", err)
	}
	if err := s.notifications.Notify(ctx, domain.NotificationDNSRecordFailed, subject, message); err != nil {
		s.log.Error("notify of a failed DNS record", "hostname", hostname, "err", err)
	}
}

func (s *DNSService) drop(ctx context.Context, hostname string) error {
	conn, zone, ok, err := s.zone(ctx, hostname)
	if !ok || err != nil {
		return err
	}
	records, err := s.cloudflare.Records(ctx, conn.Token, zone.ID, hostname)
	if err != nil {
		return err
	}
	for _, r := range records {
		if r.Managed {
			if err := s.cloudflare.DeleteRecord(ctx, conn.Token, zone.ID, r.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// proxied reports whether Domain hostname's record goes through
// Cloudflare's proxy: it does on Cloudflare Origin CA, whose Certificate
// only Cloudflare trusts, and on no other authority.
func (s *DNSService) proxied(ctx context.Context, hostname string) (bool, error) {
	_, d, err := appWithDomain(ctx, s.apps, hostname)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	return d.CertificateAuthority == domain.AuthorityCloudflareOriginCA, err
}

// CheckOriginCA refuses Cloudflare Origin CA for Domain hostname unless
// the Cloudflare Connection sees its zone and its token has SSL and
// Certificates Edit.
func (s *DNSService) CheckOriginCA(ctx context.Context, hostname string) error {
	conn, _, ok, err := s.zone(ctx, hostname)
	switch {
	case err != nil:
		return err
	case !ok:
		return domain.InvalidField("certificate_authority", fmt.Sprintf("Cloudflare Origin CA needs a Cloudflare Connection that sees the zone of %s", hostname))
	case slices.Contains(conn.MissingPermissions, domain.CloudflareSSLEdit):
		return domain.InvalidField("certificate_authority", "Cloudflare Origin CA needs the Cloudflare token to have SSL and Certificates Edit")
	}
	return nil
}

// manages reports whether Pantalan keeps Domain hostname's record,
// managed, failed or in conflict.
func (s *DNSService) manages(hostname string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.records[hostname] != nil
}

// zone is the Cloudflare Connection and the zone of its that hostname is
// in; false when there is no Connection or it sees no such zone.
func (s *DNSService) zone(ctx context.Context, hostname string) (domain.CloudflareConnection, domain.CloudflareZone, bool, error) {
	conn, err := s.connections.CloudflareConnection(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return conn, domain.CloudflareZone{}, false, nil
	} else if err != nil {
		return conn, domain.CloudflareZone{}, false, err
	}
	zone, ok := conn.Zone(hostname)
	return conn, zone, ok, nil
}

// set records how hostname's record stands; nil when it is the Admin's.
func (s *DNSService) set(hostname string, r *domain.DNSRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r != nil {
		s.records[hostname] = r
	} else {
		delete(s.records, hostname)
	}
}

// fill sets who keeps each of app's Domains' DNS record, and the SSL
// mode of the zone of each on Cloudflare Origin CA.
func (s *DNSService) fill(ctx context.Context, app *domain.App) {
	s.mu.Lock()
	for i, d := range app.Domains {
		app.Domains[i].DNSRecord = domain.DNSRecord{Status: domain.DNSRecordManual}
		if r := s.records[d.Hostname]; r != nil {
			app.Domains[i].DNSRecord = *r
		}
	}
	s.mu.Unlock()
	for i, d := range app.Domains {
		if d.CertificateAuthority == domain.AuthorityCloudflareOriginCA {
			app.Domains[i].CloudflareSSLMode = s.sslMode(ctx, d.Hostname)
		}
	}
}

// putZoneOnStrict puts the zone of Domain hostname on Full (strict), as
// when the Domain goes on Cloudflare Origin CA (ADR 0017), unless it is
// on it already or the Connection, if any, can't set it. A failure is
// only logged, never retried or notified: the Domain's row warns of the
// mode.
func (s *DNSService) putZoneOnStrict(ctx context.Context, hostname string) {
	if s.recoveryMode {
		return
	}
	s.rememberSSLMode(ctx, hostname, func(conn domain.CloudflareConnection, zone domain.CloudflareZone) sslModeRead {
		mode, err := s.cloudflare.SSLMode(ctx, conn.Token, zone.ID)
		if err != nil {
			s.log.Warn("read a zone's SSL mode to put it on Full (strict)", "zone", zone.Name, "err", err)
			mode = domain.SSLModeUnchecked
		} else if mode != domain.SSLModeStrict {
			if err := s.cloudflare.SetSSLMode(ctx, conn.Token, zone.ID, domain.SSLModeStrict); err != nil {
				s.log.Warn("put a zone on Full (strict)", "zone", zone.Name, "err", err)
			} else {
				mode = domain.SSLModeStrict
			}
		}
		return sslModeRead{mode, time.Now()}
	})
}

// sslMode is the SSL mode of the zone of Domain hostname, read from
// Cloudflare at most once per sslModeFresh, as rememberSSLMode says.
//
// shortcut: read when an App is read, so a mode changed in Cloudflare
// shows up to a minute later; read it in the background if that's felt.
func (s *DNSService) sslMode(ctx context.Context, hostname string) domain.CloudflareSSLMode {
	return s.rememberSSLMode(ctx, hostname, func(conn domain.CloudflareConnection, zone domain.CloudflareZone) sslModeRead {
		s.mu.Lock()
		read, cached := s.sslModes[zone.ID]
		s.mu.Unlock()
		if cached && time.Since(read.at) < sslModeFresh {
			return read
		}
		mode, err := s.cloudflare.SSLMode(ctx, conn.Token, zone.ID)
		if err != nil {
			s.log.Warn("read a zone's SSL mode", "zone", zone.Name, "err", err)
			mode = domain.SSLModeUnchecked
		}
		return sslModeRead{mode, time.Now()}
	})
}

// rememberSSLMode keeps, and returns, the SSL mode of the zone of Domain
// hostname that find gives; SSLModeUnchecked, find not called, when the
// Cloudflare Connection can't be read or its token lacks Zone Settings
// Edit, and "" when the Connection, if any, doesn't see that zone.
func (s *DNSService) rememberSSLMode(ctx context.Context, hostname string, find func(domain.CloudflareConnection, domain.CloudflareZone) sslModeRead) domain.CloudflareSSLMode {
	conn, zone, ok, err := s.zone(ctx, hostname)
	switch {
	case err != nil || ok && slices.Contains(conn.MissingPermissions, domain.CloudflareZoneSettingsEdit):
		return domain.SSLModeUnchecked
	case !ok:
		return ""
	}
	read := find(conn, zone)
	s.mu.Lock()
	s.sslModes[zone.ID] = read
	s.mu.Unlock()
	return read.mode
}
