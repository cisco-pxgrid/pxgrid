// Package pxgrid is a client for the Cisco ISE pxGrid 2.0 control and REST
// APIs. Use it to activate an account, discover services, obtain access
// secrets, call service REST APIs, and locate pubsub brokers (see package
// pubsub for the websocket/STOMP side).
package pxgrid

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Defaults applied by NewClient when the corresponding Config field is zero.
const (
	DefaultPort    = 8910
	DefaultTimeout = 10 * time.Second
)

// Config configures a Client.
type Config struct {
	// Hosts are pxGrid controller hostnames or IPs. They are tried in order;
	// a host that fails at the transport level (DNS, connect, TLS) causes
	// the next one to be tried. HTTP errors do not trigger failover.
	Hosts []string
	// Port is the controller port. Defaults to DefaultPort.
	Port int
	// NodeName is the pxGrid client node name.
	NodeName string
	// Password is the node's shared secret for password authentication.
	// Leave empty when authenticating with a client certificate only.
	Password string
	// Description is sent with AccountActivate.
	Description string
	// TLSConfig is used for all connections. Nil means system roots and
	// full verification. See NewTLSConfig.
	TLSConfig *tls.Config
	// Timeout bounds each HTTP request. Defaults to DefaultTimeout.
	Timeout time.Duration
	// DiscoveryOverride, if set, replaces the host part of every URL
	// returned by service discovery (restBaseUrl, wsUrl). Useful for labs
	// without working DNS.
	DiscoveryOverride string
	// Logger receives debug logs. Nil discards. Secrets are never logged.
	Logger *slog.Logger
}

// Client talks to the pxGrid control plane and to service REST APIs. It is
// safe for concurrent use.
type Client struct {
	cfg  Config
	http *http.Client
	log  *slog.Logger

	mu      sync.Mutex
	hostIdx int               // index of the last host that worked
	secrets map[string]string // peer node name -> access secret
}

// NewClient validates cfg, applies defaults and returns a Client.
func NewClient(cfg Config) (*Client, error) {
	if len(cfg.Hosts) == 0 {
		return nil, errors.New("pxgrid: at least one host is required")
	}
	if cfg.NodeName == "" {
		return nil, errors.New("pxgrid: node name is required")
	}
	if cfg.Port == 0 {
		cfg.Port = DefaultPort
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = DefaultTimeout
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Client{
		cfg:     cfg,
		http:    newHTTPClient(cfg.TLSConfig, cfg.Timeout),
		log:     log,
		secrets: make(map[string]string),
	}, nil
}

func newHTTPClient(tlsConfig *tls.Config, timeout time.Duration) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	if tlsConfig != nil {
		t.TLSClientConfig = tlsConfig.Clone()
	}
	return &http.Client{Transport: t, Timeout: timeout}
}

// Config returns the effective configuration (with defaults applied).
func (c *Client) Config() Config { return c.cfg }

// TLSConfig returns the TLS configuration in use (may be nil).
func (c *Client) TLSConfig() *tls.Config { return c.cfg.TLSConfig }

// Service is a pxGrid service instance as returned by ServiceLookup.
type Service struct {
	Name       string            `json:"name"`
	NodeName   string            `json:"nodeName"`
	Properties map[string]string `json:"properties"`
}

// Account states returned by AccountActivate.
const (
	AccountEnabled  = "ENABLED"
	AccountPending  = "PENDING"
	AccountDisabled = "DISABLED"
)

// AccountActivateResponse is the AccountActivate reply.
type AccountActivateResponse struct {
	AccountState string `json:"accountState"`
	Version      string `json:"version"`
}

