package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Certificates is where Domains' Certificates come from: the certificate
// authorities, and the files they leave.
type Certificates interface {
	// Obtain requests a Certificate for hostname from authority and
	// returns when it expires once it is issued, or the authority's error.
	// It may take minutes.
	Obtain(ctx context.Context, hostname string, authority domain.CertificateAuthority) (expires time.Time, err error)
	// Held returns when the Certificate held for hostname from authority
	// expires, and false when none is held; an error when it couldn't be
	// asked, as when its App Node doesn't answer.
	Held(ctx context.Context, hostname string, authority domain.CertificateAuthority) (expires time.Time, held bool, err error)
	// Forget deletes the Certificates and private keys held for hostname,
	// from every authority.
	Forget(ctx context.Context, hostname string) error

	// Request, Install and Discard are for Cloudflare Origin CA, whose
	// Certificates Pantalan has signed (ADR 0015); Obtain is for the
	// others.

	// Request makes and keeps a new private key for hostname's
	// Certificate from authority, and returns its CSR, in PEM. The key
	// never leaves where it is made.
	Request(ctx context.Context, hostname string, authority domain.CertificateAuthority) (csr []byte, err error)
	// Install keeps chain, in PEM, signed for the key of hostname's latest
	// Request, as its Certificate from authority, and returns when it
	// expires.
	Install(ctx context.Context, hostname string, authority domain.CertificateAuthority, chain []byte) (expires time.Time, err error)
	// Discard deletes hostname's Certificate from authority and its keys,
	// and returns its serial number in decimal; "" when none was held.
	Discard(ctx context.Context, hostname string, authority domain.CertificateAuthority) (serial string, err error)
}

// Retries of a failed Certificate request: after firstRetry, then each
// time twice as long, up to lastRetry, forever. That is at most 4
// requests in any hour, each costing at most one failed validation (only
// tls-alpn-01 is tried, see internal/letsencrypt), so it stays under Let's
// Encrypt's 5 failed validations per hostname per hour.
const (
	firstRetry = 5 * time.Minute
	lastRetry  = time.Hour
)

// fires waits for a retry's timer, due, and reports whether it fired
// before Pantalan stopped (stopping closed; nil never closes): a retry
// due after the stop doesn't run.
func fires(due <-chan time.Time, stopping <-chan struct{}) bool {
	select {
	case <-due:
	case <-stopping:
	}
	select {
	case <-stopping:
		return false // both may have been ready, and select picks either
	default:
		return true
	}
}

// originRenewal is how long before it expires a Cloudflare Origin CA
// Certificate is renewed: no autocert does that, so Pantalan does, as
// autocert does Let's Encrypt's.
const originRenewal = 30 * 24 * time.Hour

// nearExpiry is how long before it expires a Certificate whose renewal
// keeps failing turns its Domain failed. autocert renews from 30 days
// before, so by then renewal has been failing for weeks.
const nearExpiry = 7 * 24 * time.Hour

// CertificateService gets each Domain that's on and has an authority
// other than none its Certificate, whether or not its App is live, retries a
// failed request, and keeps how each stands. That is held in memory
// only: Recover rebuilds it at startup from the Certificates held.
type CertificateService struct {
	apps          AppRepository
	projects      ProjectRepository
	notifications *NotificationService
	certs         Certificates
	connections   CloudflareConnections
	cloudflare    Cloudflare
	dns           *DNSService
	nodes         *NodeService
	serving       *Serving
	log           *slog.Logger
	now           func() time.Time
	after         func(time.Duration) <-chan time.Time
	stopping      <-chan struct{}

	noHTTPS error

	// mu guards only what is in memory: Lookup takes it at each HTTPS
	// handshake and plain HTTP request, so it is never held during a call
	// to an App Node, the disk or Cloudflare (see queue).
	mu sync.Mutex
	// hosts is, by hostname, each Domain that is to get a Certificate,
	// and the Dashboard Domain.
	hosts map[string]*certificateRequest
	// dashboard is the Dashboard Domain, "" when there is none.
	dashboard string
	// queues is, by hostname, the last work queued on its Certificate's
	// files, closed once it is over.
	queues map[string]chan struct{}
}

