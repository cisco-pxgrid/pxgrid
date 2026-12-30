package pxgrid_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/einarnn/pxgrid-util-go/internal/fakeise"
	"github.com/einarnn/pxgrid-util-go/pxgrid"
)

func newClient(t *testing.T, ise *fakeise.Server, mod ...func(*pxgrid.Config)) *pxgrid.Client {
	t.Helper()
	cfg := pxgrid.Config{
		Hosts:     []string{ise.Host()},
		Port:      ise.Port(),
		NodeName:  fakeise.NodeName,
		Password:  fakeise.NodePassword,
		TLSConfig: ise.TLSConfig(),
		Timeout:   5 * time.Second,
	}
	for _, m := range mod {
		m(&cfg)
	}
	c, err := pxgrid.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewClientValidation(t *testing.T) {
	if _, err := pxgrid.NewClient(pxgrid.Config{NodeName: "n"}); err == nil {
		t.Error("no hosts: want error")
	}
	if _, err := pxgrid.NewClient(pxgrid.Config{Hosts: []string{"h"}}); err == nil {
		t.Error("no node: want error")
	}
	c, err := pxgrid.NewClient(pxgrid.Config{Hosts: []string{"h"}, NodeName: "n"})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Config(); got.Port != pxgrid.DefaultPort || got.Timeout != pxgrid.DefaultTimeout {
		t.Errorf("defaults not applied: %+v", got)
	}
}

func TestWaitForActivation(t *testing.T) {
	ise := fakeise.New(t)
	ise.SetPending(2)
	c := newClient(t, ise, func(c *pxgrid.Config) { c.Description = "unit test" })
	if err := c.WaitForActivation(t.Context(), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if d := ise.Descriptions(); len(d) != 3 || d[0] != "unit test" {
		t.Errorf("descriptions = %q, want 3 x unit test", d)
	}
}

func TestWaitForActivationCancel(t *testing.T) {
	ise := fakeise.New(t)
	ise.SetPending(1000)
	c := newClient(t, ise)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := c.WaitForActivation(ctx, 10*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want deadline exceeded", err)
	}
}

func TestBadPasswordIsHTTPError(t *testing.T) {
	ise := fakeise.New(t)
	c := newClient(t, ise, func(c *pxgrid.Config) { c.Password = "wrong" })
	_, err := c.AccountActivate(t.Context())
	var herr *pxgrid.HTTPError
	if !errors.As(err, &herr) || herr.StatusCode != http.StatusUnauthorized {
		t.Fatalf("err = %v, want 401 HTTPError", err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Error("error message leaks the password")
	}
	if herr.Body != "" || !strings.HasSuffix(err.Error(), "401 Unauthorized") {
		t.Errorf("HTML error page not suppressed: %q", err.Error())
	}
}

func TestServiceLookup(t *testing.T) {
	ise := fakeise.New(t)
	c := newClient(t, ise)
	svcs, err := c.ServiceLookup(t.Context(), "com.cisco.ise.session")
	if err != nil {
		t.Fatal(err)
	}
	if len(svcs) != 1 || svcs[0].NodeName != fakeise.ServiceNode || svcs[0].Properties["sessionTopic"] == "" {
		t.Errorf("unexpected services: %+v", svcs)
	}
	svcs, err = c.ServiceLookup(t.Context(), "com.example.nope")
	if err != nil || len(svcs) != 0 {
		t.Errorf("unknown service: %v, %v", svcs, err)
	}
	if _, err := c.LookupFirst(t.Context(), "com.example.nope"); !errors.Is(err, pxgrid.ErrServiceNotFound) {
		t.Errorf("LookupFirst unknown: %v", err)
	}
}

func TestQuery(t *testing.T) {
	ise := fakeise.New(t)
	ise.SetResponse("com.cisco.ise.session/getSessions", 200, `{"sessions":[{"macAddress":"00:11:22:33:44:55"}]}`)
	c := newClient(t, ise)
	svc, err := c.LookupFirst(t.Context(), "com.cisco.ise.session")
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Sessions []map[string]string `json:"sessions"`
	}
	req := pxgrid.QueryRequest{Filter: "sessions[?state=='STARTED']"}
	if err := c.Query(t.Context(), svc, "getSessions", req, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Sessions) != 1 {
		t.Errorf("sessions = %+v", resp.Sessions)
	}
	reqs := ise.Requests()
	if len(reqs) != 1 || reqs[0].User != fakeise.NodeName || reqs[0].Body != `{"filter":"sessions[?state=='STARTED']"}` {
		t.Errorf("requests = %+v", reqs)
	}
}

func TestQueryEmptyBodyAndErrors(t *testing.T) {
	ise := fakeise.New(t)
	ise.SetResponse("com.cisco.ise.config.anc/applyEndpointByMacAddress", 200, "")
	ise.SetResponse("com.cisco.ise.config.anc/getPolicies", 500, "boom")
	c := newClient(t, ise)
	svc, err := c.LookupFirst(t.Context(), "com.cisco.ise.config.anc")
	if err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(nil)
	if err := c.Query(t.Context(), svc, "applyEndpointByMacAddress", map[string]string{}, &raw); err != nil {
		t.Errorf("empty body: %v", err)
	}
	if raw != nil {
		t.Errorf("empty body decoded to %q", raw)
	}
	err = c.Query(t.Context(), svc, "getPolicies", map[string]string{}, &raw)
	var herr *pxgrid.HTTPError
	if !errors.As(err, &herr) || herr.StatusCode != 500 || herr.Body != "boom" {
		t.Errorf("500: %v", err)
	}
	if err := c.Query(t.Context(), pxgrid.Service{Name: "x"}, "y", nil, nil); err == nil {
		t.Error("service without restBaseUrl: want error")
	}
}

func TestDiscoveryOverride(t *testing.T) {
	ise := fakeise.New(t)
	ise.DiscoveredHost = "ise.invalid"
	c := newClient(t, ise)
	svc, err := c.LookupFirst(t.Context(), "com.cisco.ise.session")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Query(t.Context(), svc, "getSessions", struct{}{}, nil); err == nil {
		t.Fatal("expected failure resolving ise.invalid without override")
	}
	c = newClient(t, ise, func(c *pxgrid.Config) { c.DiscoveryOverride = ise.Host() })
	if err := c.Query(t.Context(), svc, "getSessions", struct{}{}, nil); err != nil {
		t.Fatalf("with override: %v", err)
	}
	got, err := c.OverrideURL("wss://ise.invalid/pxgrid/ise/pubsub")
	if err != nil || got != "wss://"+ise.Host()+"/pxgrid/ise/pubsub" {
		t.Errorf("OverrideURL without port = %q, %v", got, err)
	}
}

func TestHostFailover(t *testing.T) {
	ise := fakeise.New(t)
	// Hosts share one port, so fail over from an unresolvable name to the real host.
	c := newClient(t, ise, func(c *pxgrid.Config) { c.Hosts = []string{"no-such-host.invalid", ise.Host()} })
	if _, err := c.AccountActivate(t.Context()); err != nil {
		t.Fatalf("failover: %v", err)
	}
	c = newClient(t, ise, func(c *pxgrid.Config) { c.Hosts = []string{"a.invalid", "b.invalid"} })
	if _, err := c.AccountActivate(t.Context()); err == nil || !strings.Contains(err.Error(), "b.invalid") {
		t.Errorf("all hosts down: err = %v", err)
	}
}

func TestServiceRegisterLifecycle(t *testing.T) {
	ise := fakeise.New(t)
	c := newClient(t, ise)
	reg, err := c.ServiceRegister(t.Context(), "com.example.custom", map[string]string{
		"wsPubsubService": "com.cisco.ise.pubsub", "customTopic": "/topic/com.example.custom",
	})
	if err != nil {
		t.Fatal(err)
	}
	if reg.ReregisterInterval() != 5*time.Minute {
		t.Errorf("reregister interval = %v", reg.ReregisterInterval())
	}
	if err := c.ServiceReregister(t.Context(), reg.ID); err != nil {
		t.Errorf("reregister: %v", err)
	}
	topic, err := c.LookupTopic(t.Context(), "com.example.custom", "customTopic")
	if err != nil || topic.Destination != "/topic/com.example.custom" {
		t.Errorf("LookupTopic = %+v, %v", topic, err)
	}
	if err := c.ServiceUnregister(t.Context(), reg.ID); err != nil {
		t.Errorf("unregister: %v", err)
	}
	if len(ise.Registrations()) != 0 {
		t.Errorf("registrations left: %v", ise.Registrations())
	}
}

func TestAccessSecretCached(t *testing.T) {
	ise := fakeise.New(t)
	c := newClient(t, ise)
	a, err := c.AccessSecret(t.Context(), fakeise.ServiceNode)
	if err != nil {
		t.Fatal(err)
	}
	ise.Close() // further control calls would fail
	b, err := c.AccessSecret(t.Context(), fakeise.ServiceNode)
	if err != nil || a != b {
		t.Errorf("cached secret: %q vs %q, %v", a, b, err)
	}
}

func TestLookupTopicErrors(t *testing.T) {
	ise := fakeise.New(t)
	c := newClient(t, ise)
	_, err := c.LookupTopic(t.Context(), "com.cisco.ise.session", "nope")
	if err == nil || !strings.Contains(err.Error(), "groupTopic, sessionTopic") {
		t.Errorf("bad topic err = %v", err)
	}
	if _, err := c.LookupTopic(t.Context(), "com.example.none", "x"); !errors.Is(err, pxgrid.ErrServiceNotFound) {
		t.Errorf("unknown service err = %v", err)
	}
	if _, err := c.LookupTopic(t.Context(), "com.cisco.ise.session", "restBaseUrl"); err == nil {
		t.Error("restBaseUrl accepted as topic")
	}
	if _, err := c.Brokers(t.Context(), "com.example.none"); !errors.Is(err, pxgrid.ErrServiceNotFound) {
		t.Errorf("Brokers unknown err = %v", err)
	}
}

func TestCreateAccount(t *testing.T) {
	ise := fakeise.New(t)
	acct, err := pxgrid.CreateAccount(t.Context(), pxgrid.CreateAccountRequest{
		Host: ise.Host(), Port: ise.Port(), ERSPort: ise.Port(),
		NodeName: "new-node", Description: "created by test",
		AdminUser: fakeise.AdminUser, AdminPassword: fakeise.AdminPassword,
		TLSConfig: ise.TLSConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if acct.NodeName != "new-node" || acct.Password == "" || acct.Hostname != ise.Host() {
		t.Errorf("account = %+v", acct)
	}
	if a := ise.Approved(); len(a) != 1 || a[0] != "new-node" {
		t.Errorf("approved = %v", a)
	}
	// New credentials work.
	c := newClient(t, ise, func(c *pxgrid.Config) { c.NodeName, c.Password = acct.NodeName, acct.Password })
	if _, err := c.AccountActivate(t.Context()); err != nil {
		t.Errorf("activate with new account: %v", err)
	}
}

func TestCreateAccountErrors(t *testing.T) {
	ise := fakeise.New(t)
	base := pxgrid.CreateAccountRequest{
		Host: ise.Host(), Port: ise.Port(), ERSPort: ise.Port(), NodeName: "n2",
		AdminUser: fakeise.AdminUser, AdminPassword: "wrong", TLSConfig: ise.TLSConfig(),
	}
	acct, err := pxgrid.CreateAccount(t.Context(), base)
	if err == nil || !strings.Contains(err.Error(), "ERS") {
		t.Errorf("bad admin password: %v", err)
	}
	if acct == nil || acct.NodeName != "n2" || acct.Password == "" {
		t.Errorf("created-but-unapproved account not returned: %+v", acct)
	}
	base.NodeName = fakeise.NodeName // exists
	if acct, err := pxgrid.CreateAccount(t.Context(), base); err == nil || !strings.Contains(err.Error(), "create") || acct != nil {
		t.Errorf("existing node: %+v, %v", acct, err)
	}
	if _, err := pxgrid.CreateAccount(t.Context(), pxgrid.CreateAccountRequest{}); err == nil {
		t.Error("empty request: want error")
	}
}

func TestUntrustedServerRejected(t *testing.T) {
	ise := fakeise.New(t)
	c := newClient(t, ise, func(c *pxgrid.Config) { c.TLSConfig = nil })
	if _, err := c.AccountActivate(t.Context()); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("err = %v, want certificate verification failure", err)
	}
}
