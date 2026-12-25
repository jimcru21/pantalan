// Package cloudflare is the service.Cloudflare port over Cloudflare's
// REST API (v4), with net/http.
package cloudflare

import (
	"bytes"
	"cmp"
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
		// The probes write a body Cloudflare refuses as invalid, so they
		// change nothing; Read would let a GET through.
		{domain.CloudflareDNSEdit, http.MethodPost, "/zones/{zone}/dns_records", map[string]string{"type": "A"}},
		{domain.CloudflareSSLEdit, http.MethodPost, "/certificates", map[string]string{"request_type": "origin-rsa"}},
		{domain.CloudflareZoneSettingsEdit, http.MethodPatch, "/zones/{zone}/settings/ssl", map[string]string{"value": "invalid"}},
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
			ID         string `json:"id"`
			Type       string `json:"type"`
			Content    string `json:"content"`
			Proxied    bool   `json:"proxied"`
			Comment    string `json:"comment"`
			ModifiedOn string `json:"modified_on"`
		}
		path := fmt.Sprintf("/zones/%s/dns_records?name=%s&per_page=%d&page=%d", url.PathEscape(zoneID), url.QueryEscape(hostname), perPage, page)
		pages, err := c.call(ctx, http.MethodGet, path, token, nil, &got)
		if err != nil {
			return nil, err
		}
		for _, r := range got {
			if r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME" {
				records = append(records, service.CloudflareRecord{ID: r.ID, Type: r.Type, Content: r.Content, Proxied: r.Proxied, Managed: r.Comment == marker, ModifiedOn: r.ModifiedOn})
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

// zoneRecord is a DNS record as Cloudflare's API has it: SRV and CAA
// records carry their parts in data, MX its priority beside its content.
type zoneRecord struct {
	ID       string      `json:"id,omitempty"`
	Type     string      `json:"type"`
	Name     string      `json:"name"`
	Content  string      `json:"content,omitempty"`
	TTL      int         `json:"ttl"`
	Proxied  bool        `json:"proxied"`
	Priority *int        `json:"priority,omitempty"`
	Comment  *string     `json:"comment,omitempty"`
	Data     *recordData `json:"data,omitempty"`
}

type recordData struct {
	Priority *int   `json:"priority,omitempty"`
	Weight   *int   `json:"weight,omitempty"`
	Port     *int   `json:"port,omitempty"`
	Target   string `json:"target,omitempty"`
	Flags    *int   `json:"flags,omitempty"`
	Tag      string `json:"tag,omitempty"`
	Value    string `json:"value,omitempty"`
}

func (z zoneRecord) record() domain.ZoneRecord {
	r := domain.ZoneRecord{ID: z.ID, Type: z.Type, Name: z.Name, Content: z.Content, TTL: z.TTL, Proxied: z.Proxied,
		Kept: z.Comment != nil && *z.Comment == marker}
	n := func(p *int) int {
		if p == nil {
			return 0
		}
		return *p
	}
	switch {
	case z.Type == "MX":
		r.Priority = n(z.Priority)
	case z.Type == "SRV" && z.Data != nil:
		r.Priority = n(cmp.Or(z.Data.Priority, z.Priority))
		r.Content = fmt.Sprintf("%d %d %s", n(z.Data.Weight), n(z.Data.Port), z.Data.Target)
	case z.Type == "CAA" && z.Data != nil:
		r.Content = fmt.Sprintf("%d %s %q", n(z.Data.Flags), z.Data.Tag, z.Data.Value)
	}
	return r
}

// asZoneRecord is r as Cloudflare's API takes it, r having passed
// domain.ValidateZoneRecord.
func asZoneRecord(r domain.ZoneRecord) zoneRecord {
	z := zoneRecord{Type: r.Type, Name: r.Name, Content: r.Content, TTL: r.TTL, Proxied: r.Proxied}
	switch r.Type {
	case "MX":
		z.Priority = &r.Priority
	case "SRV":
		weight, port, target, _ := domain.SRVParts(r.Content)
		z.Content, z.Data = "", &recordData{Priority: &r.Priority, Weight: &weight, Port: &port, Target: target}
	case "CAA":
		flags, tag, value, _ := domain.CAAParts(r.Content)
		z.Content, z.Data = "", &recordData{Flags: &flags, Tag: tag, Value: value}
	}
	return z
}

func (c *Client) ZoneRecords(ctx context.Context, token, zoneID string) ([]domain.ZoneRecord, error) {
	records := []domain.ZoneRecord{}
	for page := 1; ; page++ {
		var got []zoneRecord
		path := fmt.Sprintf("/zones/%s/dns_records?per_page=%d&page=%d", url.PathEscape(zoneID), perPage, page)
		pages, err := c.call(ctx, http.MethodGet, path, token, nil, &got)
		if err != nil {
			return nil, err
		}
		for _, z := range got {
			records = append(records, z.record())
		}
		if page >= pages {
			return records, nil
		}
	}
}

func (c *Client) ZoneRecord(ctx context.Context, token, zoneID, id string) (domain.ZoneRecord, error) {
	var got zoneRecord
	_, err := c.call(ctx, http.MethodGet, recordPath(zoneID, id), token, nil, &got)
	var status *statusError
	if errors.As(err, &status) && status.status == http.StatusNotFound {
		return domain.ZoneRecord{}, fmt.Errorf("record %s: %w", id, domain.ErrNotFound)
	}
	return got.record(), err
}

func (c *Client) CreateZoneRecord(ctx context.Context, token, zoneID string, r domain.ZoneRecord) (domain.ZoneRecord, error) {
	var got zoneRecord
	_, err := c.call(ctx, http.MethodPost, "/zones/"+url.PathEscape(zoneID)+"/dns_records", token, asZoneRecord(r), &got)
	return got.record(), refusedRecord(err)
}

func (c *Client) UpdateZoneRecord(ctx context.Context, token, zoneID string, r domain.ZoneRecord) (domain.ZoneRecord, error) {
	// PATCH, as a PUT would reset the comment and tags it leaves out.
	in := asZoneRecord(r)
	if r.Kept {
		unmarked := ""
		in.Comment = &unmarked
	}
	var got zoneRecord
	_, err := c.call(ctx, http.MethodPatch, recordPath(zoneID, r.ID), token, in, &got)
	return got.record(), refusedRecord(err)
}

func recordPath(zoneID, id string) string {
	return "/zones/" + url.PathEscape(zoneID) + "/dns_records/" + url.PathEscape(id)
}

// refusedRecord is err as a domain.InvalidField of "content" when
// Cloudflare refused the record it wrote as invalid, such as a CNAME
// beside another record of its name.
func refusedRecord(err error) error {
	var status *statusError
	if errors.As(err, &status) && status.status == http.StatusBadRequest {
		return domain.InvalidField("content", "Cloudflare refused the record: "+status.message)
	}
	return err
}

func (c *Client) SSLMode(ctx context.Context, token, zoneID string) (domain.CloudflareSSLMode, error) {
	var out struct {
		Value domain.CloudflareSSLMode `json:"value"`
	}
	_, err := c.call(ctx, http.MethodGet, "/zones/"+url.PathEscape(zoneID)+"/settings/ssl", token, nil, &out)
	return out.Value, err
}

func (c *Client) SetSSLMode(ctx context.Context, token, zoneID string, mode domain.CloudflareSSLMode) error {
	var out json.RawMessage
	_, err := c.call(ctx, http.MethodPatch, "/zones/"+url.PathEscape(zoneID)+"/settings/ssl", token, map[string]domain.CloudflareSSLMode{"value": mode}, &out)
	return err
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