// certificateRequest is one Domain's Certificate from one authority.
// Guarded by CertificateService.mu.
type certificateRequest struct {
	// node is the App Node that requests and serves it.
	node      string
	authority domain.CertificateAuthority
	// cert is how it stands; its ExpiresAt is the served Certificate's.
	cert  domain.Certificate
	delay time.Duration // before the last retry scheduled; 0 before any
	// served is the authority whose issued Certificate the HTTPS listener
	// serves: authority once it is issued, the previous authority while
	// a switch waits for it, AuthorityNone for none.
	served domain.CertificateAuthority
	// waiting is a pending request waiting for its added App Node's Node
	// agent to connect (Reached).
	waiting bool
	// askPending is a retry of asking its App Node whether it holds it
	// being due (askAgain): there is at most one.
	askPending bool
	// gone is closed once this is no longer its Domain's request (replace),
	// ending its work on its App Node.
	gone chan struct{}
	// from is the App Node the Domain moved from, "" when none: once
	// this Certificate is issued, its DNS record switches here and from's
	// Cloudflare Origin CA Certificate is revoked (moved).
	from string
}

type CertificateDeps struct {
	Apps AppRepository
	// Certificates are the first Node's; Nodes reach an added App Node's,
	// through its Node agent.
	Certificates Certificates
	Nodes        *NodeService
	Log          *slog.Logger
	// Now and After are the clock retries and expiry are timed by; nil
	// means time.Now and time.After.
	Now   func() time.Time
	After func(time.Duration) <-chan time.Time
	// Stopping closes when Pantalan stops; no retry runs after it.
	Stopping <-chan struct{}
	// NoHTTPS is why the first Node's HTTPS listener isn't up, nil when
	// it is: without it, every Let's Encrypt Domain the first Node serves
	// is failed and none is requested.
	NoHTTPS error
	// Serving says which App Node serves a Domain.
	Serving *Serving
	// Projects name a Domain's Project in its Notifications.
	Projects ProjectRepository
	// Notifications records a Notification for each failed Certificate
	// request; nil records none.
	Notifications *NotificationService
	// Connections and Cloudflare sign and revoke the Cloudflare Origin CA
	// Certificates, through the Cloudflare Connection.
	Connections CloudflareConnections
	Cloudflare  Cloudflare
	// DNS switches a moved Domain's record once its new App Node holds
	// its Certificate.
	DNS *DNSService
}

func NewCertificateService(deps CertificateDeps) *CertificateService {
	c := &CertificateService{apps: deps.Apps, projects: deps.Projects, notifications: deps.Notifications, certs: deps.Certificates, connections: deps.Connections, cloudflare: deps.Cloudflare, dns: deps.DNS, nodes: deps.Nodes, serving: deps.Serving, log: deps.Log, now: deps.Now, after: deps.After, stopping: deps.Stopping, noHTTPS: deps.NoHTTPS, hosts: map[string]*certificateRequest{}, queues: map[string]chan struct{}{}}
	if c.now == nil {
		c.now = time.Now
	}
	if c.after == nil {
		c.after = time.After
	}
	return c
}

// Recover takes up every Domain's Certificate at startup, on the App
// Node serving it: one held is issued, and one missing is requested. Call
// it once, after Serving is rebuilt and before the listeners run.
func (c *CertificateService) Recover(ctx context.Context) error {
	apps, err := c.apps.ListApps(ctx)
	if err != nil {
		return fmt.Errorf("list apps: %w", err)
	}
	for _, app := range apps {
		node := c.serving.Node(ctx, app)
		for _, d := range app.Domains {
			c.track(ctx, node, d)
		}
	}
	return nil
}

// Reached takes up the Certificates of added App Node node once its Node
// agent has connected: those waiting for it are read, and requested if
// it holds none.
func (c *CertificateService) Reached(ctx context.Context, node string) {
	c.mu.Lock()
	var waiting []string
	for hostname, r := range c.hosts {
		if r.node == node && r.waiting {
			waiting = append(waiting, hostname)
		}
	}
	c.mu.Unlock()
	for _, hostname := range waiting {
		c.mu.Lock()
		if r, ok := c.hosts[hostname]; ok && r.node == node && r.waiting {
			r.waiting = false
			c.takeUp(ctx, hostname, r, false)
		}
		c.mu.Unlock()
	}
}

