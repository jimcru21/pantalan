# App proxy and WAF: which reverse proxy should Pantalan use?

Researched 2026-12-08 for issue #113 ("HTTPS for App domains, and the Dashboard on its own domain, through the built-in proxy").
Sources are primary: official docs, repos, READMEs, pkg.go.dev, license files. Numbers in brackets point to the Sources list at the end.
Licenses are the SPDX id GitHub reports for each repo unless a license file is cited.

## Answer

**Keep the built-in Go proxy. Add HTTPS with `autocert` now, behind a two-method certificate interface, and switch that one piece to CertMagic only when wildcard or DNS-01 certificates are wanted.** This is what issue #113 proposes. The alternatives do not beat it for one Node and one binary.

The facts that decide it:

1. **Only the Go options keep the one-binary install.** Caddy (as a server), Traefik, nginx, Angie, HAProxy, Envoy, BunkerWeb and SafeLine are each a second process or container that Pantalan would have to install, configure, upgrade and watch. Pingora is a Rust framework, so it cannot be linked into a Go binary [P1].
2. **`autocert` covers both requirements with no new dependency.** It is in `golang.org/x/crypto`, which is already in `go.mod`. It obtains and renews certificates with the `tls-alpn-01` or `http-01` challenge, and asks a `HostPolicy` function before each new certificate, so "only domains of Apps that exist, plus the Dashboard's domain" is a lookup in the existing route map [A1]. kamal-proxy, the proxy Basecamp built for the same job (one server, host-based routing, zero-downtime swaps), makes the same choice: Go standard library proxy plus `autocert` [K1][K3].
3. **The best security path is also in-process.** Coraza (OWASP, Go, Apache-2.0) ships `WrapHandler(waf coraza.WAF, h http.Handler) http.Handler` [C2]. It wraps the proxy's handler directly. The OWASP Core Rule Set v4 comes as an embeddable Go `fs.FS` [C1][C6]. Every other proxy reaches Coraza through a plugin whose own README or the Coraza README marks as "needs a maintainer" or "experimental" (Caddy, Traefik WASM, HAProxy SPOE, nginx via libcoraza) [C1].

What this choice does not give: wildcard certificates (needs DNS-01, which `autocert` lacks [A1][L1]) and HTTP/3 (not in `net/http`; kamal-proxy adds it with `quic-go` [K2][G2]). Both can be added later without changing the proxy.

Second choice, if the Admin-facing security features become the main goal and one binary stops mattering: **Caddy embedded as a Go library**. It brings on-demand TLS, HTTP/3 and compiled-in Coraza and CrowdSec modules, at the cost of a very large dependency tree [CD4][CD6].

### Follow-up (same day): CrowdSec and multiple Nodes

The recommendation does not change.

- **CrowdSec: optional integration, not bundled.** Its engine is a separate daemon with its own database, hub and cloud account [CS9][CS12]. The only documented Go library is the bouncer client [CS2]. Pantalan should offer a switch that works when the Admin has installed CrowdSec: check a ban list in the proxy, and write an access log CrowdSec can read. See "CrowdSec in depth".
- **Multiple Nodes: one proxy per Node, inside the agent.** That keeps today's design (host process, loopback port, one bridge network per Project) on every Node. This is how Kamal, Coolify and Dokploy's remote servers work [K6][CO1][DK2]. Docker Swarm fits a containerised proxy such as Traefik better than a host-process proxy, and Coolify is removing its Swarm support [CO2]. See "Multiple Nodes".
- **What multi-node changes is the certificate half, not the proxy.** `autocert`'s `Cache` has no lock [A1]; CertMagic's `Storage` includes a distributed lock and solves challenges across instances [CM3][CM1]. Switch to CertMagic at the point where one domain is served by more than one Node. This is one more reason to keep certificates behind a small interface from the start.

## Comparison

| Candidate | Route change at runtime | Automatic HTTPS | In Pantalan's process? | License | WebSocket / HTTP2 / HTTP3 | Security add-ons |
|---|---|---|---|---|---|---|
| 1. Built-in proxy + `autocert` | Already atomic in memory (`SetRoute` etc.). No reload. | `tls-alpn-01`, `http-01`. Per-host policy function. No DNS-01, no wildcard [A1] | Yes. No new dependency | BSD-3-Clause (Go x/crypto) [A1] | WS yes [G1]. H2 automatic over TLS [G2]. H3 no (needs `quic-go`) | Coraza as `net/http` middleware [C2]; `x/time/rate` [G3]; CrowdSec via `go-cs-bouncer` + CrowdSec daemon [CS2] |
| 2. Built-in proxy + CertMagic | Same | HTTP, TLS-ALPN and DNS challenges; wildcard; on-demand; multiple CAs; ARI [CM1] | Yes. Adds 11 direct modules [CM2] | Apache-2.0 | Same as 1 | Same as 1 |
| 3a. Caddy, separate server | Admin API `POST /load`; zero downtime, rollback on failure [CD2] | All three challenges, on-demand TLS with an `ask` endpoint, wildcard via DNS [CD1][CD3] | No. Second process | Apache-2.0 | H1/H2/H3 by default [CD5] | Coraza and CrowdSec modules, each needs a custom `xcaddy` build [C3][CS3]; rate limit is also an add-on module [CD7] |
| 3b. Caddy, embedded library | `caddy.Load(json, force)` in-process [CD4] | Same as 3a | Yes, but about 168 `require` lines in Caddy's `go.mod` [CD6] | Apache-2.0 | Same as 3a | Same modules, compiled in by import |
| 4. Traefik | Docker labels or watched files; "No restarts" [T1][T3] | HTTP-01, TLS-ALPN-01, DNS-01; wildcard with DNS [T2] | No. Second process/container | MIT | WS, H2 [T1]; H3 option on entrypoints [T6] | Built-in `rateLimit` middleware [T4]; Coraza WASM plugin is "early stages" [C5]; CrowdSec plugin [CS4] |
| 5. nginx (+ Angie, OpenResty) | `HUP` reload: new workers start, old ones finish their requests [N1] | nginx: `ngx_http_acme_module`, a separate Rust-built module; no wildcard [N2][N3]. Angie: built-in, http/dns/alpn, wildcard with dns [AN1]. OpenResty: `lua-resty-acme` [OR1] | No. Second process | BSD-2-Clause (nginx, Angie) | WS [N5]; H3 "experimental" in nginx [N4], "production-ready" in Angie [AN2] | `limit_req` [N6]; ModSecurity v3 connector [M2]; CrowdSec bouncer [CS1]; BunkerWeb is this stack packaged [B1] |
| 6. HAProxy | Runtime API (`add server`, maps) over a socket [H2] | Native ACME was "experimental", HTTP-01 only, in 3.2 [H1] | No. Second process | GPL-2.0 with LGPL headers [H5] | WS, H2, H3 [H3] | Stick-table rate limits [H4]; Coraza SPOA daemon ("experimental") [C4][C1]; CrowdSec SPOA bouncer [CS5] |
| 7. Envoy | xDS APIs from a management server [E1] | No built-in ACME found (not verified) | No. Second process plus a control plane | Apache-2.0 | H3 downstream supported [E4] | Local rate limit filter [E2]; Coraza proxy-wasm filter [C7]; Envoy's Wasm filter is "experimental" [E3] |
| 8a. Pingora | You write the proxy in Rust; graceful restart hands sockets to a new process [P2] | None listed in its README [P1] | No. Rust framework | Apache-2.0 | H1/H2, gRPC, WebSocket [P1] | `pingora-limits` crate [P3]. No Coraza path found |
| 8b. kamal-proxy | `kamal-proxy deploy` over a unix-socket RPC; health check, switch, drain [K1][K4] | `autocert`; on-demand TLS via an approval URL; custom certs [K1][K3] | No. Separate binary; code is under `internal/`, so not importable [K5] | MIT | H3 via `quic-go` [K2] | None in its README [K1] |
| 8c. Zoraxy | Web UI | ACME with auto-renew; DNS challenge via lego [Z1] | No. Standalone app | AGPL-3.0 | WS, H2 [Z1] | IP/country blacklist and whitelist; plugins [Z1] |
| 8d. BunkerWeb | Its own scheduler/UI | Let's Encrypt automation [B1] | No. nginx-based stack | AGPL-3.0 [B1] | nginx's | ModSecurity + OWASP CRS, request limits built in; PRO tier exists [B1] |
| 8e. SafeLine | Its own UI | not verified | No. Multi-container product | GPL-3.0 (repo) | not verified | Its own detection engine; PRO edition [S1] |

