// Package fakeise is an in-process fake of the ISE pxGrid 2.0 control
// plane, service REST APIs, ERS node approval and the STOMP pubsub broker.
// It is for tests only, and models the behaviour this module relies on,
// not all of ISE.
package fakeise

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/cisco-pxgrid/pxgrid/stomp"
)

// Default credentials of the pre-provisioned client node and ERS admin.
const (
	NodeName      = "test-client"
	NodePassword  = "test-password"
	AdminUser     = "admin"
	AdminPassword = "admin-password"
	PubSubNode    = "~ise-pubsub-ise-1"
	ServiceNode   = "ise-mnt-1"
)

// Request is a recorded REST call to a service API.
type Request struct {
	Path string
	User string
	Body string
}

type response struct {
	status int
	body   string
}

type subscription struct {
	conn    *websocket.Conn
	id      string
	headers []stomp.Header
}

// Server is a running fake ISE.
type Server struct {
	*httptest.Server

	// DiscoveredHost is the host placed into discovered URLs. Defaults to
	// the server's IP; set to something unresolvable to test overrides.
	DiscoveredHost string

	mu            sync.Mutex
	nodes         map[string]string // node -> password
	pending       int               // AccountActivate calls left that return PENDING
	descriptions  []string
	services      map[string][]service
	secrets       map[string]string // secret -> peer node
	responses     map[string]response
	requests      []Request
	registrations map[string]string // id -> service name
	approved      []string
	subs          map[string][]subscription // destination -> subscribers
	sent          []*stomp.Frame
	conns         map[*websocket.Conn]string // -> broker node
	connects      map[string]int             // broker node -> accepted connections
	down          map[string]bool            // broker nodes refusing connections
	secretGen     int
	errorOnSub    string
	nextID        int
}

type service struct {
	node  string
	props map[string]string
}

// New starts a fake ISE pre-loaded with the standard ISE services and the
// default client node, and stops it when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{
		nodes:         map[string]string{NodeName: NodePassword},
		services:      map[string][]service{},
		secrets:       map[string]string{},
		responses:     map[string]response{},
		registrations: map[string]string{},
		subs:          map[string][]subscription{},
		conns:         map[*websocket.Conn]string{},
		connects:      map[string]int{},
		down:          map[string]bool{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /pxgrid/control/{op}", s.control)
	mux.HandleFunc("POST /pxgrid/rest/{path...}", s.rest)
	mux.HandleFunc("PUT /ers/config/pxgridNode/name/{name}/approve", s.ersApprove)
	mux.HandleFunc("GET /pxgrid/ise/pubsub", s.pubsub)
	mux.HandleFunc("GET /pxgrid/ise/pubsub/{node}", s.pubsub)
	s.Server = httptest.NewTLSServer(mux)
	t.Cleanup(s.Close)

	for _, name := range []string{
		"com.cisco.ise.session", "com.cisco.ise.config.anc", "com.cisco.ise.config.trustsec",
		"com.cisco.ise.config.profiler", "com.cisco.ise.sxp", "com.cisco.ise.system",
		"com.cisco.ise.endpoint", "com.cisco.ise.radius", "com.cisco.ise.trustsec",
		"com.cisco.ise.mdm", "com.cisco.ise.config.deployment.node", "com.cisco.endpoint.asset",
	} {
		s.AddService(name, ServiceNode, map[string]string{
			"restBaseUrl":     "{base}/pxgrid/rest/" + name,
			"wsPubsubService": "com.cisco.ise.pubsub",
		})
	}
	s.services["com.cisco.ise.session"][0].props["sessionTopic"] = "/topic/com.cisco.ise.session"
	s.services["com.cisco.ise.session"][0].props["groupTopic"] = "/topic/com.cisco.ise.session.group"
	s.services["com.cisco.ise.config.anc"][0].props["statusTopic"] = "/topic/com.cisco.ise.config.anc.status"
	s.AddService("com.cisco.ise.pubsub", PubSubNode, map[string]string{"wsUrl": "{wsbase}/pxgrid/ise/pubsub"})
	return s
}