// queue puts work on hostname's Certificate on its App Node behind the
// work on it queued before, and returns start, which waits for that, and
// done, which ends this one. So work on one hostname stays in order (a
// removal can't delete the Certificate of the same hostname added
// again), work on others doesn't wait for it, and c.mu is free
// meanwhile. Call queue with c.mu held, and start and done without; a
// result is applied only if the Domain's request is still the current
// one.
func (c *CertificateService) queue(hostname string) (start, done func()) {
	before, mine := c.queues[hostname], make(chan struct{})
	c.queues[hostname] = mine
	start = func() {
		if before != nil {
			<-before
		}
	}
	done = func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		close(mine)
		if c.queues[hostname] == mine {
			delete(c.queues, hostname)
		}
	}
	return start, done
}

// certificatesOn is App Node node's Certificates, nil while it can't be
// reached.
func (c *CertificateService) certificatesOn(node string) Certificates {
	if domain.IsFirstNode(node) {
		return c.certs
	}
	if !c.nodes.Connected(node) {
		return nil
	}
	return nodeCertificates{nodes: c.nodes, id: node}
}

// Track takes up d, a Domain of app, as it is stored now, on the App
// Node serving app (Serving). A Domain that's on
// with an authority other than none is issued when its Certificate is held,
// however near its expiry (the daily CheckExpiry judges that), or else
// requested in the background; Track never waits for that. A failed one
// is requested again at once, its retries starting over, as is one whose
// App is now served on another App Node. Any other Domain gets no
// Certificate.
// Without HTTPS, every Domain that would get one is failed. On an added
// App Node that can't be reached, it is pending until its Node agent
// connects.
func (c *CertificateService) Track(ctx context.Context, app domain.App, d domain.Domain) {
	c.track(ctx, c.serving.Node(ctx, app), d)
}

func (c *CertificateService) track(ctx context.Context, node string, d domain.Domain) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !d.GetsCertificate() {
		// Its files stay, for when it's back. Accepted limit (#113): a
		// Domain turned off after its Certificate was loaded may still
		// renew until the next restart, as autocert renews whatever it has
		// loaded and can't be told to stop.
		c.replace(d.Hostname, nil)
		return
	}
	r := &certificateRequest{node: node, authority: d.CertificateAuthority, served: domain.AuthorityNone, gone: make(chan struct{})}
	previous, tracked := c.hosts[d.Hostname]
	tracked = tracked && previous.node == node
	retry := tracked && previous.authority == r.authority
	if retry && previous.cert.Status != domain.CertificateFailed {
		return
	}
	c.replace(d.Hostname, r)
	if c.noHTTPS != nil && domain.IsFirstNode(node) {
		r.cert = domain.Certificate{Status: domain.CertificateFailed, Error: fmt.Sprintf("Pantalan isn't serving HTTPS: %v", c.noHTTPS)}
		return
	}
	if tracked { // a switch or a retry: HTTPS keeps working meanwhile
		r.served, r.cert.ExpiresAt, r.from = previous.served, previous.cert.ExpiresAt, previous.from
		if r.served == domain.AuthorityCloudflareOriginCA && r.authority != r.served {
			r.served, r.cert.ExpiresAt = domain.AuthorityNone, nil // it is revoked (Revoke)
		}
	} else if previous != nil {
		// shortcut: a move unfinished when Pantalan stops is forgotten (its record stays at from, its Certificate there unrevoked); keep from in the database if that bites.
		r.from = previous.node
	}
	c.takeUp(ctx, d.Hostname, r, retry)
}

// replace has r be hostname's request, nil for none, ending the work of
// the one before. Call it with c.mu held.
func (c *CertificateService) replace(hostname string, r *certificateRequest) {
	if previous, ok := c.hosts[hostname]; ok && previous != r {
		close(previous.gone)
	}
	if r == nil {
		delete(c.hosts, hostname)
	} else {
		c.hosts[hostname] = r
	}
}

