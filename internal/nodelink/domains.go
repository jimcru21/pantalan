package nodelink

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// domains is what an App Node's Node agent knows of the Domains it
// serves: Pantalan's pushes, kept in memory only, so a restarted Node
// agent serves nothing until it is connected again.
type domains struct {
	dmu   sync.Mutex
	table []service.NodeDomain
	// certs is, by hostname, the authority each Domain gets its
	// Certificate from and the one whose issued Certificate is served
	// ("" for none yet): the previous authority's while a switch waits.
	certs map[string]hostCertificate
}

type hostCertificate struct {
	requested, served domain.CertificateAuthority
}

// Lookup is the authority whose issued Certificate the Node serves for
// hostname, and false when it serves none (letsencrypt.Domains).
func (a *Agent) Lookup(hostname string) (domain.CertificateAuthority, bool) {
	a.dmu.Lock()
	defer a.dmu.Unlock()
	if c := a.certs[hostname]; c.served != "" {
		return c.served, true
	}
	return domain.AuthorityNone, false
}

// Requested is the authority hostname gets its Certificate from,
// AuthorityNone when none (letsencrypt.Domains).
func (a *Agent) Requested(hostname string) domain.CertificateAuthority {
	a.dmu.Lock()
	defer a.dmu.Unlock()
	if c, ok := a.certs[hostname]; ok {
		return c.requested
	}
	return domain.AuthorityNone
}

// HasCertificate is the proxy's question: is hostname served over HTTPS?
func (a *Agent) HasCertificate(hostname string) bool {
	_, ok := a.Lookup(hostname)
	return ok
}

// servesDomains answers, and reports false, when the Node serves none.
func (a *Agent) servesDomains(w http.ResponseWriter) bool {
	if a.Proxy == nil {
		http.Error(w, "this Node serves no Domains", http.StatusNotFound)
		return false
	}
	return true
}

// serveDomains has the proxy serve the table Pantalan sends, all the
// Domains the Node serves, in place of what it served before. A Domain
// gets the Certificate the table says; one held already is served at
// once, as after the Node agent restarts.
func (a *Agent) serveDomains(w http.ResponseWriter, r *http.Request) {
	if !a.servesDomains(w) {
		return
	}
	var table []service.NodeDomain
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<20)).Decode(&table); err != nil {
		http.Error(w, "read the Domains: "+err.Error(), http.StatusBadRequest)
		return
	}
	a.dmu.Lock()
	defer a.dmu.Unlock()
	if r.Context().Err() == nil {
		a.applyDomains(r, table)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *Agent) withdrawAppDomains(w http.ResponseWriter, r *http.Request) {
	if !a.servesDomains(w) {
		return
	}
	app := r.URL.Query().Get("app_id")
	if app == "" {
		http.Error(w, "choose an App", http.StatusBadRequest)
		return
	}
	a.dmu.Lock()
	defer a.dmu.Unlock()
	if r.Context().Err() != nil {
		return
	}
	a.table = slices.DeleteFunc(a.table, func(d service.NodeDomain) bool {
		if d.AppID != app {
			return false
		}
		delete(a.certs, d.Hostname)
		return true
	})
	a.Proxy.SetAppRoutes(a.table)
	w.WriteHeader(http.StatusNoContent)
}

// The caller holds dmu across policy and route installation.
func (a *Agent) applyDomains(r *http.Request, table []service.NodeDomain) {
	if a.certs == nil {
		a.certs = map[string]hostCertificate{}
	}
	for _, d := range table {
		if d.Authority == "" || d.Authority == domain.AuthorityNone {
			delete(a.certs, d.Hostname) // HTTPS stops at once; its files stay
			continue
		}
		c := a.certs[d.Hostname]
		c.requested = d.Authority
		if c.served == "" {
			if _, ok, _ := a.Certificates.Held(r.Context(), d.Hostname, d.Authority); ok {
				c.served = d.Authority
			}
		}
		a.certs[d.Hostname] = c
	}
	if r.Context().Err() == nil {
		a.Proxy.SetAppRoutes(table)
		a.table = table
	}
}

// takeTraffic answers the Traffic the proxy counted for each App since
// the last take, and starts it counting again.
func (a *Agent) takeTraffic(w http.ResponseWriter, _ *http.Request) {
	if !a.servesDomains(w) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(a.Proxy.TakeTraffic())
}

// checkHealth accepts checks from Pantalan releases that send only an upstream.
func (a *Agent) checkHealth(w http.ResponseWriter, r *http.Request) {
	upstream, path, strict := strings.Cut(r.URL.Query().Get("upstream"), "/")
	probe := service.HTTPProbe{Upstream: upstream}
	if strict {
		probe.Policy.Path = "/" + path
	}
	a.waitHealthy(w, r, probe)
}

func (a *Agent) checkHealthProbe(w http.ResponseWriter, r *http.Request) {
	var probe service.HTTPProbe
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, callLimit)).Decode(&probe); err != nil || probe.Upstream == "" || probe.ContainerID == "" {
		http.Error(w, "invalid HTTP health check", http.StatusBadRequest)
		return
	}
	if err := probe.Policy.Validate(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.waitHealthy(w, r, probe)
}