// Close shuts the server down, including websocket connections.
func (s *Server) Close() {
	s.DropConnections()
	s.Server.Close()
}

// Host returns the server's IP address.
func (s *Server) Host() string {
	h, _, _ := net.SplitHostPort(s.Listener.Addr().String())
	return h
}

// Port returns the server's TCP port.
func (s *Server) Port() int {
	_, p, _ := net.SplitHostPort(s.Listener.Addr().String())
	n, _ := strconv.Atoi(p)
	return n
}

// TLSConfig returns a client TLS config that trusts the server.
func (s *Server) TLSConfig() *tls.Config {
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	return &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

// CAFile writes the server certificate as PEM into a temp file.
func (s *Server) CAFile(t testing.TB) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ise-ca.pem")
	data := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// SetPending makes the next n AccountActivate calls return PENDING.
func (s *Server) SetPending(n int) { s.mu.Lock(); s.pending = n; s.mu.Unlock() }

// Descriptions returns the descriptions sent with AccountActivate.
func (s *Server) Descriptions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.descriptions...)
}

// AddService registers a service instance. In property values, {base} and
// {wsbase} expand to the https:// and wss:// base URLs.
func (s *Server) AddService(name, node string, props map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.services[name] = append(s.services[name], service{node: node, props: props})
}

// SetResponse sets the reply for a REST path such as
// "com.cisco.ise.session/getSessions".
func (s *Server) SetResponse(path string, status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.responses[path] = response{status, body}
}

// Requests returns the recorded REST requests.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Approved returns node names approved via ERS.
func (s *Server) Approved() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.approved...)
}

// Registrations returns currently registered custom service names by id.
func (s *Server) Registrations() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.registrations)
}

// Sent returns STOMP SEND frames received by the broker.
func (s *Server) Sent() []*stomp.Frame {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*stomp.Frame(nil), s.sent...)
}

// ErrorOnSubscribe makes the broker answer SUBSCRIBE with an ERROR frame.
func (s *Server) ErrorOnSubscribe(msg string) { s.mu.Lock(); s.errorOnSub = msg; s.mu.Unlock() }

// SubscriptionHeaders waits until destination has at least n subscribers
// and returns their SUBSCRIBE headers.
func (s *Server) SubscriptionHeaders(t testing.TB, destination string, n int) [][]stomp.Header {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s.mu.Lock()
		subs := s.subs[destination]
		if len(subs) >= n {
			var out [][]stomp.Header
			for _, sub := range subs {
				out = append(out, sub.headers)
			}
			s.mu.Unlock()
			return out
		}
		s.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d subscribers on %s", n, destination)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Publish delivers body to every subscriber of destination.
func (s *Server) Publish(destination string, body []byte) {
	s.mu.Lock()
	subs := append([]subscription(nil), s.subs[destination]...)
	s.nextID++
	id := strconv.Itoa(s.nextID)
	s.mu.Unlock()
	for _, sub := range subs {
		f := stomp.New(stomp.CmdMessage, "destination", destination, "subscription", sub.id,
			"message-id", id, "content-length", strconv.Itoa(len(body)))
		f.Body = body
		_ = sub.conn.Write(context.Background(), websocket.MessageBinary, f.Marshal())
	}
}

// AddBroker adds another pubsub broker node with its own URL. Unlike
// AddService with the default broker's URL, it accepts its own node's
// access secret.
func (s *Server) AddBroker(node string) {
	s.AddService("com.cisco.ise.pubsub", node, map[string]string{
		"wsUrl": "{wsbase}/pxgrid/ise/pubsub/" + strings.TrimPrefix(node, "~"),
	})
}

// SetBrokerDown makes a broker node refuse new connections (503) and drops
// its current ones, or brings it back.
func (s *Server) SetBrokerDown(node string, down bool) {
	s.mu.Lock()
	s.down[node] = down
	s.mu.Unlock()
	if down {
		s.drop(node)
	}
}

// Connects returns how many websocket connections a broker node accepted.
func (s *Server) Connects(node string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connects[node]
}

// RotateSecrets forgets every issued access secret, as an ISE restart
// would; clients must fetch new ones.
func (s *Server) RotateSecrets() {
	s.mu.Lock()
	s.secrets = map[string]string{}
	s.secretGen++
	s.mu.Unlock()
}

// DropConnections closes every broker websocket from the server side.
func (s *Server) DropConnections() { s.drop("") }

// drop closes the websockets of one broker node, or of all if node is "".
func (s *Server) drop(node string) {
	s.mu.Lock()
	conns := make([]*websocket.Conn, 0, len(s.conns))
	for c, n := range s.conns {
		if node == "" || n == node {
			conns = append(conns, c)
		}
	}
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.CloseNow()
	}
}

