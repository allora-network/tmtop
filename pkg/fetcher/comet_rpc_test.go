package fetcher

import (
	"net"
	stdhttp "net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"main/pkg/config"
	tmhttp "main/pkg/http"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

const sampleConsensusStateResponse = `{
  "jsonrpc": "2.0",
  "id": -1,
  "result": {
    "round_state": {
      "height/round/step": "100/1/3",
      "start_time": "2026-01-01T00:00:00Z",
      "proposal_block_hash": "",
      "locked_block_hash": "",
      "valid_block_hash": "",
      "height_vote_set": [],
      "proposer": {
        "address": "AABBCCDDEEFF00112233445566778899AABBCCDD",
        "index": 0
      }
    }
  }
}`

func TestCometRPCClientReuseAndSwitch(t *testing.T) {
	var newConns atomic.Int32
	srv1 := httptest.NewUnstartedServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleConsensusStateResponse))
	}))
	srv1.Config.ConnState = func(_ net.Conn, state stdhttp.ConnState) {
		if state == stdhttp.StateNew {
			newConns.Add(1)
		}
	}
	srv1.Start()
	defer srv1.Close()

	srv2 := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(sampleConsensusStateResponse))
	}))
	defer srv2.Close()

	currentURL := srv1.URL
	rpc := NewCometRPC(&config.Config{BlocksBehind: 100}, func() string { return currentURL }, zerolog.Nop())

	c1, u1 := rpc.client()
	c2, u2 := rpc.client()
	require.Equal(t, srv1.URL, u1)
	require.Equal(t, srv1.URL, u2)
	require.Same(t, c1, c2, "CometRPC should reuse its cached http.Client when URL is unchanged")

	for range 4 {
		rs, err := rpc.GetConsensusState()
		require.NoError(t, err)
		require.Equal(t, int64(100), rs.Height)
		require.Equal(t, int32(1), rs.Round)
	}
	require.Equal(t, int32(1), newConns.Load(), "sequential CometRPC calls should reuse one TCP connection")

	// Switching URL should swap the cached client.
	currentURL = srv2.URL
	c3, u3 := rpc.client()
	require.Equal(t, srv2.URL, u3)
	require.NotSame(t, c1, c3, "CometRPC should build a new client when URL changes")
	require.Equal(t, srv2.URL, c3.Host)
}

func TestCometRPCSurfacesHTTPStatusError(t *testing.T) {
	srv := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		w.WriteHeader(stdhttp.StatusBadGateway)
	}))
	defer srv.Close()

	rpc := NewCometRPC(&config.Config{BlocksBehind: 100}, func() string { return srv.URL }, zerolog.Nop())
	_, err := rpc.GetConsensusState()
	require.Error(t, err)

	var statusErr *tmhttp.HTTPStatusError
	require.ErrorAs(t, err, &statusErr)
	require.Equal(t, stdhttp.StatusBadGateway, statusErr.StatusCode)
	require.NotContains(t, err.Error(), "cannot decode empty bytes")
}
