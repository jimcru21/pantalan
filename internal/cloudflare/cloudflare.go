// Package cloudflare is the service.Cloudflare port over Cloudflare's
// REST API (v4), with net/http.
package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Client calls Cloudflare's API at API.
type Client struct {
	API  string
	HTTP *http.Client
}

func New() *Client {
	return &Client{API: "https://api.cloudflare.com/client/v4", HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// perPage is the most zones Cloudflare answers per page; records are
// asked for as many.
const perPage = 50

// CheckToken lists the zones the token sees, every page of them, and
// probes the first zone for each permission Pantalan uses: Cloudflare
// refuses a request the token lacks the permission for before it reads
// the request. DNS Edit has no read-only probe, so its probe is a record
// Cloudflare can't create.
//
// shortcut: the permissions are probed on the first zone only, so a
// token scoped differently per zone is judged by that one; probe each
// zone if that ever matters.
func (c *Client) CheckToken(ctx context.Context, token string) (domain.CloudflareConnection, error) {
	conn := domain.CloudflareConnection{Token: token, Zones: []domain.CloudflareZone{}, MissingPermissions: []domain.CloudflarePermission{}}
	for page := 1; ; page++ {
		var zones []struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Account struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"account"`
		}
		pages, err := c.call(ctx, http.MethodGet, "/zones?per_page="+strconv.Itoa(perPage)+"&page="+strconv.Itoa(page), token, nil, &zones)
		if refused, ok := refusal(err); ok {
			return domain.CloudflareConnection{}, domain.InvalidField("token", "Cloudflare refused the token: "+refused.message)
		} else if err != nil {
			return domain.CloudflareConnection{}, err
		}
		for _, z := range zones {
			conn.Zones = append(conn.Zones, domain.CloudflareZone{ID: z.ID, Name: z.Name})
			conn.AccountID, conn.AccountName = z.Account.ID, z.Account.Name
		}
		if page >= pages {
			break
		}
	}
	probes := []struct {
		permission   domain.CloudflarePermission
		method, path string
		body         any
	}{
		// The Edit probes write a body Cloudflare refuses as invalid, so
		// they change nothing; Read would let a GET through.
		{domain.CloudflareDNSEdit, http.MethodPost, "/zones/{zone}/dns_records", map[string]string{"type": "A"}},
		{domain.CloudflareSSLEdit, http.MethodPost, "/certificates", map[string]string{"request_type": "origin-rsa"}},
		{domain.CloudflareZoneSettingsRead, http.MethodGet, "/zones/{zone}/settings/ssl", nil},
	}
	for _, p := range probes {
		if len(conn.Zones) == 0 {
			conn.MissingPermissions = append(conn.MissingPermissions, p.permission)
			continue
		}
		var out json.RawMessage
		_, err := c.call(ctx, p.method, strings.ReplaceAll(p.path, "{zone}", url.PathEscape(conn.Zones[0].ID)), token, p.body, &out)
		var status *statusError
		switch _, refused := refusal(err); {
		case refused:
			conn.MissingPermissions = append(conn.MissingPermissions, p.permission)
		case errors.As(err, &status) && status.status < 500:
			// Let through, and refused for what it asked: the token has it.
		case err != nil:
			return domain.CloudflareConnection{}, err
		}
	}
	return conn, nil
}

// marker is the comment that marks a record as managed by Pantalan;
// Cloudflare's Free plan allows comments of up to 100 characters.
const marker = "managed by Pantalan"

func (c *Client) Records(ctx context.Context, token, zoneID, hostname string) ([]service.CloudflareRecord, error) {
	records := []service.CloudflareRecord{}
	for page := 1; ; page++ {
		var got []struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Content string `json:"content"`
			Proxied bool   `json:"proxied"`
			Comment string `json:"comment"`
		}
		path := fmt.Sprintf("/zones/%s/dns_records?name=%s&per_page=%d&page=%d", url.PathEscape(zoneID), url.QueryEscape(hostname), perPage, page)
		pages, err := c.call(ctx, http.MethodGet, path, token, nil, &got)
		if err != nil {
			return nil, err
		}
		for _, r := range got {
			if r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME" {
				records = append(records, service.CloudflareRecord{ID: r.ID, Type: r.Type, Content: r.Content, Proxied: r.Proxied, Managed: r.Comment == marker})
			}
		}
		if page >= pages {
			return records, nil
		}
	}
}

func (c *Client) WriteRecord(ctx context.Context, token, zoneID, id, hostname, ip string, proxied bool) error {
	// The whole record, as a PUT resets what it leaves out; ttl 1 is automatic.
	record := map[string]any{"type": "A", "name": hostname, "content": ip, "ttl": 1, "proxied": proxied, "comment": marker}
	method, path := http.MethodPost, "/zones/"+url.PathEscape(zoneID)+"/dns_records"
	if id != "" {
		method, path = http.MethodPut, path+"/"+url.PathEscape(id)
	}
	var out json.RawMessage
	_, err := c.call(ctx, method, path, token, record, &out)
	return err
}

func (c *Client) DeleteRecord(ctx context.Context, token, zoneID, id string) error {
	var out json.RawMessage
	_, err := c.call(ctx, http.MethodDelete, "/zones/"+url.PathEscape(zoneID)+"/dns_records/"+url.PathEscape(id), token, nil, &out)
	return err
}

func (c *Client) SSLMode(ctx context.Context, token, zoneID string) (domain.CloudflareSSLMode, error) {
	var out struct {
		Value domain.CloudflareSSLMode `json:"value"`
	}
	_, err := c.call(ctx, http.MethodGet, "/zones/"+url.PathEscape(zoneID)+"/settings/ssl", token, nil, &out)
	return out.Value, err
}

// originValidity is the days a Cloudflare Origin CA certificate is
// valid: 15 years, the most Cloudflare signs.
const originValidity = 5475

func (c *Client) SignOriginCertificate(ctx context.Context, token, hostname string, csr []byte) ([]byte, error) {
	in := map[string]any{"csr": string(csr), "hostnames": []string{hostname}, "request_type": "origin-ecc", "requested_validity": originValidity}
	var out struct {
		Certificate string `json:"certificate"`
	}
	if _, err := c.call(ctx, http.MethodPost, "/certificates", token, in, &out); err != nil {
		return nil, err
	}
	return []byte(out.Certificate), nil
}

func (c *Client) RevokeOriginCertificate(ctx context.Context, token, serial string) error {
	var out json.RawMessage
	_, err := c.call(ctx, http.MethodDelete, "/certificates/"+url.PathEscape(serial), token, nil, &out)
	return err
}

// refusal is err's status when Cloudflare refused the token: it is
// invalid, or lacks the permission.
func refusal(err error) (*statusError, bool) {
	var status *statusError
	ok := errors.As(err, &status) && (status.status == http.StatusUnauthorized || status.status == http.StatusForbidden)
	return status, ok
}

// call sends method path with token as its Bearer and in as its JSON
// body (none when nil), decodes the result of Cloudflare's answer into
// out, and returns its total pages. Its errors wrap service.ErrCloudflare
// and say only the method, path, status and Cloudflare's messages:
// never a header or the rest of the body.
func (c *Client) call(ctx context.Context, method, path, token string, in, out any) (int, error) {
	var reqBody io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		reqBody = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.API+path, reqBody)
	if err != nil {
		return 0, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "pantalan")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := c.HTTP.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // the URL is the path again, with the host
		}
		return 0, fmt.Errorf("%w: %s %s: %w", service.ErrCloudflare, method, path, err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 10<<20))
	if err != nil {
		return 0, fmt.Errorf("%w: %s %s: %w", service.ErrCloudflare, method, path, err)
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
		ResultInfo struct {
			TotalPages int `json:"total_pages"`
		} `json:"result_info"`
	}
	decodeErr := json.Unmarshal(body, &envelope)
	if res.StatusCode >= 300 {
		var messages []string
		for _, e := range envelope.Errors {
			messages = append(messages, e.Message)
		}
		if len(messages) == 0 {
			messages = []string{http.StatusText(res.StatusCode)}
		}
		return 0, fmt.Errorf("%w: %s %s: %w", service.ErrCloudflare, method, path, &statusError{res.StatusCode, strings.Join(messages, "; ")})
	}
	if decodeErr == nil {
		decodeErr = json.Unmarshal(envelope.Result, out)
	}
	if decodeErr != nil {
		return 0, fmt.Errorf("%w: %s %s: %w", service.ErrCloudflare, method, path, decodeErr)
	}
	return envelope.ResultInfo.TotalPages, nil
}

// statusError is the HTTP status Cloudflare answered an error with, and
// its messages.
type statusError struct {
	status  int
	message string
}

func (e *statusError) Error() string { return strconv.Itoa(e.status) + " " + e.message }