// takeUp has r issued when its Certificate is held, unless this is a
// retry (that one is near expiry), or else requested in the background,
// or waiting for its App Node. Call it with c.mu held; it lets go of it
// while it asks r's App Node.
func (c *CertificateService) takeUp(ctx context.Context, hostname string, r *certificateRequest, retry bool) {
	r.cert.Status = domain.CertificatePending
	certs := c.certificatesOn(r.node)
	if certs == nil {
		r.waiting = true
		return
	}
	start, done := c.queue(hostname)
	c.mu.Unlock()
	start()
	expires, ok, err := certs.Held(ctx, hostname, r.authority)
	done()
	c.mu.Lock()
	if c.hosts[hostname] != r {
		return // the Domain changed meanwhile
	}
	if err != nil {
		c.askAgain(hostname, r, retry, err)
		return
	}
	r.delay = 0 // it answered: the delays start over
	if ok && !retry {
		c.issue(ctx, hostname, r, expires)
		return
	}
	go c.obtain(context.WithoutCancel(ctx), hostname, r)
}

// askAgain has r, whose App Node couldn't be asked whether it holds its
// Certificate (err), wait pending, with no failure and nothing requested:
// it may hold one. Its App Node is asked again after the delay a failed
// request would wait, unless such a retry is already due, and at once
// when its Node agent connects (Reached). Call it with c.mu held.
func (c *CertificateService) askAgain(hostname string, r *certificateRequest, retry bool, err error) {
	c.log.Warn("ask an App Node for a certificate", "domain", hostname, "node", r.node, "err", err)
	r.waiting = true
	if r.askPending {
		return
	}
	r.askPending = true
	r.delay = min(max(2*r.delay, firstRetry), lastRetry)
	due := c.after(r.delay)
	go func() {
		if !fires(due, c.stopping) {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		r.askPending = false
		if c.hosts[hostname] != r || !r.waiting {
			return // changed, or asked again meanwhile
		}
		r.waiting = false
		c.takeUp(context.Background(), hostname, r, retry)
	}()
}

// Retry requests d's failed Certificate again at once, its retries
// starting over; d is a Domain of app. It is refused for a Domain that's
// off or on none.
func (c *CertificateService) Retry(ctx context.Context, app domain.App, d domain.Domain) error {
	switch {
	case !d.Enabled:
		return domain.ConflictingField("enabled", "the Domain is off: turn it on to get its Certificate")
	case !d.GetsCertificate():
		return domain.ConflictingField("certificate_authority", "the Domain gets no Certificate: pick a Certificate authority")
	}
	c.Track(ctx, app, d)
	return nil
}

// Drop stops HTTPS for hostname, a Domain removed of app, at once, then
// deletes its Certificates from every authority on the App Node that
// holds them.
func (c *CertificateService) Drop(ctx context.Context, app domain.App, hostname string) error {
	return c.drop(ctx, c.serving.Node(ctx, app), hostname)
}

// drop is Drop for a Domain served on App Node node.
func (c *CertificateService) drop(ctx context.Context, node, hostname string) error {
	c.mu.Lock()
	from := "" // removed mid-move: the App Node it moved from
	if r, ok := c.hosts[hostname]; ok {
		node, from = r.node, r.from
	}
	c.replace(hostname, nil)
	certs := c.certificatesOn(node)
	var fromCerts Certificates
	if from != "" {
		fromCerts = c.certificatesOn(from)
	}
	start, done := c.queue(hostname)
	c.mu.Unlock()
	start()
	defer done()
	if from != "" {
		c.revoke(ctx, fromCerts, from, hostname)
	}
	if certs == nil {
		// shortcut: its files stay on an App Node that can't be reached; forget them when it connects if that bites.
		c.log.Warn("the certificates of a removed domain stay on its App Node, which can't be reached", "domain", hostname, "node", node)
		return nil
	}
	c.revoke(ctx, certs, node, hostname)
	if err := certs.Forget(ctx, hostname); err != nil {
		return fmt.Errorf("delete the certificates of %s: %w", hostname, err)
	}
	return nil
}

// Revoke deletes the Cloudflare Origin CA Certificate of hostname, a
// Domain of app that has left that authority, from its App Node, and has
// Cloudflare revoke it in the background, after the Track that stopped
// serving it. A failure is logged, and blocks nothing.
func (c *CertificateService) Revoke(ctx context.Context, app domain.App, hostname string) {
	node := c.serving.Node(ctx, app)
	c.mu.Lock()
	if r, ok := c.hosts[hostname]; ok {
		node = r.node
	}
	c.mu.Unlock()
	c.revokeOn(ctx, node, hostname)
}

// revokeOn is revoke on App Node node, in hostname's queue.
func (c *CertificateService) revokeOn(ctx context.Context, node, hostname string) {
	c.mu.Lock()
	certs := c.certificatesOn(node)
	start, done := c.queue(hostname)
	c.mu.Unlock()
	start()
	defer done()
	c.revoke(ctx, certs, node, hostname)
}

// revoke deletes hostname's Cloudflare Origin CA Certificate from certs,
// App Node node's, if they hold one, and has Cloudflare revoke it in the
// background; with certs nil, as while node can't be reached, it stays
// unrevoked, with a warning. Call it in hostname's queue, without c.mu.
func (c *CertificateService) revoke(ctx context.Context, certs Certificates, node, hostname string) {
	if certs == nil {
		c.log.Warn("an Origin CA certificate stays unrevoked on an App Node that can't be reached", "domain", hostname, "node", node)
		return
	}
	serial, err := certs.Discard(ctx, hostname, domain.AuthorityCloudflareOriginCA)
	if err != nil || serial == "" {
		if err != nil {
			c.log.Warn("delete an Origin CA certificate", "domain", hostname, "err", err)
		}
		return
	}
	go func() {
		ctx := context.WithoutCancel(ctx)
		conn, err := c.connections.CloudflareConnection(ctx)
		if err == nil {
			err = c.cloudflare.RevokeOriginCertificate(ctx, conn.Token, serial)
		}
		if err != nil {
			c.log.Warn("revoke an Origin CA certificate", "domain", hostname, "serial", serial, "err", err)
		}
	}()
}

// signOrigin gets hostname a Cloudflare Origin CA Certificate on certs,
// for r, in hostname's queue: its key and CSR are made there, and
// Cloudflare signs the CSR through the Cloudflare Connection, whose token
// stays here (ADR 0015). It stops once r is no longer hostname's request,
// unless the Certificate is signed: that one is installed, for the
// removal queued behind it to revoke.
func (c *CertificateService) signOrigin(ctx context.Context, certs Certificates, hostname string, r *certificateRequest) (time.Time, error) {
	c.mu.Lock()
	start, done := c.queue(hostname)
	c.mu.Unlock()
	start()
	defer done()
	installCtx := context.WithoutCancel(ctx)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-r.gone:
			cancel()
		case <-ctx.Done():
		}
	}()
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	conn, err := c.connections.CloudflareConnection(ctx)
	if errors.Is(err, domain.ErrNotFound) {
		return time.Time{}, errors.New("there is no Cloudflare Connection to sign it: set one up again in Settings")
	} else if err != nil {
		return time.Time{}, err
	}
	csr, err := certs.Request(ctx, hostname, domain.AuthorityCloudflareOriginCA)
	if err != nil {
		return time.Time{}, err
	}
	chain, err := c.cloudflare.SignOriginCertificate(ctx, conn.Token, hostname, csr)
	if err != nil {
		return time.Time{}, err
	}
	return certs.Install(installCtx, hostname, domain.AuthorityCloudflareOriginCA, chain)
}