Resource footprint: none of the sources read for this note state memory or CPU figures for these proxies, so none are given.

## Per-candidate notes

### 1. Built-in Go proxy + autocert

- **Routes.** No change needed. The existing in-memory swap is the mechanism kamal-proxy and Caddy also use in spirit: replace config atomically, no listener restart.
- **Certificates.** `autocert.Manager` "obtains and refreshes certificates automatically using tls-alpn-01 or http-01 challenge types" [A1]. `Manager.HTTPHandler(fallback)` answers `http-01` on port 80 and passes other requests to the fallback, so port 80 can keep serving Apps [A1].
- **Which hosts.** `HostPolicy` is called before each new certificate. If it is nil, any host is allowed, which the docs call "not recommended" [A1]. Pantalan must set it to check the route map and the Dashboard's domain.
- **Storage.** `autocert.DirCache` stores certificates in a directory (created `0700`). `Cache` is a three-method interface, so a SQLite-backed cache is possible [A1].
- **When issuance happens.** `GetCertificate` is the TLS hook, so a certificate is requested at the first handshake for a host. Its doc says "All other fields of hello are ignored" besides `ServerName` [A1]. So Pantalan can call it itself when a domain is added, to issue early and capture the error for the Dashboard. This is an inference from the documented API, not something tested here.
- **Limits.** `HostWhitelist` matches exact names only; no wildcard, no DNS-01 [A1]. Let's Encrypt issues wildcards only through DNS-01 [L1].
- **Protocols.** `ReverseProxy` proxies WebSocket upgrades since Go 1.12 [G1]. `net/http` enables HTTP/2 automatically when serving HTTPS [G2]. The `net/http` docs describe HTTP/1 and HTTP/2 only [G2].
- **Dashboard.** It is one more host in the route map and in `HostPolicy`. The `:8443` self-signed listener can stay as the way in before a domain is set.

### 2. Built-in Go proxy + CertMagic

- Same proxy; different certificate manager. CertMagic is "the same library used by the Caddy Web Server" [CM1].
- Adds: HTTP, TLS-ALPN and DNS challenges; wildcard certificates; on-demand issuance with a `DecisionFunc`; multiple issuers; ARI; OCSP stapling; built-in throttling of CA calls (default 10 per minute) [CM1].
- `Config.ManageAsync(ctx, names)` issues in the background and retries with backoff; `Config.TLSConfig()` plugs into a normal `http.Server` [CM3].
- Cost: its `go.mod` requires 11 modules Pantalan does not have today (zap, miekg/dns, libdns, acmez, zerossl, blake3, cpuid and others) [CM2]. This is the "Standard library first" trade-off.
- Take it when wildcard certificates (one certificate for `*.apps.example.com`) or DNS-01 are wanted. That also sidesteps the Let's Encrypt limit of 50 certificates per registered domain every 7 days [L2].

### 3. Caddy

- **Separate server.** Config goes in through the admin API on `localhost:2019`. `POST /load` "blocks until the reload completes or fails. Configuration changes are lightweight, efficient, and incur zero downtime. If the new config fails for any reason, the old config is rolled back" [CD2]. Reloads are atomic; two configs run side by side for a moment [CD8].
- **HTTPS.** Automatic for every site with a host name; redirects HTTP to HTTPS; Let's Encrypt or ZeroSSL; HTTP, TLS-ALPN and DNS challenges [CD1]. On-demand TLS asks an HTTP endpoint whether a domain may get a certificate [CD3]. Pantalan could be that endpoint.
- **Embedded.** The Go package exports `Run(cfg *Config)`, `Load(cfgJSON []byte, forceReload bool)`, `Stop()` and `Validate` [CD4]. This keeps one binary. Caddy's `go.mod` has about 168 `require` lines [CD6], against Pantalan's two real dependencies.
- **Plugins need a custom build.** Coraza, CrowdSec and rate limiting are modules added with `xcaddy build --with ...` [C3][CS3][CD7]. With a stock Caddy package from a distro, none of them are present. With Caddy embedded, they are plain Go imports.
- HTTP/1.1, HTTP/2 and HTTP/3 are "all supported by default" [CD5].

### 4. Traefik

- Coolify: "Traefik is Coolify's default integrated reverse proxy"; it generates routes as container labels and keeps file-provider config under `/data/coolify/proxy/dynamic/` [T7]. Dokploy uses Traefik's file provider for Apps ("supports hot reloading") and Docker labels for Compose [T8].
- Routes update from Docker labels or watched files without a restart [T1][T3].
- ACME resolver supports `httpChallenge`, `tlsChallenge` and `dnsChallenge`; wildcard domains need DNS; state is one `acme.json` file [T2].
- Built-in `rateLimit` middleware with average, burst, source criterion and optional Redis [T4]. Plugins run in Yaegi (interpreted Go) or WASM [T5].
- For Pantalan it means a second process, a label or file sync layer, and a second place where certificates live. The current architecture note already names this cost.
- On-demand issuance (certificate at first handshake for unknown hosts): not verified.

### 5. nginx, Angie, OpenResty

