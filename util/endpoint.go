package util

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/frain-dev/convoy/config"
)

// ValidateOutboundURL validates that a user-supplied outbound URL is well formed
// and does not target loopback, private, or link-local addresses. It performs no
// network I/O, so it is safe for URLs that only accept POST (e.g. Slack webhooks)
// and cannot be pinged. It returns the normalized URL.
//
// Note: this rejects IP-literal SSRF targets at write time. DNS names that
// resolve to private IPs are caught at dispatch time by the netjail dispatcher.
func ValidateOutboundURL(s string, enforceSecure bool) (string, error) {
	if IsStringEmpty(s) {
		return "", errors.New("please provide the endpoint url")
	}

	u, err := url.Parse(s)
	if err != nil {
		return "", err
	}

	if u.Host == "" {
		return "", errors.New("endpoint url must include a valid host")
	}

	hostname := strings.ToLower(u.Hostname())
	if hostname == "localhost" || hostname == "127.0.0.1" || hostname == "::1" || hostname == "0.0.0.0" {
		return "", errors.New("endpoint url must not point to localhost or loopback addresses")
	}

	if ip := net.ParseIP(hostname); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			return "", errors.New("endpoint url must not point to private or reserved IP addresses")
		}
	}

	switch u.Scheme {
	case "http":
		if enforceSecure {
			return "", errors.New("only https endpoints allowed")
		}
	case "https":
	default:
		return "", errors.New("invalid endpoint scheme")
	}

	return u.String(), nil
}

func ValidateEndpoint(s string, enforceSecure, customCA bool) (string, error) {
	normalized, err := ValidateOutboundURL(s, enforceSecure)
	if err != nil {
		return "", err
	}

	u, err := url.Parse(normalized)
	if err != nil {
		return "", err
	}

	// Scheme, host, and IP-literal checks were done by ValidateOutboundURL. For
	// https, additionally ping to verify the TLS endpoint is reachable/valid.
	if u.Scheme == "https" {
		var tlsConfig *tls.Config
		if customCA {
			tlsConfig, err = config.GetCaCert()
			if err != nil {
				return "", fmt.Errorf("could not get tls config: %w", err)
			}
		}
		if tlsConfig == nil {
			tlsConfig = &tls.Config{
				MinVersion: tls.VersionTLS12,
			}
		}
		dialer := &net.Dialer{Timeout: 10 * time.Second, Control: requirePublicProbeAddress}
		client := &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: otelhttp.NewTransport(&http.Transport{
				DialContext:         dialer.DialContext,
				TLSClientConfig:     tlsConfig,
				TLSHandshakeTimeout: 10 * time.Second,
			}),
		}

		resp, getErr := client.Get(u.String())
		if getErr != nil {
			return "", fmt.Errorf("failed to ping tls endpoint: %v", getErr)
		}

		defer func(Body io.ReadCloser) {
			err = Body.Close()
			if err != nil {
				fmt.Println("failed to close response body")
			}
		}(resp.Body)
	}

	return u.String(), nil
}

var (
	probeCGNAT = netip.MustParsePrefix("100.64.0.0/10")
	probeNAT64 = netip.MustParsePrefix("64:ff9b::/96")
	probe6to4  = netip.MustParsePrefix("2002::/16")
)

// The probe may connect only to public addresses. Validate the resolved peer in
// the dial hook, rather than doing a separate lookup before dialing.
func requirePublicProbeAddress(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("invalid probe address: %w", err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("invalid probe IP: %w", err)
	}
	ip = ip.Unmap().WithZone("")
	switch {
	case probeNAT64.Contains(ip):
		b := ip.As16()
		ip = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	case probe6to4.Contains(ip):
		b := ip.As16()
		ip = netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]})
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || probeCGNAT.Contains(ip) {
		return errors.New("endpoint probe requires a public IP address")
	}
	return nil
}
