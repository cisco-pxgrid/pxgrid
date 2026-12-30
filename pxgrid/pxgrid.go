package pxgrid

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/einarnn/pxgrid-util-go/stomp"
	"github.com/coder/websocket"
)

type ServiceLookupRequest struct {
	Name string `json:"name"`
}

type ServiceLookupResponse struct {
	Services []Service `json:"services"`
}

type Service struct {
	Name       string            `json:"name"`
	NodeName   string            `json:"nodeName"`
	Properties map[string]string `json:"properties"`
}

type accessSecretRequest struct {
	PeerNodeName string `json:"peerNodeName"`
}

type accessSecretResponse struct {
	Secret string `json:"secret"`
}

type ServiceControlAuth struct {
	node      string
	secret    string
	tlsConfig *tls.Config
}

type ServiceControl struct {
	address string
	auth    *ServiceControlAuth
	client  *http.Client
}

type ApiControl struct {
	address      string
	node         string
	peerNode     string
	accessSecret string
	tlsConfig    *tls.Config
	client       *http.Client
}

type Endpoint struct {
	apiControl *ApiControl
	Ws         *websocket.Conn
	Ticker     *time.Ticker
}

type EndpointData struct {
	Content []byte
	Err     error
}

// Create a new service control auth object
func NewServiceControlAuth(node string, config *tls.Config, opts ...func(*ServiceControlAuth)) *ServiceControlAuth {
	retval := &ServiceControlAuth{
		node:      node,
		secret:    "none",
		tlsConfig: config.Clone(),
	}
	for _, o := range opts {
		o(retval)
	}
	return retval
}

func WithSecret(secret string) func(*ServiceControlAuth) {
	return func(sca *ServiceControlAuth) {
		sca.secret = secret
	}
}

// Create a service control object to do service discovery with
func NewServiceControl(address string, auth *ServiceControlAuth) *ServiceControl {
	return &ServiceControl{
		address: address,
		auth:    auth,
		client: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: auth.tlsConfig,
			},
		},
	}
}

func (sc *ServiceControl) LookupService(serviceName string) (services []Service, err error) {
	url := "https://" + sc.address + ":8910/pxgrid/control/ServiceLookup"
	request := ServiceLookupRequest{serviceName}
	response := &ServiceLookupResponse{}
	err = sc.sendRestRequest(url, request, response)
	if err != nil {
		return
	}
	services = response.Services
	return

}

// Given a service control object, create an API control object for a given
// peer node
func (sc *ServiceControl) NewApiControlForPeerNode(peerNode string) (*ApiControl, error) {
	url := "https://" + sc.address + ":8910/pxgrid/control/AccessSecret"
	request := accessSecretRequest{peerNode}
	response := &accessSecretResponse{}
	err := sc.sendRestRequest(url, request, response)
	if err != nil {
		return nil, err
	}
	retval := &ApiControl{
		address:      sc.address,
		node:         sc.auth.node,
		peerNode:     peerNode,
		accessSecret: response.Secret,
		tlsConfig:    sc.auth.tlsConfig,
		client: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: sc.auth.tlsConfig,
			},
		},
	}
	return retval, nil
}

// Send a simple REST request and decode reply inline to the response
func (sc *ServiceControl) sendRestRequest(url string, request interface{}, response interface{}) error {

	// log some entry info
	log.Println("pxgrid.sendRestRequest")
	log.Printf("  URL     : %v", url)
	log.Printf("  Address : %v", sc.address)
	log.Printf("  Auth    : %v", sc.auth)

	requestBytes, err := json.Marshal(request)
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", url, bytes.NewReader(requestBytes))
	if err != nil {
		return err
	}
	req.Header.Add("Content-Type", "application/json")
	req.Header.Add("Accept", "application/json")
	req.SetBasicAuth(sc.auth.node, sc.auth.secret)
	resp, err := sc.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	responseBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	err = json.Unmarshal(responseBytes, response)
	if err != nil {
		return err
	}
	return nil
}

