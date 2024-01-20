package pxgrid

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

type Control struct {
	address      string
	node         string
	peerNode     string
	secret       string
	accessSecret string
	jqScript     string
	client       *http.Client
}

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

func NewControl(address, node string, tlsConfig *tls.Config, options ...func(*Control)) *Control {
	transport := &http.Transport{
		TLSClientConfig: tlsConfig,
	}
	control := &Control{
		address: address,
		node:    node,
		client:  &http.Client{Transport: transport},
	}
	for _, o := range options {
		o(control)
	}
	control.getAccessSecret()
	return control
}

func WithSecret(secret string) func(*Control) {
	return func(c *Control) {
		c.secret = secret
	}
}

func WithJQScript(jqscript string) func(*Control) {
	return func(c *Control) {
		c.jqScript = jqscript
	}
}

func (control *Control) GetTLSConfig() (*tls.Config, error) {
	return &tls.Config{InsecureSkipVerify: true}, nil
}

func (control *Control) SetPeerNode(newPeerNode string) {
	if newPeerNode != control.peerNode {
		control.peerNode = newPeerNode
		control.getAccessSecret()
	}
}

func (control *Control) GetPeerNode() string {
	return control.peerNode
}

func (control *Control) GetNode() string {
	return control.node
}

func (control *Control) ServiceLookup(serviceName string) (services []Service, err error) {
	url := "https://" + control.address + ":8910/pxgrid/control/ServiceLookup"
	request := ServiceLookupRequest{serviceName}
	response := &ServiceLookupResponse{}
	err = control.SendSmallRequest(control.secret, url, request, response)
	if err != nil {
		return
	}
	services = response.Services
	return
}

func (control *Control) GetAccessSecret() string {
	return control.accessSecret
}

func (control *Control) getAccessSecret() error {
	url := "https://" + control.address + ":8910/pxgrid/control/AccessSecret"
	request := accessSecretRequest{control.peerNode}
	response := &accessSecretResponse{}
	err := control.SendSmallRequest(control.secret, url, request, response)
	if err != nil {
		return err
	}
	control.accessSecret = response.Secret
	return nil
}

func (control *Control) GetHttpClient() *http.Client {
	return control.client
}

// Send a pxGrid request that we expect to give a small response that can be
// immediately deserialized and returned
func (control *Control) SendSmallRequest(secret, url string, request interface{}, response interface{}) error {

	// log some entry info
	// log.Println("pxgrid.SendSmallRequest")
	// log.Printf("  URL      : %v", url)
	// log.Printf("  Node     : %v", control.Node)
	// log.Printf("  Password : %v", control.Secret)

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
	req.SetBasicAuth(control.node, secret)
	resp, err := control.client.Do(req)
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

// This function sends the request in the same way as SendSmallRequest, but
// doesn't deserialize it. Instead it returns http.Response object and allows
// the client to deserialize it.
func (control *Control) SendLargeRequest(secret, url string, request interface{}) (*http.Response, error) {

	// log some entry info
	// log.Println("pxgrid.SendLargeRequest")
	// log.Printf("  Node   : %v", control.Node)
	// log.Printf("  Secret : %v", control.Secret)
	// log.Printf("  URL    : %v", url)

	requestBytes, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest("POST", url, bytes.NewReader(requestBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Add("Content-Type", "application/json")
	req.Header.Add("Accept", "application/json")
	req.SetBasicAuth(control.node, secret)
	resp, err := control.client.Do(req)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// Lookup a pxGrid topic in the scope of a service
func (c *Control) LookupTopic(service, topic string) (string, error) {
	var topicFQN string
	services, err := c.ServiceLookup(service)
	if err != nil {
		return "", fmt.Errorf("service %s not found: %v", service, err)
	}

	for _, srv := range services {
		var ok bool
		topicFQN, ok = srv.Properties[topic]
		if ok {
			break
		}
	}
	if topicFQN == "" {
		return "", fmt.Errorf("topic %s not found under service %s", topic, service)
	}
	return topicFQN, nil
}