func (c *CertificateService) obtain(ctx context.Context, hostname string, r *certificateRequest) {
	c.mu.Lock()
	certs := c.certificatesOn(r.node)
	c.mu.Unlock()
	var expires time.Time
	err := ErrNotConnected
	switch {
	case certs == nil:
	case r.authority == domain.AuthorityCloudflareOriginCA:
		expires, err = c.signOrigin(ctx, certs, hostname, r)
	default:
		// shortcut: not queued, as autocert can't be stopped and may take minutes, so a removal can delete the files of a request still running; queue it once Obtain stops on ctx.
		expires, err = certs.Obtain(ctx, hostname, r.authority)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hosts[hostname] != r {
		return // the Domain changed meanwhile
	}
	if err != nil && (errors.Is(err, ErrNotConnected) || c.certificatesOn(r.node) == nil) {
		r.waiting = true // no failure: its App Node is asked again once it connects
		return
	}
	if err != nil {
		c.log.Warn("certificate request failed", "domain", hostname, "authority", r.authority, "err", err)
		switch renewing := r.cert.Status == domain.CertificateIssued; {
		case renewing && r.cert.ExpiresAt.Sub(c.now()) > nearExpiry:
			// It stays issued, and the daily CheckExpiry tries again, as
			// autocert would.
		case renewing:
			c.failNearExpiry(hostname, r, *r.cert.ExpiresAt, err)
		default:
			c.fail(hostname, r, r.cert.ExpiresAt, err)
		}
		return
	}
	if expires.Sub(c.now()) <= nearExpiry {
		c.failNearExpiry(hostname, r, expires, nil)
		return
	}
	c.log.Info("certificate issued", "domain", hostname, "authority", r.authority, "expires", expires)
	c.issue(ctx, hostname, r, expires)
}

// issue has r served, its Certificate expiring at expires, and finishes
// the move it is part of in the background: one on Cloudflare Origin CA
// has its record switch to r's App Node, which it may have waited for
// (DNSService.Reached), even when the move was forgotten at a restart.
// Call it with c.mu held.
func (c *CertificateService) issue(ctx context.Context, hostname string, r *certificateRequest, expires time.Time) {
	r.cert, r.served, r.delay = issued(expires), r.authority, 0
	switch {
	case r.from != "":
		go c.moved(context.WithoutCancel(ctx), hostname, r.from)
		r.from = ""
	case r.authority == domain.AuthorityCloudflareOriginCA:
		go c.dns.SwitchDomain(context.WithoutCancel(ctx), hostname)
	}
}

// servesOn reports whether App Node node serves hostname's Certificate.
func (c *CertificateService) servesOn(node, hostname string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.hosts[hostname]
	return ok && r.node == node && r.served == r.authority
}

// moved finishes the move of Domain hostname from App Node from, now that
// its new App Node holds its Certificate: its DNS record switches there,
// and from's Cloudflare Origin CA Certificate, if any, is revoked.
func (c *CertificateService) moved(ctx context.Context, hostname, from string) {
	c.dns.SwitchDomain(ctx, hostname)
	c.revokeOn(ctx, from, hostname)
}

// failNearExpiry turns r failed: its Certificate, expiring at expires,
// has not been renewed, the last renewal failing with cause when known.
// Call it with c.mu held; it lets go of it while it notifies (fail).
func (c *CertificateService) failNearExpiry(hostname string, r *certificateRequest, expires time.Time, cause error) {
	c.log.Warn("certificate near expiry is not renewed", "domain", hostname, "authority", r.authority, "expires", expires)
	r.served = r.authority
	err := fmt.Errorf("the Certificate expires %s and renewing it keeps failing", expires.UTC().Format(time.RFC3339))
	if cause != nil {
		err = fmt.Errorf("%w: %w", err, cause)
	}
	c.fail(hostname, r, issued(expires).ExpiresAt, err)
}

// fail notifies of err, then, unless r was replaced meanwhile, turns it
// failed with err, still serving the Certificate expiring at expires if
// any, and schedules its next retry. Call it with c.mu held; it lets go
// of it while it notifies, which reads the database, so the Notification
// is there once r shows failed.
func (c *CertificateService) fail(hostname string, r *certificateRequest, expires *time.Time, err error) {
	c.mu.Unlock()
	c.notify(hostname, err)
	c.mu.Lock()
	if c.hosts[hostname] != r {
		return // removed, off, on none, or retried meanwhile
	}
	r.delay = min(max(2*r.delay, firstRetry), lastRetry)
	next := c.now().Add(r.delay).UTC()
	r.cert = domain.Certificate{Status: domain.CertificateFailed, ExpiresAt: expires, Error: err.Error(), NextRetryAt: &next}
	due := c.after(r.delay)
	go func() {
		if !fires(due, c.stopping) {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.hosts[hostname] != r {
			return // removed, off, on none, or retried meanwhile
		}
		r.cert = domain.Certificate{Status: domain.CertificatePending, ExpiresAt: r.cert.ExpiresAt}
		go c.obtain(context.Background(), hostname, r)
	}()
}

// notify records the Notification of hostname's failed Certificate; each
// retry that fails calls it, and the hourly limit keeps that to one an
// hour. Call it without c.mu.
func (c *CertificateService) notify(hostname string, failure error) {
	if c.notifications == nil {
		return
	}
	ctx := context.Background()
	c.mu.Lock()
	dashboard := hostname == c.dashboard
	c.mu.Unlock()
	if dashboard {
		subject := domain.NotificationSubject{ID: hostname, Name: hostname}
		if err := c.notifications.Notify(ctx, domain.NotificationCertificateFailed, subject, fmt.Sprintf("The Dashboard Domain %s can't get its Certificate: %v", hostname, failure)); err != nil {
			c.log.Error("notify of a failed certificate", "domain", hostname, "err", err)
		}
		return
	}
	app, _, err := appWithDomain(ctx, c.apps, hostname)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			c.log.Error("no notification of a failed certificate", "domain", hostname, "err", err)
		}
		return
	}
	project := projectName(ctx, c.projects, app.ProjectID)
	subject := domain.NotificationSubject{ID: hostname, Name: hostname, ProjectID: app.ProjectID, ProjectName: project, AppID: app.ID}
	message := fmt.Sprintf("%s of %s in %s can't get its Certificate: %v", hostname, app.Name, project, failure)
	if err := c.notifications.Notify(ctx, domain.NotificationCertificateFailed, subject, message); err != nil {
		c.log.Error("notify of a failed certificate", "domain", hostname, "err", err)
	}
}

