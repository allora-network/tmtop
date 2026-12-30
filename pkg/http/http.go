package http

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/rs/zerolog"
)

const (
	// DefaultTimeout bounds HTTP requests so hung or wedged RPC endpoints
	// cannot stall refresh loops for minutes.
	DefaultTimeout = 10 * time.Second

	maxErrorBodyBytes   = 512
	maxErrorDrainBytes  = 4096
	defaultMaxIdleConns = 100
	defaultMaxIdleHost  = 16
	defaultIdleTimeout  = 90 * time.Second
)

// sharedTransport is reused across all Client instances so TCP/TLS
// connections stay pooled and HTTP keep-alive works across requests.
var sharedTransport = newSharedTransport()

var defaultHTTPClient = &http.Client{
	Timeout:   DefaultTimeout,
	Transport: sharedTransport,
}

func newSharedTransport() *http.Transport {
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		t := base.Clone()
		t.MaxIdleConns = defaultMaxIdleConns
		t.MaxIdleConnsPerHost = defaultMaxIdleHost
		t.IdleConnTimeout = defaultIdleTimeout
		return t
	}
	return &http.Transport{
		MaxIdleConns:        defaultMaxIdleConns,
		MaxIdleConnsPerHost: defaultMaxIdleHost,
		IdleConnTimeout:     defaultIdleTimeout,
	}
}

// HTTPStatusError is returned when an HTTP response has a non-2xx status code.
type HTTPStatusError struct {
	StatusCode int
	Status     string
	URL        string
	Body       string
}

func (e *HTTPStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("HTTP %s from %s: %s", e.Status, e.URL, e.Body)
	}
	return fmt.Sprintf("HTTP %s from %s", e.Status, e.URL)
}

type Client struct {
	Logger     zerolog.Logger
	Host       string
	httpClient *http.Client
}

func NewClient(logger zerolog.Logger, invoker, host string) *Client {
	return NewClientWithTimeout(logger, invoker, host, DefaultTimeout)
}

func NewClientWithTimeout(logger zerolog.Logger, invoker, host string, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Client{
		Logger: logger.With().
			Str("component", "http").
			Str("invoker", invoker).
			Logger(),
		Host: host,
		httpClient: &http.Client{
			Timeout:   timeout,
			Transport: sharedTransport,
		},
	}
}

func (c *Client) join(host, rest string) (string, error) {
	base, err := url.Parse(host)
	if err != nil {
		return "", fmt.Errorf("parsing base URL %q: %w", host, err)
	}
	ref, err := url.Parse(rest)
	if err != nil {
		return "", fmt.Errorf("parsing relative URL %q: %w", rest, err)
	}

	base.Path = path.Join(base.Path, ref.Path)
	// Preserve query and fragment from the relative URL — without
	// this, /abci_query?path=...&data=... loses its payload and
	// /validators?page=N silently falls back to page 1.
	base.RawQuery = ref.RawQuery
	base.Fragment = ref.Fragment
	return base.String(), nil
}

func (c *Client) GetInternal(relativeURL string) (io.ReadCloser, error) {
	client := c.httpClient
	if client == nil {
		client = defaultHTTPClient
	}

	start := time.Now()

	fullURL, err := c.join(c.Host, relativeURL)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodGet, fullURL, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", "tmtop")

	c.Logger.Debug().Str("url", fullURL).Msg("Doing a query...")

	res, err := client.Do(req)
	if err != nil {
		c.Logger.Warn().Str("url", fullURL).Err(err).Msg("Query failed")
		return nil, err
	}

	if res.StatusCode < http.StatusOK || res.StatusCode >= http.StatusMultipleChoices {
		snippetBytes, _ := io.ReadAll(io.LimitReader(res.Body, maxErrorBodyBytes))
		// Drain a small tail so net/http can reuse the TCP connection on short error bodies.
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxErrorDrainBytes))
		_ = res.Body.Close()

		statusErr := &HTTPStatusError{
			StatusCode: res.StatusCode,
			Status:     res.Status,
			URL:        fullURL,
			Body:       strings.TrimSpace(string(snippetBytes)),
		}
		c.Logger.Warn().
			Str("url", fullURL).
			Int("status", res.StatusCode).
			Dur("duration", time.Since(start)).
			Msg("Query returned non-2xx status")
		return nil, statusErr
	}

	c.Logger.Debug().Str("url", fullURL).Dur("duration", time.Since(start)).Msg("Query is finished")

	return res.Body, nil
}

func (c *Client) Get(relativeURL string, target any) error {
	fullURL, _ := c.join(c.Host, relativeURL)

	body, err := c.GetInternal(relativeURL)
	if err != nil {
		return fmt.Errorf("GET %s: %w", fullURL, err)
	}
	defer func() {
		// Drain any trailing bytes (e.g. newline after JSON) so net/http can
		// return the connection to the keep-alive pool.
		_, _ = io.Copy(io.Discard, io.LimitReader(body, maxErrorDrainBytes))
		_ = body.Close()
	}()

	if err := json.NewDecoder(body).Decode(target); err != nil {
		return fmt.Errorf("decoding JSON from %s: %w", fullURL, err)
	}
	return nil
}

func (c *Client) GetPlain(relativeURL string) ([]byte, error) {
	fullURL, _ := c.join(c.Host, relativeURL)

	body, err := c.GetInternal(relativeURL)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", fullURL, err)
	}

	bytes, err := io.ReadAll(body)
	if err != nil {
		_ = body.Close()
		return nil, fmt.Errorf("reading body from %s: %w", fullURL, err)
	}

	if err := body.Close(); err != nil {
		return nil, fmt.Errorf("closing body from %s: %w", fullURL, err)
	}

	return bytes, nil
}
