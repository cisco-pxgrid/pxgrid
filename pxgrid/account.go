package pxgrid

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// DefaultERSPort is the port used for ISE ERS API calls.
const DefaultERSPort = 443

// CreateAccountRequest describes a new password-authenticated pxGrid node
// to create and approve using ISE admin (ERS) credentials.
type CreateAccountRequest struct {
	Host        string // ISE PAN hostname or IP
	Port        int    // pxGrid port; defaults to DefaultPort
	ERSPort     int    // ERS port; defaults to DefaultERSPort
	NodeName    string
	Description string
	// AdminUser and AdminPassword are ISE credentials with ERS admin rights.
	AdminUser     string
	AdminPassword string
	TLSConfig     *tls.Config
	Timeout       time.Duration // defaults to DefaultTimeout
	Logger        *slog.Logger
}

// Account is a newly created pxGrid node.
type Account struct {
	NodeName string `json:"nodeName"`
	Password string `json:"password"`
	Hostname string `json:"hostname"`
}

// CreateAccount runs AccountCreate, AccountActivate with the returned
// credentials, then approves the node through ERS.
//
// If the node was created but a later step fails, CreateAccount returns the
// Account together with the error: ISE has no way to retrieve the generated
// password again, so the caller must keep it (and can approve the node in
// the ISE UI).
func CreateAccount(ctx context.Context, r CreateAccountRequest) (*Account, error) {
	if r.Host == "" || r.NodeName == "" || r.AdminUser == "" {
		return nil, errors.New("pxgrid: host, node name and admin user are required")
	}
	if r.Port == 0 {
		r.Port = DefaultPort
	}
	if r.ERSPort == 0 {
		r.ERSPort = DefaultERSPort
	}
	if r.Timeout == 0 {
		r.Timeout = DefaultTimeout
	}
	log := r.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	hc := newHTTPClient(r.TLSConfig, r.Timeout)
	base := "https://" + net.JoinHostPort(r.Host, strconv.Itoa(r.Port)) + "/pxgrid/control/"

	var created struct {
		NodeName string `json:"nodeName"`
		UserName string `json:"userName"`
		Password string `json:"password"`
	}
	if err := doJSON(ctx, hc, log, http.MethodPost, base+"AccountCreate", "", "", nil,
		map[string]string{"nodeName": r.NodeName}, &created); err != nil {
		return nil, fmt.Errorf("account create: %w", err)
	}
	user := created.UserName
	if user == "" {
		user = created.NodeName
	}

	var activated AccountActivateResponse
	acct := &Account{NodeName: created.NodeName, Password: created.Password, Hostname: r.Host}
	if err := doJSON(ctx, hc, log, http.MethodPost, base+"AccountActivate", user, created.Password, nil,
		map[string]string{"description": r.Description}, &activated); err != nil {
		return acct, fmt.Errorf("account activate: %w", err)
	}
	log.DebugContext(ctx, "account activated", "node", created.NodeName, "state", activated.AccountState)

	approve := "https://" + net.JoinHostPort(r.Host, strconv.Itoa(r.ERSPort)) +
		"/ers/config/pxgridNode/name/" + url.PathEscape(created.NodeName) + "/approve"
	hdr := http.Header{"Ers-Media-Type": {"pxgrid.pxgridnode.1.0"}}
	if err := doJSON(ctx, hc, log, http.MethodPut, approve, r.AdminUser, r.AdminPassword, hdr,
		map[string]string{}, nil); err != nil {
		return acct, fmt.Errorf("account approve (ERS port %d): %w", r.ERSPort, err)
	}
	return acct, nil
}
