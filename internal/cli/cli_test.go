package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cisco-pxgrid/pxgrid/internal/fakeise"
)

// syncBuffer is a bytes.Buffer safe for concurrent write and read.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type result struct {
	stdout, stderr string
	err            error
}

func globalArgs(t *testing.T, ise *fakeise.Server) []string {
	return []string{
		"-a", ise.Host(), "--port", itoa(ise.Port()),
		"-n", fakeise.NodeName, "-w", fakeise.NodePassword,
		"-s", ise.CAFile(t),
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func runCtx(ctx context.Context, stdout, stderr *syncBuffer, args ...string) error {
	cmd := NewRootCmd(stdout, stderr)
	cmd.SetArgs(args)
	return cmd.ExecuteContext(ctx)
}

func run(t *testing.T, ise *fakeise.Server, args ...string) result {
	t.Helper()
	var out, errb syncBuffer
	all := args
	if ise != nil {
		all = append(globalArgs(t, ise), args...)
	}
	err := runCtx(t.Context(), &out, &errb, all...)
	return result{out.String(), errb.String(), err}
}

func mustRun(t *testing.T, ise *fakeise.Server, args ...string) string {
	t.Helper()
	r := run(t, ise, args...)
	if r.err != nil {
		t.Fatalf("pxgridctl %v: %v\nstderr: %s", args, r.err, r.stderr)
	}
	return r.stdout
}

func lastBody(t *testing.T, ise *fakeise.Server) map[string]any {
	t.Helper()
	reqs := ise.Requests()
	if len(reqs) == 0 {
		t.Fatal("no REST requests recorded")
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(reqs[len(reqs)-1].Body), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func lastPath(ise *fakeise.Server) string {
	reqs := ise.Requests()
	if len(reqs) == 0 {
		return ""
	}
	return reqs[len(reqs)-1].Path
}

func TestServicesListOffline(t *testing.T) {
	out := mustRun(t, nil, "services", "list")
	var names []string
	if err := json.Unmarshal([]byte(out), &names); err != nil || len(names) != len(knownServices) {
		t.Fatalf("output %q: %v", out, err)
	}
}

func TestServicesLookup(t *testing.T) {
	ise := fakeise.New(t)
	out := mustRun(t, ise, "services", "list", "--lookup")
	var all []map[string]any
	if err := json.Unmarshal([]byte(out), &all); err != nil || len(all) < 10 {
		t.Fatalf("lookup all: %d services, %v", len(all), err)
	}
	out = mustRun(t, ise, "services", "lookup", "com.cisco.ise.session")
	if !strings.Contains(out, `"sessionTopic": "/topic/com.cisco.ise.session"`) {
		t.Errorf("lookup output:\n%s", out)
	}
}

func TestEnvConfiguration(t *testing.T) {
	ise := fakeise.New(t)
	t.Setenv("PXGRID_HOSTS", ise.Host())
	t.Setenv("PXGRID_PORT", itoa(ise.Port()))
	t.Setenv("PXGRID_NODE", fakeise.NodeName)
	t.Setenv("PXGRID_PASSWORD", fakeise.NodePassword)
	t.Setenv("PXGRID_SERVER_CERT", ise.CAFile(t))
	mustRun(t, nil, "trustsec", "sgts")
	if p := lastPath(ise); p != "com.cisco.ise.config.trustsec/getSecurityGroups" {
		t.Errorf("path = %q", p)
	}
	// A flag beats the environment.
	if r := run(t, nil, "-w", "wrong", "trustsec", "sgts"); r.err == nil || !strings.Contains(r.err.Error(), "401") {
		t.Errorf("flag override: %v", r.err)
	}
	t.Setenv("PXGRID_PORT", "not-a-number")
	if r := run(t, nil, "trustsec", "sgts"); r.err == nil || !strings.Contains(r.err.Error(), "PXGRID_PORT") {
		t.Errorf("bad env: %v", r.err)
	}
}

func TestMissingRequiredGlobals(t *testing.T) {
	if r := run(t, nil, "trustsec", "sgts"); r.err == nil || !strings.Contains(r.err.Error(), "--host") {
		t.Errorf("no host: %v", r.err)
	}
	if r := run(t, nil, "-a", "x", "trustsec", "sgts"); r.err == nil || !strings.Contains(r.err.Error(), "--node") {
		t.Errorf("no node: %v", r.err)
	}
}

func TestTLSVerifiedByDefault(t *testing.T) {
	ise := fakeise.New(t)
	base := []string{"-a", ise.Host(), "--port", itoa(ise.Port()), "-n", fakeise.NodeName, "-w", fakeise.NodePassword}
	if r := run(t, nil, append(base, "trustsec", "sgts")...); r.err == nil || !strings.Contains(r.err.Error(), "certificate") {
		t.Errorf("untrusted server accepted: %v", r.err)
	}
	mustRun(t, nil, append(base, "--insecure", "trustsec", "sgts")...)
}

func TestSimpleQueries(t *testing.T) {
	ise := fakeise.New(t)
	ise.SetResponse("com.cisco.ise.config.trustsec/getSecurityGroups", 200,
		`{"securityGroups":[{"tag":2,"big":12345678901234567890,"name":"a<b"}]}`)
	out := mustRun(t, ise, "trustsec", "sgts")
	// Sorted keys, exact numbers, no HTML escaping.
	want := `{
  "securityGroups": [
    {
      "big": 12345678901234567890,
      "name": "a<b",
      "tag": 2
    }
  ]
}
`
	if out != want {
		t.Errorf("output:\n%s\nwant:\n%s", out, want)
	}

	for _, tc := range []struct {
		args []string
		path string
	}{
		{[]string{"trustsec", "sgacls"}, "com.cisco.ise.config.trustsec/getSecurityGroupAcls"},
		{[]string{"trustsec", "matrix"}, "com.cisco.ise.config.trustsec/getEgressPolicies"},
		{[]string{"profiler", "profiles"}, "com.cisco.ise.config.profiler/getProfiles"},
		{[]string{"anc", "policies"}, "com.cisco.ise.config.anc/getPolicies"},
		{[]string{"anc", "endpoints"}, "com.cisco.ise.config.anc/getEndpoints"},
		{[]string{"system", "health"}, "com.cisco.ise.system/getHealths"},
		{[]string{"system", "performance", "--start-timestamp", "T"}, "com.cisco.ise.system/getPerformances"},
		{[]string{"session", "user-groups"}, "com.cisco.ise.session/getUserGroups"},
		{[]string{"sxp", "bindings", "--filter", "tag == `2`"}, "com.cisco.ise.sxp/getBindings"},
	} {
		mustRun(t, ise, tc.args...)
		if p := lastPath(ise); p != tc.path {
			t.Errorf("%v: path = %q, want %q", tc.args, p, tc.path)
		}
	}
	if b := lastBody(t, ise); b["filter"] != "tag == `2`" {
		t.Errorf("sxp body = %v", b)
	}
}

func TestSessionQueries(t *testing.T) {
	ise := fakeise.New(t)
	mustRun(t, ise, "session", "list", "--start-timestamp", "2026-01-01T00:00:00Z", "--filter", "state == 'STARTED'")
	if b := lastBody(t, ise); b["startTimestamp"] != "2026-01-01T00:00:00Z" || b["filter"] != "state == 'STARTED'" {
		t.Errorf("body = %v", b)
	}
	mustRun(t, ise, "session", "list")
	if body := ise.Requests()[len(ise.Requests())-1].Body; body != "{}" {
		t.Errorf("empty query body = %q", body)
	}
	if r := run(t, ise, "session", "list", "--filter", "sessions[?"); r.err == nil || !strings.Contains(r.err.Error(), "JMESPath") {
		t.Errorf("bad filter: %v", r.err)
	}
	n := len(ise.Requests())
	mustRun(t, ise, "session", "list", "--filter", "sessions[?", "--no-validate-filter")
	if len(ise.Requests()) != n+1 {
		t.Error("--no-validate-filter did not send the request")
	}

	mustRun(t, ise, "session", "by-ip", "10.0.0.1")
	if b := lastBody(t, ise); b["ipAddress"] != "10.0.0.1" || lastPath(ise) != "com.cisco.ise.session/getSessionByIpAddress" {
		t.Errorf("by-ip body = %v", b)
	}
	if r := run(t, ise, "session", "by-ip", "nope"); r.err == nil {
		t.Error("invalid IP accepted")
	}
}

func TestEndpointList(t *testing.T) {
	ise := fakeise.New(t)
	mustRun(t, ise, "endpoint", "list", "--updated-since", "T1", "--count", "5", "--order", "ASC")
	b := lastBody(t, ise)
	if b["startUpdateTimestamp"] != "T1" || b["count"] != 5.0 || b["order"] != "ASC" || b["skipConfigCheck"] != true {
		t.Errorf("body = %v", b)
	}
	if _, ok := b["startCreateTimestamp"]; ok {
		t.Error("both timestamps sent")
	}
	mustRun(t, ise, "endpoint", "list", "--created-since", "T0")
	if b := lastBody(t, ise); b["startCreateTimestamp"] != "T0" {
		t.Errorf("body = %v", b)
	}
	if r := run(t, ise, "endpoint", "list"); r.err == nil {
		t.Error("no timestamp accepted")
	}
	if r := run(t, ise, "endpoint", "list", "--created-since", "a", "--updated-since", "b"); r.err == nil {
		t.Error("both timestamps accepted")
	}
	if r := run(t, ise, "endpoint", "list", "--created-since", "a", "--order", "UP"); r.err == nil {
		t.Error("bad order accepted")
	}
}

func TestCall(t *testing.T) {
	ise := fakeise.New(t)
	ise.SetResponse("com.cisco.ise.session/getSessionByMacAddress", 200, `{"state":"STARTED"}`)
	f := filepath.Join(t.TempDir(), "body.json")
	if err := os.WriteFile(f, []byte(`{"macAddress":"00:11:22:33:44:55"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out := mustRun(t, ise, "call", "--service", "com.cisco.ise.session", "--api", "getSessionByMacAddress", "--data", "@"+f)
	if !strings.Contains(out, `"state": "STARTED"`) {
		t.Errorf("output %q", out)
	}
	if b := lastBody(t, ise); b["macAddress"] != "00:11:22:33:44:55" {
		t.Errorf("body = %v", b)
	}
	if r := run(t, ise, "call", "--service", "com.cisco.ise.session", "--api", "x", "--data", "{nope"); r.err == nil {
		t.Error("invalid JSON accepted")
	}
	if r := run(t, ise, "call", "--service", "com.example.none", "--api", "x"); r.err == nil || !strings.Contains(r.err.Error(), "not found") {
		t.Errorf("unknown service: %v", r.err)
	}
}

func TestANC(t *testing.T) {
	ise := fakeise.New(t)
	ise.SetResponse("com.cisco.ise.config.anc/applyEndpointByMacAddress", 200, "")
	out := mustRun(t, ise, "anc", "apply", "--mac", "02-42-0a-14-04-23", "--policy", "QUAR")
	if out != "{}\n" {
		t.Errorf("empty reply printed as %q", out)
	}
	if b := lastBody(t, ise); b["macAddress"] != "02:42:0A:14:04:23" || b["policyName"] != "QUAR" {
		t.Errorf("apply body = %v", b)
	}
	mustRun(t, ise, "anc", "apply", "--ip", "1.2.3.4", "--policy", "QUAR")
	if lastPath(ise) != "com.cisco.ise.config.anc/applyEndpointByIpAddress" {
		t.Errorf("path = %q", lastPath(ise))
	}
	mustRun(t, ise, "anc", "clear", "--mac", "02:42:0a:14:04:23")
	if lastPath(ise) != "com.cisco.ise.config.anc/clearEndpointByMacAddress" {
		t.Errorf("path = %q", lastPath(ise))
	}
	mustRun(t, ise, "anc", "clear", "--ip", "1.2.3.4")
	if lastPath(ise) != "com.cisco.ise.config.anc/clearEndpointByIpAddress" {
		t.Errorf("path = %q", lastPath(ise))
	}
	mustRun(t, ise, "anc", "get", "--mac", "02:42:0a:14:04:23")
	if lastPath(ise) != "com.cisco.ise.config.anc/getEndpointByMacAddress" {
		t.Errorf("path = %q", lastPath(ise))
	}
	mustRun(t, ise, "anc", "create-policy", "P1", "--action", "QUARANTINE", "--action", "PORT_BOUNCE")
	if b := lastBody(t, ise); b["name"] != "P1" || len(b["actions"].([]any)) != 2 {
		t.Errorf("create body = %v", b)
	}
	mustRun(t, ise, "anc", "delete-policy", "P1")
	if b := lastBody(t, ise); b["name"] != "P1" || lastPath(ise) != "com.cisco.ise.config.anc/deletePolicyByName" {
		t.Errorf("delete body = %v", b)
	}

	for _, args := range [][]string{
		{"anc", "apply", "--mac", "zz", "--policy", "P"},
		{"anc", "apply", "--ip", "zz", "--policy", "P"},
		{"anc", "apply", "--policy", "P"},
		{"anc", "apply", "--mac", "02:42:0a:14:04:23", "--ip", "1.2.3.4", "--policy", "P"},
		{"anc", "create-policy", "P", "--action", "EXPLODE"},
		{"anc", "get", "--mac", "02:42:0a:14:04:23:00:00"},
	} {
		if r := run(t, ise, args...); r.err == nil {
			t.Errorf("%v accepted", args)
		}
	}
}

func TestANCBulk(t *testing.T) {
	ise := fakeise.New(t)
	f := filepath.Join(t.TempDir(), "macs.txt")
	if err := os.WriteFile(f, []byte("# test\n00:00:00:00:00:01\n\n00-00-00-00-00-02\n00:00:00:00:00:03"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := mustRun(t, ise, "anc", "apply-bulk", "--file", f, "--policy", "QUAR", "--workers", "2")
	var sum struct {
		Total, Succeeded int
		Failed           []any
	}
	if err := json.Unmarshal([]byte(out), &sum); err != nil || sum.Total != 3 || sum.Succeeded != 3 || len(sum.Failed) != 0 {
		t.Fatalf("summary %s: %v", out, err)
	}
	seen := map[string]bool{}
	for _, r := range ise.Requests() {
		var b map[string]string
		_ = json.Unmarshal([]byte(r.Body), &b)
		seen[b["macAddress"]] = true
	}
	// The last line has no trailing newline; Python's m[:-1] would chop it.
	if !seen["00:00:00:00:00:03"] || len(seen) != 3 {
		t.Errorf("MACs sent: %v", seen)
	}

	ise.SetResponse("com.cisco.ise.config.anc/applyEndpointByMacAddress", 500, "nope")
	r := run(t, ise, "anc", "apply-bulk", "--file", f, "--policy", "QUAR")
	if r.err == nil || !strings.Contains(r.err.Error(), "3 of 3") || !strings.Contains(r.stdout, `"macAddress": "00:00:00:00:00:01"`) {
		t.Errorf("failures: err=%v out=%s", r.err, r.stdout)
	}

	bad := filepath.Join(t.TempDir(), "bad.txt")
	_ = os.WriteFile(bad, []byte("00:00:00:00:00:01\nbogus\n"), 0o600)
	if r := run(t, ise, "anc", "apply-bulk", "--file", bad, "--policy", "Q"); r.err == nil || !strings.Contains(r.err.Error(), ":2:") {
		t.Errorf("bad line: %v", r.err)
	}
	empty := filepath.Join(t.TempDir(), "empty.txt")
	_ = os.WriteFile(empty, []byte("# only a comment\n\n"), 0o600)
	if r := run(t, ise, "anc", "apply-bulk", "--file", empty, "--policy", "Q"); r.err == nil || !strings.Contains(r.err.Error(), "no MAC addresses") {
		t.Errorf("empty file: %v", r.err)
	}
	if r := run(t, ise, "anc", "apply-bulk", "--file", f, "--policy", "Q", "--workers", "0"); r.err == nil {
		t.Error("--workers 0 accepted")
	}
}

func TestActivationWait(t *testing.T) {
	ise := fakeise.New(t)
	ise.SetPending(2)
	r := run(t, ise, "--activation-retry", "1ms", "-d", "my client", "trustsec", "sgts")
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !strings.Contains(r.stderr, "PENDING") {
		t.Errorf("stderr lacks pending notice: %s", r.stderr)
	}
	if d := ise.Descriptions(); d[0] != "my client" {
		t.Errorf("description = %q", d)
	}
}

func TestSecretsNotLogged(t *testing.T) {
	ise := fakeise.New(t)
	r := run(t, ise, "-v", "session", "list")
	if r.err != nil {
		t.Fatal(r.err)
	}
	if strings.Contains(r.stderr, fakeise.NodePassword) || strings.Contains(r.stderr, "secret-") {
		t.Errorf("secret in verbose log:\n%s", r.stderr)
	}
	if !strings.Contains(r.stderr, "level=DEBUG") {
		t.Error("-v produced no debug logs")
	}
}

func TestAccountCreate(t *testing.T) {
	ise := fakeise.New(t)
	t.Setenv("PXGRID_ERS_PASSWORD", fakeise.AdminPassword)
	base := []string{"-a", ise.Host(), "--port", itoa(ise.Port()), "-s", ise.CAFile(t), "-n", "fresh"}
	var out, errb syncBuffer
	err := runCtx(t.Context(), &out, &errb, append(base, "account", "create",
		"--ers-user", fakeise.AdminUser, "--ers-port", itoa(ise.Port()))...)
	if err != nil {
		t.Fatalf("%v\n%s", err, errb.String())
	}
	var acct map[string]string
	if err := json.Unmarshal([]byte(out.String()), &acct); err != nil || acct["nodeName"] != "fresh" || acct["password"] == "" {
		t.Errorf("output %q: %v", out.String(), err)
	}
	if err := runCtx(t.Context(), &out, &errb, append(base, "account", "create")...); err == nil {
		t.Error("missing --ers-user accepted")
	}

	// Approval fails (wrong ERS password): credentials must still be printed.
	t.Setenv("PXGRID_ERS_PASSWORD", "wrong")
	var out2, errb2 syncBuffer
	base[len(base)-1] = "orphan"
	err = runCtx(t.Context(), &out2, &errb2, append(base, "account", "create",
		"--ers-user", fakeise.AdminUser, "--ers-port", itoa(ise.Port()))...)
	if err == nil || !strings.Contains(out2.String(), `"nodeName": "orphan"`) || !strings.Contains(errb2.String(), "approve it in the ISE UI") {
		t.Errorf("partial failure: err=%v\nstdout=%s\nstderr=%s", err, out2.String(), errb2.String())
	}
}

// startSubscribe runs subscribe in the background and returns its stdout
// and a function that cancels it and returns its error.
func startSubscribe(t *testing.T, ise *fakeise.Server, args ...string) (*syncBuffer, *syncBuffer, func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var out, errb syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- runCtx(ctx, &out, &errb, append(globalArgs(t, ise), append([]string{"subscribe"}, args...)...)...)
	}()
	stop := func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("subscribe did not exit after cancel")
			return nil
		}
	}
	t.Cleanup(func() { cancel() })
	return &out, &errb, stop
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

const sessionDest = "/topic/com.cisco.ise.session"

func TestSubscribe(t *testing.T) {
	ise := fakeise.New(t)
	out, _, stop := startSubscribe(t, ise, "--service", "com.cisco.ise.session", "--topic", "sessionTopic",
		"--filter", "callingStationId == '00:11:22:33:44:55'")
	hdrs := ise.SubscriptionHeaders(t, sessionDest, 1)[0]
	found := false
	for _, h := range hdrs {
		found = found || (h.Key == "filter" && h.Value == "callingStationId == '00:11:22:33:44:55'")
	}
	if !found {
		t.Errorf("filter header missing: %v", hdrs)
	}
	ise.Publish(sessionDest, []byte(`{"sessions":[{"b":1,"a":2}]}`))
	waitFor(t, func() bool { return strings.Contains(out.String(), `"a": 2`) }, "event output")
	if err := stop(); err != nil {
		t.Errorf("subscribe returned %v after cancel, want nil", err)
	}
}

func TestSubscribeBadTopic(t *testing.T) {
	ise := fakeise.New(t)
	r := run(t, ise, "subscribe", "--service", "com.cisco.ise.session", "--topic", "nope")
	if r.err == nil || !strings.Contains(r.err.Error(), "sessionTopic") {
		t.Errorf("err = %v, want available topics listed", r.err)
	}
	r = run(t, ise, "subscribe", "--service", "com.cisco.ise.config.anc", "--topic", "statusTopic", "--dedup")
	if r.err == nil || !strings.Contains(r.err.Error(), "--dedup") {
		t.Errorf("dedup on wrong topic: %v", r.err)
	}
	r = run(t, ise, "subscribe", "--service", "s", "--topic", "t", "--filter", "x[")
	if r.err == nil || !strings.Contains(r.err.Error(), "JMESPath") {
		t.Errorf("bad filter: %v", r.err)
	}
}

func TestSubscribeBrokerDropReconnects(t *testing.T) {
	ise := fakeise.New(t)
	out, errb, stop := startSubscribe(t, ise, "--service", "com.cisco.ise.session", "--topic", "sessionTopic")
	ise.SubscriptionHeaders(t, sessionDest, 1)
	ise.DropConnections()
	// Publish until the resubscribed command prints an event.
	waitFor(t, func() bool {
		ise.Publish(sessionDest, []byte(`{"sessions":[{"after":"drop"}]}`))
		return strings.Contains(out.String(), `"after": "drop"`)
	}, "event after reconnect")
	if !strings.Contains(errb.String(), "events published while disconnected were lost") {
		t.Errorf("no reconnect warning:\n%s", errb.String())
	}
	if err := stop(); err != nil {
		t.Errorf("subscribe returned %v after cancel, want nil", err)
	}
}

func TestSubscribeAllDedup(t *testing.T) {
	ise := fakeise.New(t)
	// A second broker node at the same URL.
	ise.AddService("com.cisco.ise.pubsub", "~ise-pubsub-ise-2", map[string]string{"wsUrl": "{wsbase}/pxgrid/ise/pubsub"})
	out, errb, stop := startSubscribe(t, ise, "--service", "com.cisco.ise.session", "--topic", "sessionTopic",
		"--all", "--dedup", "--activation-retry", "1ms")
	// Broker 2's secret is not accepted by the fake; one subscriber survives.
	ise.SubscriptionHeaders(t, sessionDest, 1)
	msg := []byte(`{"sessions":[{"callingStationId":"AA","timestamp":"T","x":1}]}`)
	ise.Publish(sessionDest, msg)
	ise.Publish(sessionDest, msg)
	ise.Publish(sessionDest, []byte(`{"sessions":[{"callingStationId":"AA","timestamp":"T","x":2}]}`))
	waitFor(t, func() bool { return strings.Contains(out.String(), `"x": 2`) }, "second distinct event")
	if n := strings.Count(out.String(), `"x": 1`); n != 1 {
		t.Errorf("duplicate printed %d times:\n%s", n, out.String())
	}
	waitFor(t, func() bool { return strings.Contains(errb.String(), "duplicate session event") }, "duplicate log")
	// Broker 2 failed to connect, so even an interrupted run must report failure.
	waitFor(t, func() bool { return strings.Contains(errb.String(), "subscription ended") }, "broker 2 failure")
	if err := stop(); err == nil || !strings.Contains(err.Error(), "ise-pubsub-ise-2") {
		t.Errorf("partial broker failure hidden: err = %v", err)
	}
}

func TestSubscribeConnectOnly(t *testing.T) {
	ise := fakeise.New(t)
	_, errb, stop := startSubscribe(t, ise, "--service", "com.cisco.ise.session", "--topic", "sessionTopic", "--connect-only")
	waitFor(t, func() bool { return strings.Contains(errb.String(), "connected") }, "connect log")
	if err := stop(); err != nil {
		t.Error(err)
	}
}

func TestPublish(t *testing.T) {
	ise := fakeise.New(t)
	out := mustRun(t, ise, "publish", "--service", "com.example.custom", "--topic", "customTopic",
		"--count", "3", "--interval", "5ms")
	sent := ise.Sent()
	if len(sent) != 3 {
		t.Fatalf("broker got %d SENDs, want 3", len(sent))
	}
	if d, _ := sent[0].Get("destination"); d != "/topic/com.example.custom" {
		t.Errorf("destination = %q", d)
	}
	if strings.Count(out, `"count"`) != 3 {
		t.Errorf("stdout:\n%s", out)
	}
	if regs := ise.Registrations(); len(regs) != 0 {
		t.Errorf("service not unregistered: %v", regs)
	}
}

func TestDeduperEviction(t *testing.T) {
	now := time.Unix(0, 0)
	d := newDeduper(time.Minute)
	d.now = func() time.Time { return now }
	if d.observe("k") != 1 || d.observe("k") != 2 {
		t.Fatal("counting broken")
	}
	now = now.Add(2 * time.Minute)
	if n := d.observe("k"); n != 1 {
		t.Errorf("after window, count = %d, want 1 (evicted)", n)
	}
	if len(d.seen) != 1 {
		t.Errorf("seen size = %d", len(d.seen))
	}
}
