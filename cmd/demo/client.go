package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
)

const requestTimeout = 10 * time.Second

// site is the running server and the origin that browsers use for it.
type site struct{ url, origin string }

// person is a signed-in browser. The data goes in through the API, as a
// person would enter it, so the audit log, sessions, events and versions are
// what they would be. After the first error the other calls do nothing, and
// err says what it was.
type person struct {
	ctx  context.Context
	site site
	http *http.Client
	csrf string
	err  error
}

func (s site) signIn(ctx context.Context, username string) *person {
	jar, err := cookiejar.New(nil)
	p := &person{ctx: ctx, site: s, http: &http.Client{Jar: jar, Timeout: requestTimeout}, err: err}
	var me struct {
		CSRF string `json:"csrf_token"`
	}
	p.post("/auth/login", object{"username": username, "password": demoPassword}, &me)
	p.csrf = me.CSRF
	return p
}

type object = map[string]any

func (p *person) post(path string, body, out any) { p.send(http.MethodPost, path, "", body, out) }

func (p *person) delete(path string) { p.send(http.MethodDelete, path, "", nil, nil) }

// put replaces what is at path.
func (p *person) put(path string, body any) {
	etag := p.send(http.MethodGet, path, "", nil, nil)
	p.send(http.MethodPut, path, etag, body, nil)
}

func (p *person) send(method, path, etag string, body, out any) string {
	if p.err != nil {
		return ""
	}
	tag, err := p.try(method, path, etag, body, out)
	if err != nil {
		p.err = fmt.Errorf("%s %s: %w", method, path, err)
	}
	return tag
}

func (p *person) try(method, path, etag string, body, out any) (string, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return "", err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(p.ctx, method, p.site.url+"/api/v1"+path, r)
	if err != nil {
		return "", err
	}
	for k, v := range map[string]string{"Content-Type": "application/json", "Origin": p.site.origin, "X-CSRF-Token": p.csrf, "If-Match": etag,
		"User-Agent": "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"} {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	res, err := p.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	if res.StatusCode >= http.StatusBadRequest {
		return "", fmt.Errorf("%s: %s", res.Status, b)
	}
	if out != nil {
		err = json.Unmarshal(b, out)
	}
	return res.Header.Get("ETag"), err
}

// token issues an API token with permissions such as users:read.
func (p *person) token(name string, days int, permissions ...string) string {
	list := []object{}
	for _, s := range permissions {
		on, action, _ := strings.Cut(s, ":")
		list = append(list, object{"object": on, "action": action})
	}
	var out struct {
		Token string `json:"token"`
	}
	p.post("/auth/tokens", object{"name": name, "permissions": list, "expires_in": days * 24 * 60 * 60}, &out)
	return out.Token
}

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

type toolCall struct {
	name string
	args object
}

// assistant calls tools of the MCP server. That a tool refuses is part of the
// demo, and no error.
func (s site) assistant(ctx context.Context, token string, calls ...toolCall) error {
	c, err := mcp.NewClient(&mcp.Implementation{Name: config.Name + "-demo", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: s.url + "/mcp", HTTPClient: &http.Client{Transport: bearer(token), Timeout: requestTimeout}, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		return fmt.Errorf("connect to the MCP server: %w", err)
	}
	defer func() { _ = c.Close() }()
	for _, t := range calls {
		if _, err := c.CallTool(ctx, &mcp.CallToolParams{Name: t.name, Arguments: t.args}); err != nil {
			return fmt.Errorf("tool %s: %w", t.name, err)
		}
	}
	return nil
}