// CheckExpiry, run daily, reads each issued Certificate as held now:
// autocert renews it in the background and reports a failed renewal to
// no one. A Certificate near expiry turns its Domain failed, and is
// retried as a failed request is. A Cloudflare Origin CA Certificate,
// which no autocert renews, is renewed here from 30 days before it
// expires, a failed renewal turning it failed only once near expiry.
func (c *CertificateService) CheckExpiry(ctx context.Context) {
	c.mu.Lock()
	var hostnames []string
	for hostname, r := range c.hosts {
		if r.cert.Status == domain.CertificateIssued {
			hostnames = append(hostnames, hostname)
		}
	}
	c.mu.Unlock()
	// Once an App Node can't be asked, its other Domains are left for the
	// next check: it costs one wait, not one per Domain.
	unanswered := map[string]bool{}
	for _, hostname := range hostnames {
		if node, asked := c.checkExpiry(ctx, hostname, unanswered); !asked {
			unanswered[node] = true
		}
	}
}

// checkExpiry is CheckExpiry for hostname, unless its App Node is one of
// unanswered; false when its App Node couldn't be asked.
func (c *CertificateService) checkExpiry(ctx context.Context, hostname string, unanswered map[string]bool) (node string, asked bool) {
	c.mu.Lock()
	r, ok := c.hosts[hostname]
	if !ok || r.cert.Status != domain.CertificateIssued || unanswered[r.node] {
		c.mu.Unlock()
		return "", true
	}
	certs := c.certificatesOn(r.node)
	start, done := c.queue(hostname)
	c.mu.Unlock()
	start()
	var expires time.Time
	held := false
	var err error
	if certs != nil {
		expires, held, err = certs.Held(ctx, hostname, r.authority)
	}
	done()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.log.Warn("ask an App Node for a certificate's expiry", "domain", hostname, "node", r.node, "err", err)
	}
	if c.hosts[hostname] != r || r.cert.Status != domain.CertificateIssued {
		return r.node, err == nil // the Domain changed meanwhile
	}
	if !held { // none held, or its App Node couldn't be asked: the last known expiry stands
		expires = *r.cert.ExpiresAt
	}
	if r.authority == domain.AuthorityCloudflareOriginCA && expires.Sub(c.now()) <= originRenewal {
		r.cert = issued(expires) // while it renews, as Let's Encrypt's does
		go c.obtain(context.WithoutCancel(ctx), hostname, r)
		return r.node, err == nil
	}
	if expires.Sub(c.now()) <= nearExpiry {
		c.failNearExpiry(hostname, r, expires, nil)
	} else {
		r.cert = issued(expires)
	}
	return r.node, err == nil
}