// AccountActivate activates the client account. A new account stays
// PENDING until an ISE admin approves it, unless auto-approval is enabled.
func (c *Client) AccountActivate(ctx context.Context) (*AccountActivateResponse, error) {
	req := map[string]string{}
	if c.cfg.Description != "" {
		req["description"] = c.cfg.Description
	}
	var resp AccountActivateResponse
	if err := c.control(ctx, "AccountActivate", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// WaitForActivation calls AccountActivate every interval until the account
// is ENABLED or ctx is done. Each non-enabled state is logged at Info.
func (c *Client) WaitForActivation(ctx context.Context, interval time.Duration) error {
	for {
		resp, err := c.AccountActivate(ctx)
		if err != nil {
			return err
		}
		if resp.AccountState == AccountEnabled {
			return nil
		}
		c.log.InfoContext(ctx, "pxGrid account not enabled yet; approve it in ISE",
			"node", c.cfg.NodeName, "state", resp.AccountState, "retry_in", interval)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

// ServiceLookup returns all instances of the named service. An unknown
// service yields an empty slice, not an error.
func (c *Client) ServiceLookup(ctx context.Context, name string) ([]Service, error) {
	var resp struct {
		Services []Service `json:"services"`
	}
	if err := c.control(ctx, "ServiceLookup", map[string]string{"name": name}, &resp); err != nil {
		return nil, err
	}
	return resp.Services, nil
}

// ErrServiceNotFound is returned (wrapped) when a lookup finds no instances.
var ErrServiceNotFound = errors.New("pxgrid: service not found")

// LookupFirst returns the first instance of the named service.
func (c *Client) LookupFirst(ctx context.Context, name string) (Service, error) {
	svcs, err := c.ServiceLookup(ctx, name)
	if err != nil {
		return Service{}, err
	}
	if len(svcs) == 0 {
		return Service{}, fmt.Errorf("%w: %s (check the name and that this node is authorized for it)", ErrServiceNotFound, name)
	}
	return svcs[0], nil
}

// ServiceRegistration is the ServiceRegister reply.
type ServiceRegistration struct {
	ID                   string `json:"id"`
	ReregisterTimeMillis int64  `json:"reregisterTimeMillis"`
}

// ReregisterInterval returns how often the registration must be refreshed.
func (r *ServiceRegistration) ReregisterInterval() time.Duration {
	return time.Duration(r.ReregisterTimeMillis) * time.Millisecond
}

// ServiceRegister registers a custom service provided by this node.
func (c *Client) ServiceRegister(ctx context.Context, name string, properties map[string]string) (*ServiceRegistration, error) {
	var resp ServiceRegistration
	req := map[string]any{"name": name, "properties": properties}
	if err := c.control(ctx, "ServiceRegister", req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ServiceReregister refreshes a registration before it expires.
func (c *Client) ServiceReregister(ctx context.Context, id string) error {
	return c.control(ctx, "ServiceReregister", map[string]string{"id": id}, nil)
}

// ServiceUnregister removes a registration.
func (c *Client) ServiceUnregister(ctx context.Context, id string) error {
	return c.control(ctx, "ServiceUnregister", map[string]string{"id": id}, nil)
}

// AccessSecret returns the access secret for talking to peerNode, fetching
// it on first use and caching it afterwards.
func (c *Client) AccessSecret(ctx context.Context, peerNode string) (string, error) {
	c.mu.Lock()
	s, ok := c.secrets[peerNode]
	c.mu.Unlock()
	if ok {
		return s, nil
	}
	var resp struct {
		Secret string `json:"secret"`
	}
	if err := c.control(ctx, "AccessSecret", map[string]string{"peerNodeName": peerNode}, &resp); err != nil {
		return "", err
	}
	c.mu.Lock()
	c.secrets[peerNode] = resp.Secret
	c.mu.Unlock()
	return resp.Secret, nil
}

// forgetSecret drops the cached access secret for peerNode, so the next use
// fetches a new one.
func (c *Client) forgetSecret(peerNode string) {
	c.mu.Lock()
	delete(c.secrets, peerNode)
	c.mu.Unlock()
}

// Query POSTs req as JSON to the service's restBaseUrl + "/" + api, using
// the access secret for the service's node, and decodes the reply into resp.
// resp may be nil. An empty reply body leaves resp untouched. Pass a
// *json.RawMessage to get the raw reply.
func (c *Client) Query(ctx context.Context, svc Service, api string, req, resp any) error {
	base := svc.Properties["restBaseUrl"]
	if base == "" {
		return fmt.Errorf("pxgrid: service %s on %s has no restBaseUrl", svc.Name, svc.NodeName)
	}
	u, err := c.OverrideURL(base + "/" + api)
	if err != nil {
		return err
	}
	secret, err := c.AccessSecret(ctx, svc.NodeName)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPost, u, c.cfg.NodeName, secret, req, resp)
}

// OverrideURL applies Config.DiscoveryOverride to a discovered URL, keeping
// scheme, port and path. It returns raw unchanged if no override is set.
func (c *Client) OverrideURL(raw string) (string, error) {
	if c.cfg.DiscoveryOverride == "" {
		return raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("pxgrid: bad discovered URL %q: %w", raw, err)
	}
	if p := u.Port(); p != "" {
		u.Host = net.JoinHostPort(c.cfg.DiscoveryOverride, p)
	} else {
		u.Host = c.cfg.DiscoveryOverride
	}
	c.log.Debug("discovery override", "from", raw, "to", u.String())
	return u.String(), nil
}

// control calls a /pxgrid/control/ operation, failing over across hosts on
// transport errors.
func (c *Client) control(ctx context.Context, op string, req, resp any) error {
	c.mu.Lock()
	start := c.hostIdx
	c.mu.Unlock()

	var errs []error
	for i := range c.cfg.Hosts {
		idx := (start + i) % len(c.cfg.Hosts)
		host := c.cfg.Hosts[idx]
		u := "https://" + net.JoinHostPort(host, strconv.Itoa(c.cfg.Port)) + "/pxgrid/control/" + op
		err := c.do(ctx, http.MethodPost, u, c.cfg.NodeName, c.cfg.Password, req, resp)
		if err == nil {
			c.mu.Lock()
			c.hostIdx = idx
			c.mu.Unlock()
			return nil
		}
		var herr *HTTPError
		if errors.As(err, &herr) || ctx.Err() != nil {
			return err
		}
		c.log.DebugContext(ctx, "controller unreachable, trying next", "host", host, "err", err)
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (c *Client) do(ctx context.Context, method, u, user, pass string, req, resp any) error {
	return doJSON(ctx, c.http, c.log, method, u, user, pass, nil, req, resp)
}

// HTTPError is returned when a server replies with a non-2xx status.
type HTTPError struct {
	Method     string
	URL        string
	StatusCode int
	// Body is the first 512 bytes of a non-HTML reply. HTML error pages
	// (ISE's Tomcat default) are dropped as noise.
	Body string
}

func (e *HTTPError) Error() string {
	msg := fmt.Sprintf("pxgrid: %s %s: %d %s", e.Method, e.URL, e.StatusCode, http.StatusText(e.StatusCode))
	if e.Body != "" {
		msg += ": " + e.Body
	}
	return msg
}

// doJSON performs one JSON request. user may be empty for no auth.
func doJSON(ctx context.Context, hc *http.Client, log *slog.Logger, method, u, user, pass string,
	header http.Header, req, resp any) error {
	var body io.Reader
	if req != nil {
		b, err := json.Marshal(req)
		if err != nil {
			return fmt.Errorf("pxgrid: encoding request: %w", err)
		}
		body = bytes.NewReader(b)
	}
	hreq, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return fmt.Errorf("pxgrid: %w", err)
	}
	hreq.Header.Set("Accept", "application/json")
	if req != nil {
		hreq.Header.Set("Content-Type", "application/json")
	}
	for k, vs := range header {
		hreq.Header[k] = vs
	}
	if user != "" {
		hreq.SetBasicAuth(user, pass)
	}

	log.DebugContext(ctx, "request", "method", method, "url", u, "user", user)
	hresp, err := hc.Do(hreq)
	if err != nil {
		return fmt.Errorf("pxgrid: %w", err)
	}
	defer hresp.Body.Close()
	data, err := io.ReadAll(hresp.Body)
	if err != nil {
		return fmt.Errorf("pxgrid: reading %s reply: %w", u, err)
	}
	log.DebugContext(ctx, "response", "url", u, "status", hresp.StatusCode, "bytes", len(data))

	if hresp.StatusCode < 200 || hresp.StatusCode > 299 {
		herr := &HTTPError{Method: method, URL: u, StatusCode: hresp.StatusCode}
		if !strings.Contains(hresp.Header.Get("Content-Type"), "html") {
			herr.Body = string(bytes.TrimSpace(data[:min(len(data), 512)]))
		}
		return herr
	}
	if resp == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, resp); err != nil {
		return fmt.Errorf("pxgrid: decoding %s reply: %w", u, err)
	}
	return nil
}
