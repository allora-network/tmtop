package http

import (
	"errors"
	"net"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func TestClientReusesTCPConnection(t *testing.T) {
	var newConns atomic.Int32

	srv := httptest.NewUnstartedServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}` + "\n"))
	}))
	srv.Config.ConnState = func(_ net.Conn, state stdhttp.ConnState) {
		if state == stdhttp.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	client := NewClient(zerolog.Nop(), "test", srv.URL)

	for range 5 {
		body, err := client.GetPlain("/plain")
		require.NoError(t, err)
		require.Contains(t, string(body), `"ok":true`)
	}

	for range 5 {
		var dst map[string]bool
		err := client.Get("/json", &dst)
		require.NoError(t, err)
		require.True(t, dst["ok"])
	}

	// A second Client instance targeting the same host should reuse the
	// shared transport's pooled keep-alive connection as well.
	client2 := NewClient(zerolog.Nop(), "test2", srv.URL)
	_, err := client2.GetPlain("/plain")
	require.NoError(t, err)

	require.Equal(t, int32(1), newConns.Load(), "expected all sequential requests to reuse a single keep-alive TCP connection")
}

func TestClientNon2xxStatusErrors(t *testing.T) {
	oversizedBody := strings.Repeat("x", maxErrorBodyBytes*3)

	tests := []struct {
		name           string
		statusCode     int
		body           string
		expectBodyLen  int
		expectContains string
	}{
		{
			name:           "500 HTML error",
			statusCode:     stdhttp.StatusInternalServerError,
			body:           "<html><body>Internal Server Error</body></html>",
			expectContains: "Internal Server Error",
		},
		{
			name:       "502 empty body",
			statusCode: stdhttp.StatusBadGateway,
			body:       "",
		},
		{
			name:          "504 oversized body truncated",
			statusCode:    stdhttp.StatusGatewayTimeout,
			body:          oversizedBody,
			expectBodyLen: maxErrorBodyBytes,
		},
		{
			name:           "404 not found",
			statusCode:     stdhttp.StatusNotFound,
			body:           "route not found",
			expectContains: "route not found",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			client := NewClient(zerolog.Nop(), "test", srv.URL)

			_, err := client.GetPlain("/consensus_state")
			require.Error(t, err)

			var statusErr *HTTPStatusError
			require.ErrorAs(t, err, &statusErr)
			require.Equal(t, tc.statusCode, statusErr.StatusCode)
			if tc.expectContains != "" {
				require.Contains(t, statusErr.Body, tc.expectContains)
				require.Contains(t, err.Error(), tc.expectContains)
			}
			if tc.expectBodyLen > 0 {
				require.Len(t, statusErr.Body, tc.expectBodyLen)
			}

			var decoded map[string]any
			err = client.Get("/consensus_state", &decoded)
			require.Error(t, err)
			require.ErrorAs(t, err, &statusErr)
			require.Equal(t, tc.statusCode, statusErr.StatusCode)
		})
	}
}

func TestClientTimeout(t *testing.T) {
	require.Equal(t, 10*time.Second, DefaultTimeout)

	release := make(chan struct{})
	srv := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	client := NewClientWithTimeout(zerolog.Nop(), "test", srv.URL, 60*time.Millisecond)

	start := time.Now()
	_, err := client.GetPlain("/slow")
	elapsed := time.Since(start)

	require.Error(t, err)
	require.Less(t, elapsed, time.Second, "request should abort promptly on client timeout")

	var netErr net.Error
	require.True(t, errors.As(err, &netErr) && netErr.Timeout(), "expected timeout error, got: %v", err)
}

func TestClientPreservesQueryParameters(t *testing.T) {
	var seenQuery string
	srv := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		seenQuery = r.URL.RawQuery
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	client := NewClient(zerolog.Nop(), "test", srv.URL)
	_, err := client.GetPlain("/validators?page=2&per_page=100")
	require.NoError(t, err)
	require.Equal(t, "page=2&per_page=100", seenQuery)
}