- **nginx.** Config changes need a file rewrite and `HUP`. nginx starts new workers and asks old ones to shut down gracefully; old workers finish current requests [N1]. So long-lived WebSocket connections keep old workers alive until they end.
- **nginx ACME.** `ngx_http_acme_module` is a separate module in its own repo, built with a Rust toolchain. It implements RFC 8555 with the limitation "Only HTTP-01 challenge type is supported", plus the TLS-ALPN extension (RFC 8737). "Regular expressions and wildcards are not supported" in server names [N2][N3]. Whether distro packages for Debian 12/13 and Ubuntu 24.04/26.04 ship it: not verified. The older route is certbot beside nginx.
- **Angie** (nginx fork, BSD-2-Clause [AN3]). Built-in ACME client with `challenge=dns|http|alpn`; "Wildcard domains are supported only with challenge=dns" [AN1]. Its docs claim "production-ready HTTP/3" [AN2]. Managing proxied servers through the RESTful dynamic configuration API is listed under "Additional Angie PRO Features", the commercial version [AN2]. So open-source Angie still changes routes by reload.
- **OpenResty.** `lua-resty-acme` supports `http-01` and `tls-alpn-01`, and `dns-01` for wildcards, with a `domain_whitelist` or callback [OR1]. Routes can be dynamic in Lua. Its license was not detected by GitHub: not verified.
- nginx's HTTP/3 module is "experimental" and "not built by default" [N4]. Rate limiting is `limit_req` (leaky bucket) [N6].

### 6. HAProxy

- Runtime API over a socket: `add server`, `set map`, `add map` and more, without a reload [H2].
- ACME: HAProxy 3.2 added it as "experimental", requiring `expose-experimental-directives`, HTTP-01 only, with DNS-01 "later through the Data Plane API" [H1]. State in releases after 3.2: not verified.
- License: GPL v2, with LGPL on exportable headers and an OpenSSL exception [H5]. It runs as a separate process, so this does not affect Pantalan's own license.
- WebSocket, HTTP/2 and HTTP/3 over QUIC are documented [H3]. Rate limiting uses stick tables [H4].
- Each add-on (Coraza SPOA, CrowdSec SPOA) is one more daemon beside HAProxy [C4][CS5].

### 7. Envoy

- Built for fleets. Dynamic config comes through xDS APIs from a management server, or from files; listener changes otherwise use hot restart [E1]. Pantalan would have to be the xDS server or write files.
- No built-in ACME client was found in the docs read. Not verified either way.
- Strong security hooks (local rate limit [E2], proxy-wasm), but the Wasm filter is "experimental and is currently under active development" [E3].
- Too much machinery for one Node.

### 8. Pingora, kamal-proxy and others

- **Pingora.** "A Rust framework to build fast, reliable and programmable networked systems" [P1]. It is a library for writing a proxy, not a proxy to configure. The README lists HTTP/1 and 2, gRPC, WebSocket and graceful reload; it lists no ACME [P1]. Graceful upgrade passes listening sockets to a new process [P2]. Rate limiting is a crate [P3]. Using it means writing and shipping a second program in Rust.
- **kamal-proxy.** The closest design match. "A tiny HTTP proxy, designed to make it easy to coordinate zero-downtime deployments" [K1].
  - `kamal-proxy deploy service --target host:port --host app.example.com` registers a target, health-checks it (`GET /up`), switches traffic, then waits for the old target to drain [K1]. Commands travel over `net/rpc` on a unix socket [K4].
  - `--tls` gets certificates automatically and "requires that hosts are specified"; the code uses `autocert.Manager` with `autocert.DirCache` and `autocert.HostWhitelist` [K1][K3]. On-demand TLS asks a URL (2 s timeout) before issuing [K1].
  - HTTP/3 comes from `quic-go/http3` [K2]. Slow-client timeouts are built in (`--read-header-timeout`, `--idle-timeout`, `--request-body-timeout`) [K1].
  - In Kamal it runs as a container on ports 80 and 443; upgrading it with `kamal proxy reboot` "is going to cause a small outage" [K6][K7].
  - All code is under `internal/`, so Go will not let Pantalan import it [K5]. Using it means a second process. It has no WAF or rate limiting [K1].
  - Use it as a reference design, not a dependency: Pantalan's proxy already does the routing half, and its certificate half is `autocert`.
- **Zoraxy.** A Go reverse proxy with a web UI, ACME, WebSocket, IP and country lists and a plugin system; AGPL-3.0 [Z1]. It is a competing admin tool, not a component.
- **BunkerWeb, SafeLine.** See the security section.

## Security features (future release)

### Coraza (OWASP, Go)

- "Written in Go, supports ModSecurity SecLang rulesets and is 100% compatible with the OWASP Core Rule Set v4"; older CRS versions are not compatible [C1]. License Apache-2.0. Its `go.mod` says `go 1.26.0`, the same as Pantalan [C8].
- **As plain `net/http` middleware: yes.** Package `github.com/corazawaf/coraza/v3/http` exports `func WrapHandler(waf coraza.WAF, h http.Handler) http.Handler` [C2]. The wrapper keeps `http.Hijacker` working and skips response inspection after a hijack, so WebSocket upgrades through `ReverseProxy` should pass [C9]. Not tested here.
- **CRS in the binary.** `coraza-coreruleset` packages CRS v4 as Go modules exposing an `fs.FS`; pass it to `WithRootFS`, then `Include @coraza.conf-recommended`, `@crs-setup.conf.example` and `@owasp_crs/*.conf` [C6]. The recommended config ships in `DetectionOnly`, which suits a first release [C6]. CRS itself is Apache-2.0 [C10].
- **Per-App policy.** One `coraza.WAF` per rule configuration; wrap each route's handler or pick by host. This is a design note, not a documented feature.
- **Other integrations, with the status the Coraza README gives them** [C1]:
  - Caddy plugin: "stable, needs a maintainer". Needs `xcaddy build --with github.com/corazawaf/coraza-caddy/v2` and `order coraza_waf first` [C3].
  - proxy-wasm (Envoy): "stable, still under development". Built with TinyGo 0.34.0; "higher versions are currently not supported" [C7].
  - Traefik WASM: "experimental, needs a maintainer". Its own README says it "is still in early stages" and points to a native integration from Traefik Labs for production [C5]. Whether that native WAF is in open-source Traefik Proxy or only in Traefik Hub: not verified.
  - HAProxy SPOE: "experimental". A separate `coraza-spoa` daemon [C4].
  - libcoraza (C library, for nginx): "experimental".

### ModSecurity v3 (libmodsecurity)

- Trustwave transferred custodianship to OWASP; the transition began 2024-01-25 [M1]. The repo is `owasp-modsecurity/ModSecurity`, Apache-2.0, with pushes in December 2026 [M3].
- It is a C++ library. nginx needs the separate `ModSecurity-nginx` connector, compiled as a static or dynamic module against the matching nginx source [M2].
- For a Go binary this means cgo and a system library. Coraza exists to avoid that.

### CrowdSec

