package pxgrid

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net/http"
)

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
	client       *http.Client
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

func WithSecretNew(secret string) func(*ServiceControlAuth) {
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
func (ac *ApiControl) ApiRestRequest(url string, request interface{}, response interface{}) error {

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