func issued(expires time.Time) domain.Certificate {
	expires = expires.UTC()
	return domain.Certificate{Status: domain.CertificateIssued, ExpiresAt: &expires}
}

// Lookup is the authority whose issued Certificate the first Node's
// HTTPS listener serves for hostname, and false when it serves none:
// hostname is unknown, another App Node's, off or on none, or its
// Certificate isn't issued yet. While a
// Domain switches authority, that is the previous authority's until the
// new one's is issued, and its own while one near expiry is renewed.
func (c *CertificateService) Lookup(hostname string) (authority domain.CertificateAuthority, issued bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.hosts[hostname]; ok && domain.IsFirstNode(r.node) && r.served != domain.AuthorityNone {
		return r.served, true
	}
	return domain.AuthorityNone, false
}

// Requested is the authority hostname gets its Certificate from on the
// first Node, AuthorityNone when it is to get none there (it is unknown,
// another App Node's, off or on none): only that authority may request
// it and answer its challenge.
func (c *CertificateService) Requested(hostname string) domain.CertificateAuthority {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.hosts[hostname]; ok && domain.IsFirstNode(r.node) {
		return r.authority
	}
	return domain.AuthorityNone
}

// TrackDashboard takes up hostname as the Dashboard Domain: it gets its
// Certificate from Let's Encrypt, on the first Node, as a Domain that's
// on does (see Track). A failed one is requested again at once.
func (c *CertificateService) TrackDashboard(ctx context.Context, hostname string) {
	c.mu.Lock()
	c.dashboard = hostname
	c.mu.Unlock()
	c.track(ctx, domain.FirstNodeID, domain.Domain{Hostname: hostname, Enabled: true, CertificateAuthority: domain.AuthorityLetsEncrypt})
}