- CrowdSec itself is MIT: an engine that reads logs and HTTP requests, makes decisions, and shares a community blocklist [CS6]. It is a separate daemon with a Local API (LAPI).
- Remediation components ("bouncers") fetch decisions from the LAPI with an API key, in `live` mode (one query per check) or `stream` mode (local cache, periodic sync) [CS1].
- **In-process Go: yes, for the bouncer half.** `github.com/crowdsecurity/go-cs-bouncer` (MIT) offers `StreamBouncer` and `LiveBouncer` [CS2]. Pantalan could keep banned IPs in memory and check them in the proxy. The CrowdSec engine still has to run on the Node as its own service. No way to embed the engine was found.
- **AppSec (CrowdSec's WAF).** The bouncer forwards each request to the AppSec component; it supports virtual patching and legacy ModSecurity rules [CS7]. First-party AppSec-capable bouncers: Nginx, OpenResty, Apache, Traefik, HAProxy SPOA [CS1].
- Per proxy: Traefik plugin (Apache-2.0, ban and captcha, AppSec) [CS4]; Caddy module by a third party (Apache-2.0, needs `xcaddy`) [CS3]; nginx bouncer (MIT) [CS8]; HAProxy SPOA bouncer (MIT) [CS5].

### Rate limiting and basic protections, native

| Candidate | Native |
|---|---|
| Built-in Go proxy | Nothing built in. `golang.org/x/time/rate` is a token bucket [G3]. `net/http` has server timeouts and `MaxBytesReader` [G2]. kamal-proxy shows the timeout set worth copying [K1]. |
| Caddy | Not in the standard build; `mholt/caddy-ratelimit` (sliding window, zones) via `xcaddy` [CD7] |
| Traefik | `rateLimit` middleware [T4] |
| nginx / Angie | `limit_req`, leaky bucket [N6] |
| HAProxy | Stick tables: by IP, path, parameter, response status [H4] |
| Envoy | Local rate limit filter [E2] |
| Pingora | `pingora-limits` crate [P3] |
| kamal-proxy | Client timeouts only [K1] |

### Other products

- **BunkerWeb.** nginx-based web server with "integrated ModSecurity WAF with the OWASP Core Rule Set", Let's Encrypt automation and request limits. **AGPL-3.0.** Has a paid PRO version [B1]. It is a whole stack to run in front of Apps, not a library. Bundling AGPL software with Pantalan needs a license review.
- **SafeLine.** Self-hosted WAF and reverse proxy with bot challenges and "dynamic protection". Repo license GPL-3.0; a PRO edition exists [S1]. Whether the detection engine's source is in the repo: not verified. Multi-container product; not embeddable.
- **open-appsec.** Machine-learning WAF, Apache-2.0. Deploys "as an add-on" to NGINX, Kong, APISIX or Envoy through an attachment plus an agent process [O1]. No Go-library path, so it only fits if Pantalan fronted Apps with one of those proxies.

### What this means for the choice

- With the built-in proxy, the future security release is: Coraza middleware + embedded CRS (in-process, Apache-2.0), a token-bucket limiter per IP, and an optional CrowdSec bouncer for Admins who run CrowdSec. One binary stays one binary.
- Embedded Caddy reaches the same set through modules, plus CrowdSec AppSec, with far more dependencies.
- Every other candidate adds a proxy process and, for WAF, usually a third process (SPOA daemon, CrowdSec, agent).

## CrowdSec in depth

### Parts, and what runs where

- **Log Processor** (the agent). "Handles detection. It analyzes logs from various data sources and HTTP requests from compatible web servers" [CS9].
- **AppSec component.** "Part of the Log Processor. It filters HTTP requests from compatible web servers" [CS9]. This is CrowdSec's WAF.
- **Local API (LAPI).** The middleman: log processors push alerts and decisions to its database; remediation components read decisions from it; `cscli` manages it [CS10]. It also talks to the Central API "to share alerts and receive blocklists" [CS9].
- **Remediation components (bouncers).** They "block malicious IPs at your chosen level: IpTables, firewalls, web servers, or reverse proxies" [CS9].
- **Central API (CAPI) and community blocklist.** CrowdSec's cloud service. See "Free, paid, and what is shared" below.
- "All components communicate via an HTTP API, facilitating multi-machine setups" [CS9].

On a single Node the Log Processor, AppSec and LAPI are one `crowdsec` service. The bouncer is whatever enforces: here, Pantalan's proxy.

**Can it be embedded in Pantalan's binary?**

- Bouncer side: yes. `go-cs-bouncer` (MIT) is the documented Go library [CS2].
- Engine side: not as a supported library. The repo has Go packages under `pkg/` (`acquisition`, `parser`, `leakybucket`, `apiserver`, `appsec`, `apiclient` and others) [CS13], so importing them is technically possible. No documentation was found that offers them as a library with a stable API. Its `go.mod` has about 270 `require` lines [CS14]. Detection also depends on hub content (parsers, scenarios) fetched by `cscli` [CS12]. Treat the engine as a separate process. Feasibility of embedding: not verified.

### AppSec (the WAF)

- Offers "low-effort virtual patching" and "support for legacy ModSecurity rules" [CS7].
- In-band rules can block the current request. Out-of-band rules "are non-blocking and are evaluated asynchronously" and feed scenarios [CS7].
- **CRS: yes.** The deployment guide adds a versioned CRS collection such as `crowdsecurity/crs-4.31` (out-of-band), or the `-inband` variant for blocking, next to virtual patching. It warns "you will most likely also need to configure the CRS themselves to tune out potential false positives" [CS15].
- **How a proxy calls it.** The bouncer forwards each request over HTTP to the AppSec `listen_addr`, as a `GET` (or `POST` when there is a body), with extra headers: `X-Crowdsec-Appsec-Ip`, `-Uri`, `-Host`, `-Verb`, `-Api-Key`, `-User-Agent`. The reply is `200` `{"action":"allow"}` or `403` with the action and the status to return [CS16]. A Go proxy can do this with `net/http`; no library is needed.
- This adds one local HTTP round trip per request. Coraza in-process does the same CRS job with none. AppSec is itself built on Coraza: CrowdSec's README says "the AppSec component is a WAF built on Coraza, so SecLang rules and the OWASP Core Rule Set load as-is" [CS6], and its `go.mod` requires `coraza/v3`, replaced by CrowdSec's own fork [CS14]. So AppSec and in-process Coraza are the same engine family reached two ways.
- Default AppSec port: not verified.

### A bouncer for Pantalan's built-in proxy

- **Needs:** the LAPI URL and an API key. The Admin creates the key with `sudo cscli bouncers add <name>` [CS1]. Bouncers send it as `X-Api-Key` [CS11].
- **Stream mode.** `GET /v1/decisions/stream?startup=true` returns all current decisions as `new` and `deleted` lists; later calls with `startup=false` return only changes [CS11]. `go-cs-bouncer`'s `StreamBouncer` wraps this with a `TickerInterval` and a channel of updates [CS2]. Pantalan keeps the banned IPs and ranges in memory and checks each request with a map or prefix lookup. No network call per request. This is the right mode for a proxy.
- **Live mode.** `GET /v1/decisions?ip=...` per check [CS11]; `LiveBouncer.Get(ip)` in the library [CS2]. One LAPI call per request (or per cache miss). Simpler, slower.
- **Decision.** Has scope (`Ip`, `Range`, others), value, type (`ban`, `captcha`, or custom), duration, origin (`crowdsec`, `cscli`, `CAPI`), scenario [CS11][CS2]. A first version can treat `ban` as 403 and ignore the rest.
- **Size of the work.** A goroutine that folds the stream into an atomically swapped set, plus one check at the top of `ServeHTTP`. Same pattern as the route map.

### How CrowdSec would read Pantalan's proxy logs

A bouncer only enforces. For CrowdSec to *detect* attacks on Apps, it must read the proxy's access log.

- **Data sources.** Acquisition files under `/etc/crowdsec/acquis.d/` name a source and a `labels.type`. Modules include File(s), Journald, Docker, HTTP, Syslog server, Loki and others [CS17]. The HTTP source listens on an address and "expects to receive one or multiple JSON objects" with basic-auth, header or mTLS authentication [CS18].
- **Parsers.** YAML files in stages `s00-raw`, `s01-parse`, `s02-enrich`. Many use grok patterns; some parse JSON with expressions [CS19].
- **Is a custom parser needed?** Parsers select lines by program name, which comes from the label. The Caddy parser filters `evt.Parsed.program startsWith 'caddy'`, unmarshals a JSON line and reads fields such as `request.client_ip` and `request.proto`; it sets `log_type: http_access-log` [CS20]. The nginx parser filters `startsWith 'nginx'` and uses grok on nginx's formats [CS21]. The Caddy collection is just that parser plus `crowdsecurity/base-http-scenarios` [CS22].
- So there are two ways. (a) Pantalan writes its access log in a shape an existing parser already reads (Caddy's JSON access-log fields, or nginx's combined format) and the Admin labels it `type: caddy` or `type: nginx`. No custom parser, and the standard HTTP scenarios apply. (b) Pantalan ships its own small parser YAML. Option (a) is an inference from the parser files; it was not tested.
- Whether signals produced through a custom parser still count as community contributions: not verified. The docs only say tainted or modified *scenarios* do not count [CS23].
- Pantalan has no access log yet as far as this note checked; that is a prerequisite either way.

### Install, ports, footprint

- Install: `curl -s https://install.crowdsec.net | sudo sh` adds the package repository, then `apt install crowdsec`. The manual steps add a packagecloud apt source whose line reads `.../crowdsec/crowdsec/any any main`, i.e. not per-release [CS24]. Explicit support statements for Debian 13 and Ubuntu 26.04: not verified.
- Ports [CS12]: `tcp/8080` LAPI (bouncers, `cscli`, agents); `tcp/6060` Prometheus metrics; `tcp/6092` pprof since 1.8.3.
- Outbound [CS12]: `api.crowdsec.net:443` (signal push, blocklist pull), `blocklists.api.crowdsec.net`, `papi.api.crowdsec.net` (console management), `cdn-hub.crowdsec.net` and `hub-data.crowdsec.net` (hub content).
- Conflicts: CrowdSec's own health-check page lists "Port conflicts (default: 8080 for LAPI, 6060 for metrics)" as a common problem [CS25]. Pantalan uses 80, 443 and 8443, so it does not clash itself. An App or other service bound to host port 8080 would.
- Resource footprint: not stated in the pages read. Not verified.

### Free, paid, and what is shared

- Engine license: MIT [CS26]. Hub detection rules: MIT [CS6]. `go-cs-bouncer`: MIT [CS2].
- **Sharing is on by default.** "When the Security Engine generates an alert, unless you opt-out of it, it will push 'signal meta-data'": the scenario name, its hash and version, the timestamp, and the offending IP address with geolocation when available [CS27]. The engine also sends its list of enabled scenarios at login, because the blocklist is tailored to them [CS27].
- **Turn it off:** `online_client.sharing: false` in the LAPI config; `online_client.pull.community` and `pull.blocklists` control the downloads [CS28].
- **Blocklist tiers** [CS23]: free users who do not regularly contribute signals get "Community Blocklist (Lite)"; free users who do contribute get the "Community Blocklist"; paying users get "Community Blocklist (Premium)" even without contributing. So turning sharing off costs blocklist quality.
- Blocklist sizes per tier, and the exact contents and prices of paid plans: not verified. The pricing page confirms a free Community plan and paid plans priced by number of Security Engines [CS29].

### Compared with the in-process path (Coraza + rate limiting)

| | Coraza + token bucket, in Pantalan | CrowdSec beside Pantalan |
|---|---|---|
| Looks at | One request at a time | Behaviour across many log lines and requests [CS9] |
| Blocks | That request (rule match) or that client for now (rate) | The IP, for hours, at the proxy and at the firewall [CS9] |
| Knows about attackers seen elsewhere | No | Yes, community blocklist [CS23] |
| Protects SSH and other services | No | Yes, it reads system logs (`/var/log/auth.log`, syslog) and has a firewall bouncer [CS17][CS1] |
| WAF rules | CRS in-process [C6] | CRS and virtual patches through AppSec, one HTTP hop per request [CS15][CS16] |
| Extra process | None | `crowdsec` service, plus a firewall bouncer if wanted |
| Extra state | None | Its database, hub content, cloud account, API keys |
| Data leaving the Node | None | Attacker IPs and scenario names, by default [CS27] |
| Admin effort | A switch per App | Install, enrol, keep hub updated, tune |

They are complements. Coraza and rate limits stop a bad request. CrowdSec stops a bad source, and learns from other people's servers.

### Verdict

**Optional integration the Admin turns on when CrowdSec is installed.** Not ignore, not bundle.

- Not ignore: the bouncer is small, MIT, and gives Admins shared IP reputation that Pantalan cannot build itself.
- Not bundle: a second daemon with its own database, hub, cloud enrolment, outbound signal sharing and port 8080 is the opposite of "one binary + one systemd unit". Managing its lifecycle would be a product inside the product.
- Shape: a Node setting with the LAPI URL and API key; a stream bouncer in the proxy; an access log in a format a stock parser reads; a docs page with the acquisition snippet. AppSec forwarding can come later, and only if Coraza is not already doing the job.

## Multiple Nodes

Pantalan today is one Node. `docs/architecture.md` ("Where it grows") lists `cmd/pantalan-agent/`: "node agent for multi-server (gRPC over WireGuard)". ADR 0004 says a Project is a private Docker network, Apps reach each other by Internal name, and "the proxy still reaches each App through its published loopback port". This section tests the proxy choice against two multi-node shapes.

### Shape 1: Docker Swarm

**How Swarm moves traffic**

- Overlay networks "manage communications among the Docker daemons participating in the swarm"; services attach to them for service-to-service traffic [D2].
- By default a service on a network gets a virtual IP (VIP); Swarm's embedded DNS resolves the service name to it. DNS round robin is the per-service alternative, meant for an external layer-7 balancer [D2].
- Routing mesh: "each node in the swarm [can] accept connections on published ports for any service running in the swarm, even if there's no task running on the node" [D1]. A node hands the connection to IPVS, which picks a task and routes over the `ingress` overlay network [D2]. The mesh can be bypassed per service [D1].
- Nodes need 2377/tcp, 7946/tcp+udp and 4789/udp open between them [D1][D3].

**Where the proxy runs, and how it reaches Apps**

- Option A, proxy as a container on the overlay network. It reaches Apps by service name/VIP. This is the Traefik pattern: the Swarm provider reads labels on services from the Docker API [T9]. It means Pantalan's proxy stops being part of the host binary.
- Option B, proxy stays a host process. A host process is not on an overlay network, so it must go through published ports and the routing mesh. Swarm then load-balances at layer 4 behind the proxy, and the proxy no longer knows which task served a request. Whether a mesh-published port can be bound to loopback only (as ADR 0004 relies on today): not verified. If it cannot, every App port is open on every Node unless a firewall closes it.
- Standalone containers can join an overlay only if it was created `--attachable`, and the host must still be in a swarm [D3].

**ADR 0004 under Swarm**

- "Bridge networks apply to containers running on the same Docker daemon host"; for containers on different hosts Docker points to overlay networks [D4].
- So "a Project is a private network" becomes "a Project is an overlay network". Apps become Swarm services; the Internal name becomes the service name. The ADR's sentence about the loopback port stops being true under option A.
- Swarm data-plane traffic between nodes is not encrypted unless enabled per network; management traffic always is [D2]. Dokploy tells Admins to put nodes on a private network or a WireGuard/Tailscale mesh for this reason [DK1].

**Is Swarm still maintained?**

- Docker's docs: "Current versions of Docker include Swarm mode"; do not confuse it with "Docker Classic Swarm which is no longer actively developed" [D5].
- `moby/swarmkit` is not archived; last push 2026-11-03 [D6].
- Mirantis: "Swarm will be fully supported through at least 2030 as part of Mirantis Kubernetes Engine 3" [D7]. That is a commitment for their product, not a statement about new features.
- Coolify: "Docker Swarm will be removed in Coolify v5"; its Swarm support was "experimental" and "some parts of the integration were never fully implemented" [CO2].

### Shape 2: separate Docker hosts

**Where the proxy runs, and how it reaches Apps**

- Option A, a proxy on every Node, inside the agent. Each Node's proxy serves the Apps on that Node through the loopback port, exactly as now. The control Node pushes routes over the agent link. An App's DNS points at the Node it runs on.
- Option B, one edge Node. Its proxy forwards to other Nodes over WireGuard: private IP plus a port the App publishes on the WireGuard interface. Certificates and WAF live in one place. The edge Node is a single point of failure and carries all traffic.
- Both can coexist. Option A is the default; B is how one domain could front replicas on several Nodes.

**ADR 0004 with separate hosts**

- Unchanged on each Node: bridge network per Project, loopback port for the proxy.
- New limit: a bridge network does not span hosts [D4]. Two Apps of one Project on different Nodes cannot reach each other by Internal name. Either a Project is pinned to one Node, or cross-Node names need something more (a tunnel, or an overlay, which requires Swarm [D3]). That is a multi-node design question beyond the proxy.

### Certificates with more than one proxy instance

- **One domain, one Node.** Each proxy instance gets its own certificates with its own local cache. No shared state. This is the Kamal model.
- **One domain, several Nodes.** Harder:
  - Let's Encrypt validates "from multiple network perspectives" [L3]. For HTTP-01, "if you have multiple web servers, you have to make sure the file is available on all of them" [L1]. Any Node the DNS points at may get the challenge.
  - `autocert`: `Cache` is `Get`/`Put`/`Delete` only, and "multiple Managers can share the same Cache" [A1]. The source stores HTTP-01 tokens (`<token>+http-01`) and TLS-ALPN token certificates (`<domain>+token`) in the Cache as well as in memory [A2]. So with a shared Cache any instance can answer a challenge another one started. There is no lock, so two instances can order the same certificate at once. Duplicates count against "5 certificates per exact set of identifiers every 7 days" [L2]. Behaviour of `autocert` with a shared Cache under concurrent orders was read from source, not tested.
  - CertMagic: `Storage` embeds `Locker`, "a simple distributed lock ... CertMagic uses the Locker interface to coordinate the obtaining of certificates" [CM3]. Its README lists "distributed solving of all challenges (works behind load balancers)" and says instances are a cluster when "each instance is using the same Storage" [CM1]. Pantalan would implement `Storage` over the agent link to the control Node, or use DNS-01.
  - Caddy inherits this: instances sharing storage "coordinate certificate management as a cluster" [CD1].
  - Traefik open source does not: "it is not possible to run multiple instances of Traefik 2.0 with Let's Encrypt enabled, because there is no way to ensure that the correct instance of Traefik receives the challenge request"; the docs recommend Traefik Enterprise or cert-manager [T2]. That text is in the Kubernetes part of the ACME page and names version 2.0; whether it still holds for v3 outside Kubernetes: not verified.
  - Simplest alternative: the control Node issues (DNS-01 or as the only ACME client) and pushes certificates to Nodes.
- **Rate limits that matter here** [L2]: 50 certificates per registered domain every 7 days (global, refills one per 202 minutes); 300 new orders per account every 3 hours; 5 per exact set of identifiers every 7 days. Many Apps on subdomains of one parent domain across many Nodes hit the first. A wildcard certificate (DNS-01, so CertMagic) avoids it.

### How existing tools do it

| Tool | Multi-node shape | Proxy placement | Source |
|---|---|---|---|
| Kamal / kamal-proxy | Separate hosts over SSH | One kamal-proxy per host, no shared state. Automatic HTTPS "requires that we are deploying to one server"; with more than one host, use custom certificates (or terminate TLS in front) | [K6] |
| Coolify | Separate servers over SSH | A proxy (Traefik or Caddy) per server. Attaching more servers to an App "does not distribute traffic by itself"; put "a cloud load balancer or another external traffic layer" in front. Swarm: deprecated, removed in v5 | [CO1][CO2][CO3] |
| Dokploy, remote servers | Separate servers | "For remote instances we install only a traefik instance" | [DK2] |
| Dokploy, cluster | Docker Swarm | Traefik on the Dokploy (manager) server routes to Apps on other nodes over Swarm networking; needs a registry and ports 2377, 7946, 4789 between nodes | [DK1] |
| CapRover | Docker Swarm | "Docker Swarm under the hood", nginx for load balancing, Let's Encrypt. Which node runs nginx: not verified (cluster docs page could not be fetched) | [CP1] |
| Dokku | Single host by default (`scheduler-docker-local`); a k3s scheduler plugin can add nodes | Proxy details for the k3s scheduler: not verified | [DU1][DU2] |

Pattern: the tools that manage plain Docker hosts all run one proxy per host and leave cross-host load balancing to something outside. The Swarm-based ones run one containerised proxy on a manager.

### Does built-in proxy + autocert survive?

**Shape 2 (separate hosts): yes, with additions.**

- The agent embeds the same proxy package and serves 80/443 on its Node. Routes arrive from the control Node instead of from the local store. The in-memory swap is unchanged.
- The agent keeps the last route set and its certificate cache on disk, so a Node keeps serving when the control Node is down. (Design note, not from a source.)
- Per-Node certificate cache while a domain lives on one Node. Move the certificate manager to CertMagic with shared `Storage`, or to DNS-01, when one domain spans Nodes.
- For option B or replicas: a route's upstream becomes a list, with health checks. kamal-proxy's load balancer and health checks are a reference [K1].
- The Dashboard's domain is a route on the control Node's proxy.
- No alternative becomes clearly better. Traefik would need an instance per Node and a config sync per Node, and its open-source ACME has no multi-instance story [T2]. Embedded Caddy would work (cluster-aware certificates) at the dependency cost already noted.

**Shape 1 (Swarm): only by giving something up.**

- Keep the host-process proxy and route through the mesh: lose per-task routing and health knowledge, and possibly loopback-only ports.
- Or run the proxy as a Swarm service on overlay networks: lose "one binary + one systemd unit" for the proxy, and re-do ADR 0004's proxy sentence.
- Here Traefik's Swarm provider is the natural fit: it already reads service labels and resolves services on the overlay [T9]. If Pantalan chose Swarm, Traefik (or the built-in proxy shipped as a container image) would be the better choice.

**Where WAF and CrowdSec sit**

- Coraza and rate limits run in every proxy instance. Rules travel with routes. Rate counters are per Node unless shared; with one domain per Node that does not matter.
- CrowdSec is built for this: one LAPI (control Node), a log processor on each Node reading that Node's proxy log, and each proxy instance as a bouncer pointing at the LAPI over the private link [CS9][CS10]. A ban decided from one Node's logs then applies on all.
- In Swarm the same holds, but logs come from the proxy container (Docker data source [CS17]).

### Which shape fits Pantalan better (proxy only)

**Separate Docker hosts with a proxy in each agent.**

- It reuses the proxy, the loopback-port rule and ADR 0004 as they are. Swarm replaces all three.
- It matches the planned `pantalan-agent` over WireGuard.
- It is the shape Kamal, Coolify and Dokploy's remote servers converge on; Coolify is leaving Swarm [CO2].
- A Node keeps serving its Apps with no dependency on a cluster quorum.
- Cost: no built-in cross-Node load balancing or failover, and no cross-Node Internal names. Both can be added later (edge option B; CertMagic) without replacing the proxy.

## Not verified / open questions

- Memory and CPU footprint of any candidate. No source read here states figures.
- Envoy: absence of a built-in ACME client.
- Pingora: absence of ACME support beyond the README feature list.
- Traefik: on-demand certificate issuance; whether the "native" Coraza integration is open source or Traefik Hub only (the Hub doc URLs tried returned 404).
- HAProxy: ACME status after 3.2 (still experimental? DNS-01?).
- nginx: whether `ngx_http_acme_module` is in the Debian/Ubuntu packages the installer targets; exact list of challenge types in its current release (the README and the directive reference were read only in part).
- `lua-resty-acme` license.
- SafeLine: whether its detection engine is open source; its ACME and protocol support.
- ModSecurity: Trustwave's end-of-support date (only the 2024-01-25 handover was confirmed).
- Coraza `WrapHandler` with WebSocket upgrades and with large streamed bodies: read from source, not tested. CRS memory and latency cost per request in Pantalan: not measured.
- Calling `autocert.Manager.GetCertificate` directly to issue early: follows from the documented API, not tested.
- HTTP/3 for the built-in proxy through `quic-go`: seen in kamal-proxy's code only; not evaluated.
- CrowdSec: resource footprint; default AppSec port; explicit support for Debian 13 and Ubuntu 26.04 (the apt source line is release-independent); blocklist sizes per tier and paid plan contents; whether the engine's Go packages can be embedded in practice; whether a custom parser affects community-contribution status; reading Pantalan logs through the stock Caddy or nginx parser (inferred from parser files, not tested).
- Swarm: whether routing-mesh published ports can be bound to loopback only; Mirantis's statement covers its MKE 3 product, and no statement from Docker Inc. about Swarm's future beyond the current docs was found.
- Traefik: whether "multiple instances with Let's Encrypt is not possible" still holds for v3 outside Kubernetes.
- CapRover: which node runs nginx and how certificates are stored in a cluster (cluster docs page could not be fetched).
- Dokku: proxy and certificate handling under the k3s scheduler.
- Dokploy: the "Deployment Options" comparison page could not be fetched; only the cluster and remote-server pages were read.
- `autocert` with a Cache shared by several instances: read from source, not tested.

## Sources

Go and Let's Encrypt
- [A1] https://pkg.go.dev/golang.org/x/crypto/acme/autocert
- [G1] https://go.dev/doc/go1.12 ("ReverseProxy now automatically proxies WebSocket requests")
- [G2] https://pkg.go.dev/net/http
- [G3] https://pkg.go.dev/golang.org/x/time/rate
- [L1] https://letsencrypt.org/docs/challenge-types/
- [L2] https://letsencrypt.org/docs/rate-limits/

CertMagic
- [CM1] https://github.com/caddyserver/certmagic (README)
- [CM2] https://github.com/caddyserver/certmagic/blob/master/go.mod
- [CM3] https://pkg.go.dev/github.com/caddyserver/certmagic (also read through Context7, library `/caddyserver/certmagic`)

Caddy
- [CD1] https://caddyserver.com/docs/automatic-https
- [CD2] https://caddyserver.com/docs/api
- [CD3] https://caddyserver.com/docs/caddyfile/options (`on_demand_tls`, `ask`)
- [CD4] https://pkg.go.dev/github.com/caddyserver/caddy/v2
- [CD5] https://github.com/caddyserver/caddy (README)
- [CD6] https://github.com/caddyserver/caddy/blob/master/go.mod
- [CD7] https://github.com/mholt/caddy-ratelimit
- [CD8] https://caddyserver.com/docs/architecture

Traefik, Coolify, Dokploy
- [T1] https://github.com/traefik/traefik (README)
- [T2] https://doc.traefik.io/traefik/reference/install-configuration/tls/certificate-resolvers/acme/
- [T3] https://doc.traefik.io/traefik/reference/install-configuration/providers/others/file/
- [T4] https://doc.traefik.io/traefik/reference/routing-configuration/http/middlewares/ratelimit/
- [T5] https://doc.traefik.io/traefik/extend/extend-traefik/
- [T6] https://doc.traefik.io/traefik/reference/install-configuration/entrypoints/
- [T7] https://coolify.io/docs/knowledge-base/proxy/traefik/overview
- [T8] https://docs.dokploy.com/docs/core/domains

nginx, Angie, OpenResty
- [N1] https://nginx.org/en/docs/control.html
- [N2] https://github.com/nginx/nginx-acme (README)
- [N3] https://nginx.org/en/docs/http/ngx_http_acme_module.html
- [N4] https://nginx.org/en/docs/http/ngx_http_v3_module.html
- [N5] https://nginx.org/en/docs/http/websocket.html
- [N6] https://nginx.org/en/docs/http/ngx_http_limit_req_module.html
- [AN1] https://en.angie.software/angie/docs/configuration/modules/http/http_acme/
- [AN2] https://en.angie.software/angie/docs/
- [AN3] https://github.com/webserver-llc/angie
- [OR1] https://github.com/fffonion/lua-resty-acme

HAProxy, Envoy, Pingora
- [H1] https://www.haproxy.com/blog/announcing-haproxy-3-2
- [H2] https://www.haproxy.com/documentation/haproxy-runtime-api/
- [H3] https://www.haproxy.com/documentation/haproxy-configuration-tutorials/protocol-support/http/
- [H4] https://www.haproxy.com/documentation/haproxy-configuration-tutorials/security/traffic-policing/
- [H5] https://github.com/haproxy/haproxy/blob/master/LICENSE
- [E1] https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/operations/dynamic_configuration
- [E2] https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/local_rate_limit_filter
- [E3] https://www.envoyproxy.io/docs/envoy/latest/configuration/http/http_filters/wasm_filter
- [E4] https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/http/http3
- [P1] https://github.com/cloudflare/pingora (README)
- [P2] https://github.com/cloudflare/pingora/blob/main/docs/user_guide/graceful.md
- [P3] https://github.com/cloudflare/pingora/blob/main/docs/user_guide/rate_limiter.md

kamal-proxy, Zoraxy
- [K1] https://github.com/basecamp/kamal-proxy (README)
- [K2] https://github.com/basecamp/kamal-proxy/blob/main/internal/server/server.go and https://github.com/basecamp/kamal-proxy/blob/main/go.mod
- [K3] https://github.com/basecamp/kamal-proxy/blob/main/internal/server/service.go
- [K4] https://github.com/basecamp/kamal-proxy/blob/main/internal/server/commands.go
- [K5] https://github.com/basecamp/kamal-proxy/tree/main/internal
- [K6] https://kamal-deploy.org/docs/configuration/proxy/
- [K7] https://kamal-deploy.org/docs/commands/proxy/
- [Z1] https://github.com/tobychui/zoraxy (README)

Security
- [C1] https://github.com/corazawaf/coraza (README; also read through Context7, library `/corazawaf/coraza`)
- [C2] https://pkg.go.dev/github.com/corazawaf/coraza/v3/http
- [C3] https://github.com/corazawaf/coraza-caddy
- [C4] https://github.com/corazawaf/coraza-spoa
- [C5] https://github.com/jcchavezs/coraza-http-wasm-traefik
- [C6] https://github.com/corazawaf/coraza-coreruleset
- [C7] https://github.com/corazawaf/coraza-proxy-wasm
- [C8] https://github.com/corazawaf/coraza/blob/main/go.mod
- [C9] https://github.com/corazawaf/coraza/blob/main/http/interceptor.go
- [C10] https://github.com/coreruleset/coreruleset
- [M1] https://owasp.org/blog/2024/01/09/ModSecurity.html
- [M2] https://github.com/owasp-modsecurity/ModSecurity-nginx
- [M3] https://github.com/owasp-modsecurity/ModSecurity
- [CS1] https://docs.crowdsec.net/u/bouncers/intro
- [CS2] https://github.com/crowdsecurity/go-cs-bouncer
- [CS3] https://github.com/hslatman/caddy-crowdsec-bouncer
- [CS4] https://github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin
- [CS5] https://github.com/crowdsecurity/cs-haproxy-spoa-bouncer
- [CS6] https://github.com/crowdsecurity/crowdsec
- [CS7] https://docs.crowdsec.net/docs/next/appsec/intro
- [CS8] https://github.com/crowdsecurity/cs-nginx-bouncer
- [B1] https://github.com/bunkerity/bunkerweb (README)
- [S1] https://github.com/chaitin/SafeLine (README)
- [O1] https://github.com/openappsec/openappsec (README)

CrowdSec (follow-up)
- [CS9] https://docs.crowdsec.net/docs/next/intro
- [CS10] https://docs.crowdsec.net/docs/next/local_api/intro
- [CS11] https://docs.crowdsec.net/docs/next/local_api/bouncers
- [CS12] https://docs.crowdsec.net/docs/next/configuration/network_management
- [CS13] https://github.com/crowdsecurity/crowdsec/tree/master/pkg
- [CS14] https://github.com/crowdsecurity/crowdsec/blob/master/go.mod
- [CS15] https://docs.crowdsec.net/docs/next/appsec/advanced_deployments
- [CS16] https://docs.crowdsec.net/docs/next/appsec/protocol
- [CS17] https://docs.crowdsec.net/docs/next/log_processor/data_sources/intro
- [CS18] https://docs.crowdsec.net/docs/next/log_processor/data_sources/http
- [CS19] https://docs.crowdsec.net/docs/next/log_processor/parsers/intro
- [CS20] https://github.com/crowdsecurity/hub/blob/master/parsers/s01-parse/crowdsecurity/caddy-logs.yaml
- [CS21] https://github.com/crowdsecurity/hub/blob/master/parsers/s01-parse/crowdsecurity/nginx-logs.yaml
- [CS22] https://github.com/crowdsecurity/hub/blob/master/collections/crowdsecurity/caddy.yaml
- [CS23] https://docs.crowdsec.net/docs/next/central_api/community_blocklist
- [CS24] https://docs.crowdsec.net/u/getting_started/installation/linux
- [CS25] https://docs.crowdsec.net/u/getting_started/health_check
- [CS26] https://github.com/crowdsecurity/crowdsec/blob/master/LICENSE
- [CS27] https://docs.crowdsec.net/docs/next/central_api/intro
- [CS28] https://docs.crowdsec.net/docs/next/configuration/crowdsec_configuration
- [CS29] https://www.crowdsec.net/pricing

Multiple Nodes (follow-up)
- [D1] https://docs.docker.com/engine/swarm/ingress/
- [D2] https://docs.docker.com/engine/swarm/networking/
- [D3] https://docs.docker.com/engine/network/drivers/overlay/
- [D4] https://docs.docker.com/engine/network/drivers/bridge/
- [D5] https://docs.docker.com/engine/swarm/
- [D6] https://github.com/moby/swarmkit
- [D7] https://www.mirantis.com/blog/mirantis-guarantees-long-term-support-for-swarm/
- [A2] https://github.com/golang/crypto/blob/master/acme/autocert/autocert.go
- [L3] https://letsencrypt.org/docs/faq/
- [T9] https://doc.traefik.io/traefik/reference/install-configuration/providers/swarm/
- [DK1] https://docs.dokploy.com/docs/core/cluster
- [DK2] https://docs.dokploy.com/docs/core/remote-servers
- [CO1] https://coolify.io/docs/knowledge-base/server/multiple-servers
- [CO2] https://coolify.io/docs/knowledge-base/docker/swarm
- [CO3] https://coolify.io/docs/knowledge-base/server/introduction
- [CP1] https://github.com/caprover/caprover (README)
- [DU1] https://github.com/dokku/dokku/blob/master/docs/deployment/schedulers/scheduler-management.md
- [DU2] https://github.com/dokku/dokku/blob/master/docs/deployment/schedulers/k3s.md
