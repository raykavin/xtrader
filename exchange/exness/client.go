package exness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// DefaultAllowedDomains are the domains an Access Point may be under, besides
// the one of the Gateway: no authenticated header goes to another host.
var DefaultAllowedDomains = []string{"exness.com", "exness-api.com"}

// pathDiscovery is the resource of the discovery, on the Gateway.
const pathDiscovery = "/v1/trading/access-point"

var accountIDRegexp = regexp.MustCompile(`^[1-9][0-9]{0,19}$`)

// maxBody bounds the body of an answer read.
const maxBody = 16 << 20

// ErrInvalidConfig is a configuration of the client refused.
var ErrInvalidConfig = errors.New("exness: invalid configuration")

// Options configures a Client of one trading account.
type Options struct {
	// Gateway is the base URL of the discovery: one of the DNS Hostnames of
	// the API Management of Exness, https://<host>, no path.
	Gateway string
	// AccountID is the number of the trading account, a decimal UInt64.
	AccountID string
	Signer    *Signer
	// HTTP is the client of the requests, nil for one of 15 s; its redirects
	// are always refused, no signed header forwarded.
	HTTP *http.Client
	// UserAgent identifies the application, outside the signature.
	UserAgent string
	// Now is the clock of the timestamps, nil for time.Now.
	Now func() time.Time
	// AllowedDomains are the domains an Access Point may be under besides the
	// one of the Gateway, nil for DefaultAllowedDomains.
	AllowedDomains []string
	// InsecureLoopback allows http and ws on loopback hosts: tests only.
	InsecureLoopback bool
	// ReadRetries is the retries of a read after a transient failure, with a
	// backoff; never of a refusal of the credentials or of a rate limit.
	ReadRetries int
	// Backoff is the wait before the retry n (from 1), nil for 300 ms × n.
	Backoff func(n int) time.Duration
}

// Client calls the Trader API for one trading account: the Access Point of
// the account discovered on the Gateway once, then kept, invalidated only
// after a failure to reach it (at most once a minute).
type Client struct {
	opts    Options
	gateway *url.URL
	http    *http.Client
	limiter *limiter

	mu             sync.Mutex
	accessPoint    *url.URL
	discoveredAt   time.Time
	invalidatedAt  time.Time
	discoveryError error
}