// DropDashboard stops HTTPS for hostname, the Dashboard Domain no
// longer, and deletes its Certificates.
func (c *CertificateService) DropDashboard(ctx context.Context, hostname string) error {
	c.mu.Lock()
	if c.dashboard == hostname {
		c.dashboard = ""
	}
	c.mu.Unlock()
	return c.drop(ctx, domain.FirstNodeID, hostname)
}

// DashboardCertificate is how the Certificate of hostname, the Dashboard
// Domain, stands.
func (c *CertificateService) DashboardCertificate(hostname string) domain.Certificate {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r, ok := c.hosts[hostname]; ok && hostname == c.dashboard {
		return r.cert
	}
	return domain.Certificate{Status: domain.CertificateNone}
}

// DashboardServed reports whether host, in any case, is the Dashboard
// Domain and the first Node serves it a Certificate: a TLS client can
// trust the Dashboard there.
func (c *CertificateService) DashboardServed(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.hosts[host]
	return ok && host != "" && host == c.dashboard && r.served != domain.AuthorityNone
}

// fill sets how each of app's Domains' Certificate stands.
func (c *CertificateService) fill(app *domain.App) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, d := range app.Domains {
		if r, ok := c.hosts[d.Hostname]; ok {
			app.Domains[i].Certificate = r.cert
		} else {
			app.Domains[i].Certificate = domain.Certificate{Status: domain.CertificateNone}
		}
	}
}

// nodeCertificates are added App Node id's Certificates, reached through
// its Node agent's link while it is connected.
type nodeCertificates struct {
	nodes *NodeService
	id    string
}

func (c nodeCertificates) Obtain(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, error) {
	link, err := c.nodes.link(c.id)
	if err != nil {
		return time.Time{}, err
	}
	return link.Obtain(ctx, hostname, authority)
}

func (c nodeCertificates) Held(ctx context.Context, hostname string, authority domain.CertificateAuthority) (time.Time, bool, error) {
	link, err := c.nodes.link(c.id)
	if err != nil {
		return time.Time{}, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return link.Held(ctx, hostname, authority)
}

func (c nodeCertificates) Request(ctx context.Context, hostname string, authority domain.CertificateAuthority) ([]byte, error) {
	link, err := c.nodes.link(c.id)
	if err != nil {
		return nil, err
	}
	return link.Request(ctx, hostname, authority)
}

func (c nodeCertificates) Install(ctx context.Context, hostname string, authority domain.CertificateAuthority, chain []byte) (time.Time, error) {
	link, err := c.nodes.link(c.id)
	if err != nil {
		return time.Time{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return link.Install(ctx, hostname, authority, chain)
}

func (c nodeCertificates) Discard(ctx context.Context, hostname string, authority domain.CertificateAuthority) (string, error) {
	link, err := c.nodes.link(c.id)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return link.Discard(ctx, hostname, authority)
}

func (c nodeCertificates) Forget(ctx context.Context, hostname string) error {
	link, err := c.nodes.link(c.id)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
	defer cancel()
	return link.Forget(ctx, hostname)
}
