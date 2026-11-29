package wanip

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/go-retryablehttp"
	"github.com/pkg/errors"
)

// Client represents an active wanip object
type Client struct {
	ctx           context.Context
	ifname        string
	userAgent     string
	maxRetries    int
	ipv4Providers []provider
	ipv6Providers []provider
}

// Option provides a variadic option for configuring the client.
type Option func(b *Client)

// WithInterfaceName sets interface name.
func WithInterfaceName(ifname string) Option {
	return func(b *Client) {
		b.ifname = ifname
	}
}

// WithContext sets request context.
func WithContext(ctx context.Context) Option {
	return func(b *Client) {
		b.ctx = ctx
	}
}

// WithUserAgent sets user agent.
func WithUserAgent(userAgent string) Option {
	return func(b *Client) {
		b.userAgent = userAgent
	}
}

// WithMaxRetries sets max retries.
func WithMaxRetries(maxRetries int) Option {
	return func(b *Client) {
		b.maxRetries = maxRetries
	}
}

// WithIPv4Providers sets custom IPv4 lookup providers.
func WithIPv4Providers(urls []string) Option {
	return func(b *Client) {
		b.ipv4Providers = plainTextProviders(urls)
	}
}

// WithIPv6Providers sets custom IPv6 lookup providers.
func WithIPv6Providers(urls []string) Option {
	return func(b *Client) {
		b.ipv6Providers = plainTextProviders(urls)
	}
}

// New initializes a new wanip client
func New(opts ...Option) *Client {
	c := &Client{
		ctx: context.Background(),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// IPv4 returns your IPv4 address and any failures from earlier providers.
// A non-nil error does not imply that the returned IP is nil.
func (c *Client) IPv4() (net.IP, error) {
	providers := c.ipv4Providers
	if len(providers) == 0 {
		providers = defaultIPv4Providers
	}
	return c.lookup(providers, false)
}

// IPv6 returns your IPv6 address and any failures from earlier providers.
// A non-nil error does not imply that the returned IP is nil.
func (c *Client) IPv6() (net.IP, error) {
	providers := c.ipv6Providers
	if len(providers) == 0 {
		providers = defaultIPv6Providers
	}
	return c.lookup(providers, true)
}

func (c *Client) lookup(providers []provider, wantIPv6 bool) (net.IP, error) {
	httpc, err := c.httpClient(wantIPv6)
	if err != nil {
		return nil, err
	}

	failures := make([]ProviderFailure, 0, len(providers))
	for _, p := range providers {
		ip, err := c.getIP(httpc, p)
		if err != nil {
			failures = append(failures, ProviderFailure{
				URL: p.URL,
				Err: err,
			})
			continue
		}
		if ip != nil && ((wantIPv6 && ip.To16() != nil && ip.To4() == nil) || (!wantIPv6 && ip.To4() != nil)) {
			if len(failures) > 0 {
				return ip, &ProviderError{Failures: failures}
			}
			return ip, nil
		}
		failures = append(failures, ProviderFailure{
			URL: p.URL,
			Err: errors.Errorf("invalid IP address: %s", ip.String()),
		})
	}
	return nil, &ProviderError{Failures: failures}
}

func (c *Client) getIP(httpc *http.Client, p provider) (net.IP, error) {
	req, err := http.NewRequestWithContext(c.ctx, "GET", p.URL, nil)
	if err != nil {
		return nil, errors.Wrap(err, "request failed")
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	res, err := httpc.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, errors.Wrap(err, "request failed")
	}

	if res.StatusCode != http.StatusOK {
		return nil, errors.Errorf("received invalid status code %d from %s: %s", res.StatusCode, p.URL, strings.TrimSpace(string(body)))
	}

	ip := p.Parse(body)
	if ip == nil {
		return nil, errors.Errorf("failed to parse IP address from %s", p.URL)
	}
	return ip, nil
}

func (c *Client) httpClient(wantIPv6 bool) (*http.Client, error) {
	rc := retryablehttp.NewClient()
	rc.RetryMax = c.maxRetries
	rc.Logger = nil
	t, err := c.transport(rc.HTTPClient.Transport, wantIPv6)
	if err != nil {
		return nil, err
	}
	rc.HTTPClient.Transport = t
	// Bound the entire provider request, including retries and reading the body.
	httpc := rc.StandardClient()
	httpc.Timeout = 30 * time.Second
	return httpc, nil
}

func (c *Client) transport(base http.RoundTripper, wantIPv6 bool) (*http.Transport, error) {
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	if c.ifname != "" {
		ifadrr, err := interfaceAddress(c.ifname, wantIPv6)
		if err != nil {
			return nil, err
		}
		dialer.LocalAddr = &net.TCPAddr{IP: ifadrr}
	}

	network := "tcp4"
	if wantIPv6 {
		network = "tcp6"
	}

	baseTransport, ok := base.(*http.Transport)
	if !ok || baseTransport == nil {
		baseTransport = http.DefaultTransport.(*http.Transport)
	}

	t := baseTransport.Clone()
	t.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, addr)
	}
	return t, nil
}

func interfaceAddress(interfaceName string, wantIPv6 bool) (net.IP, error) {
	addrs, err := interfaceAddresses(interfaceName)
	if err != nil {
		return nil, err
	}
	if ip := selectInterfaceAddress(addrs, wantIPv6); ip != nil {
		return ip, nil
	}
	return nil, errors.Wrapf(errNoSuitableAddress, "%s", interfaceName)
}

func selectInterfaceAddress(addrs []net.Addr, wantIPv6 bool) net.IP {
	for _, addr := range addrs {
		ipnet, ok := addr.(*net.IPNet)
		if !ok || ipnet.IP.IsLoopback() {
			continue
		}
		if wantIPv6 {
			if ipnet.IP.To4() == nil && ipnet.IP.IsGlobalUnicast() {
				return ipnet.IP
			}
			continue
		}
		if ipnet.IP.To4() != nil {
			return ipnet.IP
		}
	}
	return nil
}

func interfaceAddresses(interfaceName string) ([]net.Addr, error) {
	if interfaceName == "any" {
		return net.InterfaceAddrs()
	}
	ief, err := net.InterfaceByName(interfaceName)
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get interface: %s", interfaceName)
	}
	addrs, err := ief.Addrs()
	if err != nil {
		return nil, errors.Wrapf(err, "failed to get interface addresses for: %s", interfaceName)
	}
	return addrs, nil
}