// New returns the client of the account of opts.
func New(opts Options) (*Client, error) {
	if opts.Signer == nil {
		return nil, fmt.Errorf("%w: no signer", ErrInvalidConfig)
	}
	if !accountIDRegexp.MatchString(opts.AccountID) {
		return nil, fmt.Errorf("%w: the account %q isn't a positive decimal number", ErrInvalidConfig, opts.AccountID)
	}
	gateway, err := parseBase(opts.Gateway, opts.InsecureLoopback)
	if err != nil {
		return nil, fmt.Errorf("%w: the Gateway: %v", ErrInvalidConfig, err)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.AllowedDomains == nil {
		opts.AllowedDomains = DefaultAllowedDomains
	}
	if opts.Backoff == nil {
		opts.Backoff = func(n int) time.Duration { return time.Duration(n) * 300 * time.Millisecond }
	}
	if opts.UserAgent == "" {
		opts.UserAgent = "xtrader"
	}
	base := opts.HTTP
	if base == nil {
		base = &http.Client{Timeout: 15 * time.Second}
	}
	client := *base // its redirects refused, the one given untouched
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{opts: opts, gateway: gateway, http: &client, limiter: newLimiter(opts.Now)}, nil
}

// AccountID returns the number of the trading account.
func (c *Client) AccountID() string { return c.opts.AccountID }

// parseBase checks a base URL: HTTPS (or HTTP on a loopback host, insecure),
// a host, no credentials, path, query or fragment.
func parseBase(text string, insecureLoopback bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(text))
	if err != nil {
		return nil, err
	}
	switch {
	case u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" ||
		u.Opaque != "":
		return nil, fmt.Errorf("%q: expected https://<host>, without credentials, path, query or fragment", text)
	case u.Scheme == "https":
	case u.Scheme == "http" && insecureLoopback && isLoopback(u.Hostname()):
	default:
		return nil, fmt.Errorf("%q: only HTTPS", text)
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// allowedHost tells whether an Access Point may be host: the one of the
// Gateway, or under its domain or an allowed one.
func (c *Client) allowedHost(u *url.URL) bool {
	host := strings.ToLower(u.Hostname())
	gateway := strings.ToLower(c.gateway.Hostname())
	if host == gateway || (c.opts.InsecureLoopback && isLoopback(host)) {
		return true
	}
	domains := append([]string{registrable(gateway)}, c.opts.AllowedDomains...)
	for _, domain := range domains {
		domain = strings.ToLower(strings.TrimPrefix(domain, "."))
		if domain != "" && (host == domain || strings.HasSuffix(host, "."+domain)) {
			return true
		}
	}
	return false
}

// registrable returns the last two labels of host, "" for an IP or a single
// label.
func registrable(host string) string {
	if net.ParseIP(host) != nil {
		return ""
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return ""
	}
	return strings.Join(labels[len(labels)-2:], ".")
}

// Discovery is the answer of the discovery of the Access Point.
type Discovery struct {
	AccessPoint string `json:"access_point"`
	AccountID   string `json:"account_id"`
}

// Discover asks the Gateway the Access Point of the account, without the
// cache: checked as a base URL of an allowed host, for the same account.
func (c *Client) Discover(ctx context.Context) (*url.URL, error) {
	var answer Discovery
	path := pathDiscovery + "?account_id=" + c.opts.AccountID
	if err := c.request(ctx, c.gateway, "GET", pathDiscovery, path, nil, "", &answer); err != nil {
		return nil, err
	}
	if answer.AccountID != "" && answer.AccountID != c.opts.AccountID {
		return nil, fmt.Errorf("exness: the discovery answered the account %q, asked %q", answer.AccountID,
			c.opts.AccountID)
	}
	point, err := parseBase(answer.AccessPoint, c.opts.InsecureLoopback)
	if err != nil {
		return nil, fmt.Errorf("exness: the Access Point discovered: %w", err)
	}
	if !c.allowedHost(point) {
		return nil, fmt.Errorf("exness: the Access Point discovered %q is outside the domains allowed", point.Host)
	}
	return point, nil
}

// AccessPoint returns the Access Point of the account, discovered once and
// kept.
func (c *Client) AccessPoint(ctx context.Context) (*url.URL, error) {
	c.mu.Lock()
	if c.accessPoint != nil {
		point := c.accessPoint
		c.mu.Unlock()
		return point, nil
	}
	c.mu.Unlock()
	point, err := c.Discover(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.discoveryError = err
		return nil, err
	}
	if c.accessPoint == nil {
		c.accessPoint, c.discoveredAt, c.discoveryError = point, c.opts.Now(), nil
	}
	return c.accessPoint, nil
}

// invalidate forgets the Access Point after a failure to reach it, at most
// once a minute: the next request discovers it again.
func (c *Client) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.opts.Now()
	if c.accessPoint == nil || now.Sub(c.invalidatedAt) < time.Minute {
		return
	}
	c.accessPoint, c.invalidatedAt = nil, now
}

// Get reads the resource pathWithQuery of the Access Point into out; template
// names its operation for the rate limits, eg: /v1/trading/accounts/{account_id}/snapshot.
func (c *Client) Get(ctx context.Context, template, pathWithQuery string, out any) error {
	return c.call(ctx, "GET", template, pathWithQuery, nil, "", out)
}

// Mutate sends a mutating request (POST, PATCH, DELETE) with the idempotency
// key idempotencyKey, its body marshaled, never retried here: the caller
// decides, with the same key, after reconciling.
func (c *Client) Mutate(ctx context.Context, method, template, pathWithQuery string, body any,
	idempotencyKey string, out any) error {
	if method == "GET" {
		return fmt.Errorf("exness: Mutate with GET")
	}
	return c.call(ctx, method, template, pathWithQuery, body, idempotencyKey, out)
}

func (c *Client) call(ctx context.Context, method, template, pathWithQuery string, body any, idempotencyKey string,
	out any) error {
	for attempt := 0; ; attempt++ {
		point, err := c.AccessPoint(ctx)
		if err != nil {
			return err
		}
		err = c.request(ctx, point, method, template, pathWithQuery, body, idempotencyKey, out)
		if err == nil {
			return nil
		}
		var netErr net.Error
		var opErr *net.OpError
		if errors.As(err, &opErr) || (errors.As(err, &netErr) && !netErr.Timeout()) {
			c.invalidate() // the host not reached: maybe moved
		}
		apiErr, isAPI := AsAPIError(err)
		retry := method == "GET" && attempt < c.opts.ReadRetries &&
			((isAPI && apiErr.Transient()) || (!isAPI && ctx.Err() == nil && isTransport(err)))
		if !retry {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.opts.Backoff(attempt + 1)):
		}
	}
}

// isTransport tells a failure to reach the host or to read its answer.
func isTransport(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) || errors.Is(err, io.ErrUnexpectedEOF)
}

// request sends one signed request to base: the body marshaled once, its
// exact bytes hashed and sent.
func (c *Client) request(ctx context.Context, base *url.URL, method, template, pathWithQuery string, body any,
	idempotencyKey string, out any) error {
	operation := method + " " + template
	var payload []byte
	if body != nil {
		var buffer bytes.Buffer
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(body); err != nil {
			return fmt.Errorf("exness: %s: the body: %w", operation, err)
		}
		payload = bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))
	}
	if err := c.limiter.wait(ctx, method, template); err != nil {
		return err
	}
	headers, err := c.opts.Signer.Sign(method, pathWithQuery, payload, idempotencyKey, c.opts.Now().UnixMilli())
	if err != nil {
		return err
	}
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, base.String()+pathWithQuery, reader)
	if err != nil {
		return fmt.Errorf("exness: %s: %w", operation, err)
	}
	if req.URL.RequestURI() != pathWithQuery {
		return fmt.Errorf("exness: %s: the path %q would not be sent as signed", operation, pathWithQuery)
	}
	for name, value := range headers {
		req.Header[name] = []string{value} // the EXN-* names as written
	}
	req.Header.Set("User-Agent", c.opts.UserAgent)
	req.Header.Set("Accept", "application/json")
	if method != "GET" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("exness: %s: %w", operation, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("exness: %s: the answer: %w", operation, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return parseError(operation, resp.StatusCode, resp.Header.Get("Content-Type"), data)
	}
	if out == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("exness: %s: the answer: %w", operation, err)
	}
	return nil
}
