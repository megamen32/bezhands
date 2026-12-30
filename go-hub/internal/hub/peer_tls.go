package hub

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
)

// meshPeer is one enrolled member of the control network. ServerName is checked
// against its TLS certificate even when the URL holds a private address.
type meshPeer struct {
	ID         string `json:"id"`
	ServerName string `json:"server_name"`
	HubURL     string `json:"hub_url,omitempty"`
	// InternalHubURL is the private listener for mutually authenticated
	// Hub-to-Hub traffic. HubURL is the public client origin.
	InternalHubURL string `json:"internal_hub_url,omitempty"`
	NodeKeyHash    string `json:"node_key_sha256,omitempty"`
}

type peerConfig struct {
	NodeID      string     `json:"node_id"`
	TLSCertFile string     `json:"tls_cert_file,omitempty"`
	TLSKeyFile  string     `json:"tls_key_file,omitempty"`
	TLSCAFile   string     `json:"tls_ca_file,omitempty"`
	Peers       []meshPeer `json:"peers,omitempty"`
}

// peerTLS provides mutually authenticated HTTPS for direct LAN Hub
// traffic without relying on the public edge or the primary machine.
type peerTLS struct {
	address     string
	certificate tls.Certificate
	roots       *x509.CertPool
	peers       map[string]meshPeer
}

func preparePeerTLS(c peerConfig) (*peerTLS, error) {
	var local meshPeer
	for _, p := range c.Peers {
		if p.ID == c.NodeID {
			local = p
			break
		}
	}
	u, err := url.Parse(local.InternalHubURL)
	if err != nil {
		return nil, errors.New("invalid local private route")
	}
	hasHTTPS := false
	for _, peer := range c.Peers {
		if strings.HasPrefix(peer.InternalHubURL, "https://") {
			hasHTTPS = true
		}
	}
	if !hasHTTPS {
		return nil, nil
	}
	if u.Scheme != "https" {
		return nil, errors.New("all peers must use private HTTPS")
	}
	if c.TLSCAFile == "" {
		return nil, errors.New("private peer HTTPS requires an explicit CA")
	}
	cert, err := tls.LoadX509KeyPair(c.TLSCertFile, c.TLSKeyFile)
	if err != nil {
		return nil, fmt.Errorf("load private peer HTTPS identity: %w", err)
	}
	ca, err := os.ReadFile(c.TLSCAFile)
	if err != nil {
		return nil, fmt.Errorf("read private peer HTTPS CA: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("private peer HTTPS CA contains no certificates")
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return nil, errors.New("invalid private peer HTTPS certificate")
	}
	if err := leaf.VerifyHostname(local.ServerName); err != nil {
		return nil, errors.New("private peer HTTPS certificate does not match enrolled local identity")
	}
	intermediates := x509.NewCertPool()
	for _, der := range cert.Certificate[1:] {
		intermediate, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, errors.New("invalid private peer HTTPS certificate chain")
		}
		intermediates.AddCert(intermediate)
	}
	for _, usage := range []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth} {
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{usage}}); err != nil {
			return nil, errors.New("private peer HTTPS identity must be trusted for client and server authentication")
		}
	}
	p := &peerTLS{address: u.Host, certificate: cert, roots: roots, peers: make(map[string]meshPeer, len(c.Peers))}
	seenNames := make(map[string]bool, len(c.Peers))
	for _, peer := range c.Peers {
		target, parseErr := url.Parse(peer.InternalHubURL)
		if parseErr != nil || target.Scheme != "https" || target.Host == "" || strings.TrimSpace(peer.ServerName) == "" {
			return nil, errors.New("all peers must have HTTPS private routes and enrolled TLS names")
		}
		name := strings.ToLower(strings.TrimSpace(peer.ServerName))
		if seenNames[name] {
			return nil, errors.New("peer TLS names must be unique")
		}
		seenNames[name] = true
		p.peers[peer.ID] = peer
	}
	return p, nil
}

func (p *peerTLS) listen() (net.Listener, error) {
	listener, err := net.Listen("tcp", p.address)
	if err != nil {
		return nil, err
	}
	return tls.NewListener(listener, &tls.Config{
		MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{p.certificate},
		ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: p.roots,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return errors.New("missing peer client certificate")
			}
			for _, peer := range p.peers {
				if state.PeerCertificates[0].VerifyHostname(peer.ServerName) == nil {
					return nil
				}
			}
			return errors.New("peer client certificate is not an enrolled peer")
		},
	}), nil
}

func (p *peerTLS) transport(peerID string) (*http.Transport, error) {
	peer, ok := p.peers[peerID]
	if !ok {
		return nil, errors.New("HTTPS peer is not enrolled")
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: p.roots, ServerName: peer.ServerName, Certificates: []tls.Certificate{p.certificate}}
	return t, nil
}