func (s *Server) expand(v string) string {
	host := s.DiscoveredHost
	if host == "" {
		host = s.Host()
	}
	hp := net.JoinHostPort(host, strconv.Itoa(s.Port()))
	v = strings.ReplaceAll(v, "{base}", "https://"+hp)
	return strings.ReplaceAll(v, "{wsbase}", "wss://"+hp)
}

// verbatimHeaders reads a frame's headers without unescaping them, which is
// how ISE's broker treats SUBSCRIBE headers.
func verbatimHeaders(data []byte) []stomp.Header {
	lines := strings.Split(string(data), "\n")
	var out []stomp.Header
	for _, l := range lines[1:] {
		l = strings.TrimSuffix(l, "\r")
		if l == "" {
			break
		}
		k, v, _ := strings.Cut(l, ":")
		out = append(out, stomp.Header{Key: k, Value: v})
	}
	return out
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) nodeAuth(r *http.Request) (string, bool) {
	u, p, ok := r.BasicAuth()
	if !ok {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return u, s.nodes[u] == p
}

func (s *Server) control(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	str := func(k string) string { v, _ := body[k].(string); return v }
	op := r.PathValue("op")

	if op == "AccountCreate" {
		node := str("nodeName")
		s.mu.Lock()
		_, exists := s.nodes[node]
		if !exists {
			s.nodes[node] = "pw-" + node
		}
		s.mu.Unlock()
		if exists || node == "" {
			http.Error(w, "conflict", http.StatusConflict)
			return
		}
		writeJSON(w, map[string]string{"nodeName": node, "userName": node, "password": "pw-" + node})
		return
	}

	if _, ok := s.nodeAuth(r); !ok {
		// ISE answers with a Tomcat HTML error page.
		w.Header().Set("Content-Type", "text/html;charset=utf-8")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, "<!doctype html><html><body><h1>HTTP Status 401 – Unauthorized</h1></body></html>")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch op {
	case "AccountActivate":
		s.descriptions = append(s.descriptions, str("description"))
		state := "ENABLED"
		if s.pending > 0 {
			s.pending--
			state = "PENDING"
		}
		writeJSON(w, map[string]string{"accountState": state, "version": "2.0"})
	case "ServiceLookup":
		out := []map[string]any{}
		for _, svc := range s.services[str("name")] {
			props := map[string]string{}
			for k, v := range svc.props {
				props[k] = s.expand(v)
			}
			out = append(out, map[string]any{"name": str("name"), "nodeName": svc.node, "properties": props})
		}
		writeJSON(w, map[string]any{"services": out})
	case "AccessSecret":
		peer := str("peerNodeName")
		secret := "secret-" + strings.TrimPrefix(peer, "~")
		if s.secretGen > 0 {
			secret += "-" + strconv.Itoa(s.secretGen)
		}
		s.secrets[secret] = peer
		writeJSON(w, map[string]string{"secret": secret})
	case "ServiceRegister":
		s.nextID++
		id := "reg-" + strconv.Itoa(s.nextID)
		name := str("name")
		s.registrations[id] = name
		props := map[string]string{}
		if p, ok := body["properties"].(map[string]any); ok {
			for k, v := range p {
				props[k], _ = v.(string)
			}
		}
		u, _, _ := r.BasicAuth()
		s.services[name] = append(s.services[name], service{node: u, props: props})
		writeJSON(w, map[string]any{"id": id, "reregisterTimeMillis": 300000})
	case "ServiceReregister":
		if _, ok := s.registrations[str("id")]; !ok {
			http.Error(w, "unknown id", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "ServiceUnregister":
		name, ok := s.registrations[str("id")]
		if !ok {
			http.Error(w, "unknown id", http.StatusNotFound)
			return
		}
		delete(s.registrations, str("id"))
		delete(s.services, name)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func (s *Server) rest(w http.ResponseWriter, r *http.Request) {
	u, p, ok := r.BasicAuth()
	s.mu.Lock()
	_, known := s.secrets[p]
	s.mu.Unlock()
	if !ok || !known {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, _ := io.ReadAll(r.Body)
	path := r.PathValue("path")
	s.mu.Lock()
	s.requests = append(s.requests, Request{Path: path, User: u, Body: string(body)})
	resp, ok := s.responses[path]
	s.mu.Unlock()
	if !ok {
		resp = response{http.StatusOK, "{}"}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.status)
	_, _ = io.WriteString(w, resp.body)
}

func (s *Server) ersApprove(w http.ResponseWriter, r *http.Request) {
	u, p, ok := r.BasicAuth()
	if !ok || u != AdminUser || p != AdminPassword {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Header.Get("ERS-Media-Type") == "" {
		http.Error(w, "missing ERS-Media-Type", http.StatusUnsupportedMediaType)
		return
	}
	s.mu.Lock()
	s.approved = append(s.approved, r.PathValue("name"))
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) pubsub(w http.ResponseWriter, r *http.Request) {
	node := PubSubNode
	if n := r.PathValue("node"); n != "" {
		node = "~" + n
	}
	_, p, ok := r.BasicAuth()
	s.mu.Lock()
	peer, known := s.secrets[p]
	down := s.down[node]
	s.mu.Unlock()
	if down {
		http.Error(w, "broker down", http.StatusServiceUnavailable)
		return
	}
	if !ok || !known || peer != node {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(-1)
	s.mu.Lock()
	s.conns[c] = node
	s.connects[node]++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.conns, c)
		for d, subs := range s.subs {
			kept := subs[:0]
			for _, sub := range subs {
				if sub.conn != c {
					kept = append(kept, sub)
				}
			}
			s.subs[d] = kept
		}
		s.mu.Unlock()
		_ = c.CloseNow()
	}()

	ctx := r.Context()
	send := func(f *stomp.Frame) { _ = c.Write(ctx, websocket.MessageBinary, f.Marshal()) }
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		f, err := stomp.Unmarshal(data)
		if err != nil {
			send(stomp.New(stomp.CmdError, "message", "bad frame"))
			return
		}
		switch f.Command {
		case stomp.CmdConnect:
			send(stomp.New(stomp.CmdConnected, "version", "1.2"))
		case stomp.CmdSubscribe:
			s.mu.Lock()
			msg := s.errorOnSub
			if msg == "" {
				dest, _ := f.Get("destination")
				id, _ := f.Get("id")
				// Like ISE, keep header values verbatim (no STOMP 1.2 unescaping).
				s.subs[dest] = append(s.subs[dest], subscription{conn: c, id: id, headers: verbatimHeaders(data)})
			}
			s.mu.Unlock()
			if msg != "" {
				send(stomp.New(stomp.CmdError, "message", msg))
				return
			}
		case stomp.CmdSend:
			s.mu.Lock()
			s.sent = append(s.sent, f)
			s.mu.Unlock()
			dest, _ := f.Get("destination")
			s.Publish(dest, f.Body)
		case stomp.CmdDisconnect:
			if rc, ok := f.Get("receipt"); ok {
				send(stomp.New(stomp.CmdReceipt, "receipt-id", rc))
			}
		}
	}
}