func (a *Agent) waitHealthy(w http.ResponseWriter, r *http.Request, probe service.HTTPProbe) {
	if a.Health == nil {
		http.Error(w, "this Node is not an App Node", http.StatusServiceUnavailable)
		return
	}
	if err := a.Health.Wait(r.Context(), probe); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// obtain requests the Certificate of the hostname in the query from its
// authority, and answers when it expires, or the authority's error. Only
// that expiry crosses the link: the Certificate and its key stay here.
func (a *Agent) obtain(w http.ResponseWriter, r *http.Request) {
	if !a.servesDomains(w) {
		return
	}
	if a.NoHTTPS != nil {
		http.Error(w, "the Node isn't serving HTTPS: "+a.NoHTTPS.Error(), http.StatusServiceUnavailable)
		return
	}
	host, authority := r.URL.Query().Get("hostname"), domain.CertificateAuthority(r.URL.Query().Get("authority"))
	a.dmu.Lock()
	if a.certs == nil {
		a.certs = map[string]hostCertificate{}
	}
	c := a.certs[host]
	c.requested = authority // its challenge is answered only for this authority
	a.certs[host] = c
	a.dmu.Unlock()
	expires, err := a.Certificates.Obtain(r.Context(), host, authority)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	a.dmu.Lock()
	if c, ok := a.certs[host]; ok && c.requested == authority {
		c.served = authority
		a.certs[host] = c
	}
	a.dmu.Unlock()
	io.WriteString(w, expires.Format(time.RFC3339Nano))
}

// request makes and keeps a new key for the Certificate of the hostname
// in the query from its authority, and answers its CSR. The key stays
// here: Pantalan has the CSR signed and sends back only the Certificate.
func (a *Agent) request(w http.ResponseWriter, r *http.Request) {
	if !a.servesDomains(w) {
		return
	}
	if a.NoHTTPS != nil {
		http.Error(w, "the Node isn't serving HTTPS: "+a.NoHTTPS.Error(), http.StatusServiceUnavailable)
		return
	}
	host, authority := r.URL.Query().Get("hostname"), domain.CertificateAuthority(r.URL.Query().Get("authority"))
	a.dmu.Lock()
	if a.certs == nil {
		a.certs = map[string]hostCertificate{}
	}
	c := a.certs[host]
	c.requested = authority
	a.certs[host] = c
	a.dmu.Unlock()
	csr, err := a.Certificates.Request(r.Context(), host, authority)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	w.Write(csr)
}

// install keeps the chain in the body, signed for the key of the latest
// request, as the Certificate of the hostname in the query from its
// authority, serves it, and answers when it expires.
func (a *Agent) install(w http.ResponseWriter, r *http.Request) {
	if !a.servesDomains(w) {
		return
	}
	host, authority := r.URL.Query().Get("hostname"), domain.CertificateAuthority(r.URL.Query().Get("authority"))
	chain, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read the Certificate: "+err.Error(), http.StatusBadRequest)
		return
	}
	expires, err := a.Certificates.Install(r.Context(), host, authority, chain)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	a.dmu.Lock()
	if c, ok := a.certs[host]; ok && c.requested == authority {
		c.served = authority
		a.certs[host] = c
	}
	a.dmu.Unlock()
	io.WriteString(w, expires.Format(time.RFC3339Nano))
}

// discard stops serving the Certificate of the hostname in the query
// from its authority, deletes it and its keys, and answers its serial
// number, nothing when none was held.
func (a *Agent) discard(w http.ResponseWriter, r *http.Request) {
	if !a.servesDomains(w) {
		return
	}
	host, authority := r.URL.Query().Get("hostname"), domain.CertificateAuthority(r.URL.Query().Get("authority"))
	a.dmu.Lock()
	if c, ok := a.certs[host]; ok && c.served == authority {
		c.served = ""
		a.certs[host] = c
	}
	a.dmu.Unlock()
	serial, err := a.Certificates.Discard(r.Context(), host, authority)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	io.WriteString(w, serial)
}

// held answers when the Certificate held for the hostname in the query
// from its authority expires, or 404 when none is held.
func (a *Agent) held(w http.ResponseWriter, r *http.Request) {
	if !a.servesDomains(w) {
		return
	}
	expires, ok, err := a.Certificates.Held(r.Context(), r.URL.Query().Get("hostname"), domain.CertificateAuthority(r.URL.Query().Get("authority")))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !ok {
		http.Error(w, "no Certificate is held", http.StatusNotFound)
		return
	}
	io.WriteString(w, expires.Format(time.RFC3339Nano))
}

// forget stops HTTPS for the hostname in the query and deletes its
// Certificates and keys.
func (a *Agent) forget(w http.ResponseWriter, r *http.Request) {
	if !a.servesDomains(w) {
		return
	}
	host := r.URL.Query().Get("hostname")
	a.dmu.Lock()
	delete(a.certs, host)
	a.dmu.Unlock()
	if err := a.Certificates.Forget(r.Context(), host); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
