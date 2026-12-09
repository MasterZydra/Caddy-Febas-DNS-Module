// Package febas implements Caddy's DNS challenge provider for Febas.
package febas

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/libdns/libdns"
)

const apiURL = "https://www.febas.de/api/dns.php"

var defaultClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// Provider manages TXT records using the Febas DNS API.
type Provider struct {
	CustomerID string `json:"customer_id,omitempty"`
	APIToken   string `json:"api_token,omitempty"`

	client   *http.Client
	endpoint string
}

func init() {
	caddy.RegisterModule(Provider{})
}

func (Provider) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "dns.providers.febas",
		New: func() caddy.Module { return new(Provider) },
	}
}

func (p *Provider) Provision(_ caddy.Context) error {
	replacer := caddy.NewReplacer()
	p.CustomerID = replacer.ReplaceAll(p.CustomerID, "")
	p.APIToken = replacer.ReplaceAll(p.APIToken, "")
	return p.validateCredentials()
}

func (p *Provider) validateCredentials() error {
	if strings.TrimSpace(p.CustomerID) == "" || strings.TrimSpace(p.APIToken) == "" {
		return fmt.Errorf("febas: customer_id and api_token are required")
	}
	return nil
}

// UnmarshalCaddyfile parses "febas <customer_id> <api_token>".
func (p *Provider) UnmarshalCaddyfile(d *caddyfile.Dispenser) error {
	d.Next()
	if !d.Args(&p.CustomerID, &p.APIToken) || d.NextArg() {
		return d.ArgErr()
	}
	if d.NextBlock(d.Nesting()) {
		return d.Err("febas does not accept a configuration block")
	}
	return nil
}

func (p *Provider) AppendRecords(ctx context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {
	return p.changeRecords(ctx, "add", zone, records)
}

func (p *Provider) DeleteRecords(ctx context.Context, zone string, records []libdns.Record) ([]libdns.Record, error) {
	return p.changeRecords(ctx, "delete", zone, records)
}

func (p *Provider) changeRecords(ctx context.Context, action, zone string, records []libdns.Record) ([]libdns.Record, error) {
	if err := p.validateCredentials(); err != nil {
		return nil, err
	}
	zone = strings.TrimSuffix(zone, ".")
	if zone == "" {
		return nil, fmt.Errorf("febas: zone is required")
	}

	type request struct {
		record libdns.TXT
		domain string
	}
	requests := make([]request, 0, len(records))
	for _, record := range records {
		if record == nil {
			return nil, fmt.Errorf("febas: nil record")
		}
		rr := record.RR()
		if rr.Type != "TXT" || rr.Data == "" || rr.Name == "" {
			return nil, fmt.Errorf("febas: only named TXT records with a non-empty value are supported")
		}
		domain := strings.TrimSuffix(libdns.AbsoluteName(rr.Name, zone), ".")
		if !strings.EqualFold(domain, zone) && !strings.HasSuffix(strings.ToLower(domain), "."+strings.ToLower(zone)) {
			return nil, fmt.Errorf("febas: record name %q is outside zone %q", rr.Name, zone)
		}
		if action == "add" && rr.TTL != 0 && (rr.TTL < 60*time.Second || rr.TTL > 86400*time.Second || rr.TTL%time.Second != 0) {
			return nil, fmt.Errorf("febas: TTL must be a whole number of seconds between 60 and 86400")
		}
		requests = append(requests, request{libdns.TXT{Name: rr.Name, Text: rr.Data, TTL: rr.TTL}, domain})
	}

	var result []libdns.Record
	for _, req := range requests {
		form := url.Values{
			"kundenid": {p.CustomerID},
			"token":    {p.APIToken},
			"action":   {action},
			"domain":   {req.domain},
			"type":     {"TXT"},
			"value":    {req.record.Text},
		}
		if action == "add" && req.record.TTL != 0 {
			form.Set("ttl", strconv.FormatInt(int64(req.record.TTL/time.Second), 10))
		}
		changed, err := p.send(ctx, form)
		if err != nil {
			return result, fmt.Errorf("febas: %s TXT record %q: %w", action, req.domain, err)
		}
		// CertMagic requires a record back even if this value already exists.
		if action == "add" || changed {
			result = append(result, req.record)
		}
	}
	return result, nil
}

func (p *Provider) send(ctx context.Context, form url.Values) (bool, error) {
	endpoint := p.endpoint
	if endpoint == "" {
		endpoint = apiURL
	}
	client := p.client
	if client == nil {
		client = defaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return false, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return false, fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return false, fmt.Errorf("read response: %w", err)
	}
	var response struct {
		OK      bool              `json:"ok"`
		Error   string            `json:"error"`
		Changes []json.RawMessage `json:"changes"`
	}
	parseErr := json.Unmarshal(body, &response)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || (parseErr == nil && !response.OK) {
		message := response.Error
		for _, secret := range []string{p.APIToken, p.CustomerID, form.Get("value")} {
			if secret != "" {
				message = strings.ReplaceAll(message, secret, "[redacted]")
			}
		}
		if message != "" {
			return false, fmt.Errorf("API error (HTTP %d): %s", resp.StatusCode, message)
		}
		return false, fmt.Errorf("API error (HTTP %d)", resp.StatusCode)
	}
	if parseErr != nil || response.Changes == nil {
		return false, fmt.Errorf("invalid API response (HTTP %d)", resp.StatusCode)
	}
	return len(response.Changes) > 0, nil
}

var (
	_ caddy.Module          = (*Provider)(nil)
	_ caddy.Provisioner     = (*Provider)(nil)
	_ caddyfile.Unmarshaler = (*Provider)(nil)
	_ libdns.RecordAppender = (*Provider)(nil)
	_ libdns.RecordDeleter  = (*Provider)(nil)
)