// Send a simple REST request and decode reply inline to the response
func (ac *ApiControl) RestRequest(url string, request interface{}, response interface{}) error {

	// log some entry info
	log.Println("pxgrid.ApiRestRequest")
	log.Printf("  URL     : %v", url)
	log.Printf("  Address : %v", ac.address)
	log.Printf("  Auth    : %v", ac.peerNode)
	log.Printf("  Secret  : %v", ac.accessSecret)

	requestBytes, err := json.Marshal(request)
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", url, bytes.NewReader(requestBytes))
	if err != nil {
		return err
	}
	req.Header.Add("Content-Type", "application/json")
	req.Header.Add("Accept", "application/json")
	req.SetBasicAuth(ac.node, ac.accessSecret)
	resp, err := ac.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	responseBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	err = json.Unmarshal(responseBytes, response)
	if err != nil {
		return err
	}
	return nil
}

func (ac *ApiControl) NewEndpoint() (ep *Endpoint, err error) {
	return &Endpoint{
		apiControl: ac,
	}, nil
}

// Connect a web socket. Takes the pxGrid control object, the web socket URL
// to connect to and the access secret. Also registers a "pong" handler.
func (e *Endpoint) connectWs(wsUrl string /*peerNode string, accessSecret string*/) {

	log.Printf("ws url        = %s", wsUrl)
	log.Printf("node          = %s", e.apiControl.node)
	log.Printf("access secret = %s", e.apiControl.accessSecret)

	// create http header with node name and access secret
	authorization := e.apiControl.node + ":" + e.apiControl.accessSecret
	encoded_authorization := "Basic " + base64.StdEncoding.EncodeToString([]byte(authorization))

	dialOptions := &websocket.DialOptions{
		HTTPHeader: http.Header{
			http.CanonicalHeaderKey("Authorization"): {encoded_authorization},
		},
		HTTPClient: &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: e.apiControl.tlsConfig,
			},
		},
		Subprotocols: []string{"echo"},
	}
	ctx := context.Background()
	ws, _, err := websocket.Dial(ctx, wsUrl, dialOptions)
	if err != nil {
		log.Fatalf("connectWs: %v", err)
	}
	e.Ws = ws
	log.Printf("opened websocket to %s", wsUrl)
}

func (e *Endpoint) connectStomp() {
	log.Printf("stomp connect to broker %s", e.apiControl.peerNode)
	s_connect := stomp.New()
	s_connect.Command = "CONNECT"
	s_connect.Headers["accept-version"] = "1.2"
	s_connect.Headers["host"] = e.apiControl.peerNode
	var out_connect bytes.Buffer
	s_connect.Write(&out_connect)
	wsErrConnect := e.Ws.Write(
		context.Background(),
		websocket.MessageBinary,
		out_connect.Bytes())
	if wsErrConnect != nil {
		log.Fatalln(wsErrConnect)
	}
	log.Println("stomp connect done!")
}

func (e *Endpoint) SubscribeTopic(wsUrl string, topic string) {
	log.Printf("subscribing to %s on %s", topic, wsUrl)
	e.connectWs(wsUrl)
	e.connectStomp()
	s_subscribe := stomp.New()
	s_subscribe.Command = "SUBSCRIBE"
	s_subscribe.Headers["destination"] = topic
	s_subscribe.Headers["id"] = "0"
	var out_subscribe bytes.Buffer
	s_subscribe.Write(&out_subscribe)
	wsErrSubscribe := e.Ws.Write(
		context.Background(),
		websocket.MessageBinary,
		out_subscribe.Bytes())
	if wsErrSubscribe != nil {
		log.Fatalln(wsErrSubscribe)
	}
	log.Println("subscribe done!")
}

func (e *Endpoint) Disconnect() {
	log.Println("closing websocket")
	disc := stomp.New()
	disc.Command = "DISCONNECT"
	var outDisc bytes.Buffer
	disc.Write(&outDisc)
	wsErrDisconnect := e.Ws.Write(
		context.Background(),
		websocket.MessageBinary,
		outDisc.Bytes())
	if wsErrDisconnect != nil {
		log.Fatalln(wsErrDisconnect)
	}
	e.Ws.Close(websocket.StatusGoingAway, "normal close")
}
