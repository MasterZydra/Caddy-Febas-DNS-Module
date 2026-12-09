package febas

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/caddyfile"
	"github.com/libdns/libdns"
)

func TestChallengeRecords(t *testing.T) {
	var mu sync.Mutex
	values := map[string]bool{"existing": true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RawQuery != "" {
			t.Errorf("expected POST without query, got %s %s", r.Method, r.URL.String())
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for key, expected := range (url.Values{
			"kundenid": {"123"}, "token": {"secret"}, "domain": {"_acme-challenge.example.com"}, "type": {"TXT"},
		}) {
			if got := r.PostForm.Get(key); got != expected[0] {
				t.Errorf("%s = %q, want %q", key, got, expected[0])
			}
		}
		value := r.PostForm.Get("value")
		if value == "" {
			t.Error("empty value could delete all TXT records")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.PostForm.Get("action") {
		case "add":
			if r.PostForm.Get("ttl") != "300" {
				t.Errorf("unexpected TTL: %s", r.PostForm.Get("ttl"))
			}
			values[value] = true
			fmt.Fprint(w, `{"ok":true,"changes":[{}]}`)
		case "delete":
			if r.PostForm.Has("ttl") {
				t.Error("delete must not send TTL")
			}
			if values[value] {
				delete(values, value)
				fmt.Fprint(w, `{"ok":true,"changes":[{}]}`)
			} else {
				fmt.Fprint(w, `{"ok":true,"changes":[]}`)
			}
		default:
			t.Errorf("unexpected action: %s", r.PostForm.Get("action"))
		}
	}))
	defer server.Close()
	p := &Provider{CustomerID: "123", APIToken: "secret", client: server.Client(), endpoint: server.URL}
	records := []libdns.Record{
		libdns.RR{Type: "TXT", Name: "_acme-challenge", Data: "first", TTL: 300 * time.Second},
		libdns.TXT{Name: "_acme-challenge", Text: "second", TTL: 300 * time.Second},
	}
	added, err := p.AppendRecords(context.Background(), "example.com.", records)
	if err != nil || len(added) != 2 {
		t.Fatalf("append: %v, %v", added, err)
	}
	deleted, err := p.DeleteRecords(context.Background(), "example.com.", added[:1])
	if err != nil || len(deleted) != 1 {
		t.Fatalf("delete: %v, %v", deleted, err)
	}
	deleted, err = p.DeleteRecords(context.Background(), "example.com.", added[:1])
	if err != nil || len(deleted) != 0 {
		t.Fatalf("delete nonexistent: %v, %v", deleted, err)
	}
	if !values["existing"] || !values["second"] || values["first"] {
		t.Fatalf("unexpected remaining values: %v", values)
	}
}

func TestInvalidRecordsNeverReachAPI(t *testing.T) {
	p := &Provider{CustomerID: "123", APIToken: "secret", endpoint: "http://127.0.0.1:1"}
	for _, rr := range []libdns.RR{
		{Type: "TXT", Name: "@", Data: ""},
		{Type: "A", Name: "@", Data: "192.0.2.1"},
		{Type: "TXT", Name: "", Data: "value"},
		{Type: "TXT", Name: "outside.example.net.", Data: "value"},
		{Type: "TXT", Name: "@", Data: "value", TTL: 59 * time.Second},
	} {
		_, err := p.AppendRecords(context.Background(), "example.com.", []libdns.Record{rr})
		if err == nil || strings.Contains(err.Error(), "send request") {
			t.Errorf("expected validation error for %+v, got %v", rr, err)
		}
	}
	_, err := p.DeleteRecords(context.Background(), "example.com.", []libdns.Record{libdns.TXT{Name: "@", Text: ""}})
	if err == nil || strings.Contains(err.Error(), "send request") {
		t.Fatalf("empty deletion must be rejected before the request: %v", err)
	}
}

func TestAPIErrorsAndPartialResult(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"http error", `{"error":"token secret rejected"}`, http.StatusTooManyRequests},
		{"logical error", `{"ok":false,"error":"failed"}`, http.StatusOK},
		{"invalid JSON", `not json`, http.StatusOK},
		{"missing changes", `{"ok":true}`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					fmt.Fprint(w, `{"ok":true,"changes":[{}]}`)
					return
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer server.Close()
			p := &Provider{CustomerID: "123", APIToken: "secret", client: server.Client(), endpoint: server.URL}
			records := []libdns.Record{libdns.TXT{Name: "@", Text: "one"}, libdns.TXT{Name: "@", Text: "two"}}
			got, err := p.AppendRecords(context.Background(), "example.com.", records)
			if err == nil || len(got) != 1 || strings.Contains(err.Error(), "secret") {
				t.Fatalf("partial result or error incorrect: %v, %v", got, err)
			}
		})
	}
}

func TestCaddyConfiguration(t *testing.T) {
	t.Setenv("FEBAS_TEST_ID", "123")
	t.Setenv("FEBAS_TEST_TOKEN", "secret")
	p := new(Provider)
	if err := p.UnmarshalCaddyfile(caddyfile.NewTestDispenser("febas {env.FEBAS_TEST_ID} {env.FEBAS_TEST_TOKEN}")); err != nil {
		t.Fatal(err)
	}
	if err := p.Provision(caddy.Context{}); err != nil {
		t.Fatal(err)
	}
	if p.CustomerID != "123" || p.APIToken != "secret" {
		t.Fatalf("placeholders not expanded")
	}
	for _, config := range []string{"febas", "febas 123", "febas 123 secret extra", "febas 123 secret {\n unknown value\n}"} {
		if err := new(Provider).UnmarshalCaddyfile(caddyfile.NewTestDispenser(config)); err == nil {
			t.Errorf("accepted invalid config %q", config)
		}
	}
}

func TestCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := &Provider{CustomerID: "123", APIToken: "secret"}
	_, err := p.AppendRecords(ctx, "example.com.", []libdns.Record{libdns.TXT{Name: "@", Text: "value"}})
	if err == nil {
		t.Fatal("expected cancelled request to fail")
	}
}

func TestRedirectDoesNotForwardCredentials(t *testing.T) {
	targetCalled := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetCalled = true
	}))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	p := &Provider{CustomerID: "123", APIToken: "secret", endpoint: server.URL}
	_, err := p.AppendRecords(context.Background(), "example.com.", []libdns.Record{libdns.TXT{Name: "@", Text: "value"}})
	if err == nil || targetCalled {
		t.Fatalf("redirect should fail without forwarding credentials: %v", err)
	}
}
