package fetcher

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	butils "github.com/brynbellomy/go-utils"
	cnstypes "github.com/cometbft/cometbft/consensus/types"
	cmtjson "github.com/cometbft/cometbft/libs/json"
	rpctypes "github.com/cometbft/cometbft/rpc/core/types"
	jsonrpctypes "github.com/cometbft/cometbft/rpc/jsonrpc/types"
	ctypes "github.com/cometbft/cometbft/types"
	"github.com/gorilla/websocket"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func startMockCometWS(t *testing.T, emit func(subID jsonrpctypes.JSONRPCIntID, query string) []ctypes.TMEventData) *httptest.Server {
	t.Helper()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		for {
			var req struct {
				ID     int `json:"id"`
				Method string `json:"method"`
				Params struct {
					Query string `json:"query"`
				} `json:"params"`
			}
			if err := conn.ReadJSON(&req); err != nil {
				return
			}

			// Ack subscription
			ack := jsonrpctypes.RPCResponse{
				JSONRPC: "2.0",
				ID:      jsonrpctypes.JSONRPCIntID(req.ID),
				Result:  json.RawMessage(`{}`),
			}
			if err := conn.WriteJSON(ack); err != nil {
				return
			}

			for _, ev := range emit(jsonrpctypes.JSONRPCIntID(req.ID), req.Params.Query) {
				resBytes, err := cmtjson.Marshal(rpctypes.ResultEvent{
					Query: req.Params.Query,
					Data:  ev,
				})
				if err != nil {
					return
				}
				resp := jsonrpctypes.RPCResponse{
					JSONRPC: "2.0",
					ID:      jsonrpctypes.JSONRPCIntID(req.ID),
					Result:  resBytes,
				}
				if err := conn.WriteJSON(resp); err != nil {
					return
				}
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestBuildWebsocketURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"http://localhost:26657", "ws://localhost:26657/websocket"},
		{"http://localhost:26657/", "ws://localhost:26657/websocket"},
		{"https://rpc.example.com", "wss://rpc.example.com/websocket"},
		{"https://rpc.example.com/websocket", "wss://rpc.example.com/websocket"},
		{"wss://rpc.example.com/websocket", "wss://rpc.example.com/websocket"},
	}
	for _, tc := range cases {
		got, err := buildWebsocketURL(tc.in)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
	}
}

func TestWebsocketPoolFansInFromMultipleRPCs(t *testing.T) {
	srvA := startMockCometWS(t, func(_ jsonrpctypes.JSONRPCIntID, _ string) []ctypes.TMEventData {
		return []ctypes.TMEventData{
			ctypes.EventDataRoundState{Height: 100, Round: 0, Step: cnstypes.RoundStepPropose.String()},
		}
	})
	srvB := startMockCometWS(t, func(_ jsonrpctypes.JSONRPCIntID, _ string) []ctypes.TMEventData {
		return []ctypes.TMEventData{
			ctypes.EventDataRoundState{Height: 101, Round: 0, Step: cnstypes.RoundStepPrevote.String()},
		}
	})

	pool := NewWebsocketPool([]string{srvA.URL, srvB.URL, srvA.URL}, zerolog.Nop())
	require.Equal(t, 2, pool.Len(), "duplicate URLs must be deduplicated")
	defer pool.Close()

	mb := butils.NewMailbox[ctypes.TMEventData](32)
	pool.Subscribe(mb, "NewRoundStep")

	seen := map[int64]bool{}
	deadline := time.After(3 * time.Second)
	for len(seen) < 2 {
		select {
		case <-mb.Notify():
			for _, ev := range mb.RetrieveAll() {
				if rs, ok := ev.(ctypes.EventDataRoundState); ok {
					seen[rs.Height] = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for events from both RPCs; saw heights=%v", seen)
		}
	}

	require.True(t, seen[100])
	require.True(t, seen[101])
}

func TestWebsocketPoolDoesNotBlockOnDownRPCAndClosesCleanly(t *testing.T) {
	// Closed server guarantees an immediate dial error.
	deadSrv := httptest.NewServer(http.NotFoundHandler())
	deadURL := deadSrv.URL
	deadSrv.Close()

	liveSrv := startMockCometWS(t, func(_ jsonrpctypes.JSONRPCIntID, _ string) []ctypes.TMEventData {
		return []ctypes.TMEventData{
			ctypes.EventDataRoundState{Height: 200, Round: 0, Step: cnstypes.RoundStepCommit.String()},
		}
	})

	start := time.Now()
	pool := NewWebsocketPool([]string{deadURL, liveSrv.URL}, zerolog.Nop())
	require.Less(t, time.Since(start), 500*time.Millisecond, "pool creation must be non-blocking")

	mb := butils.NewMailbox[ctypes.TMEventData](16)
	pool.Subscribe(mb, "NewRoundStep")

	gotLive := false
	deadline := time.After(3 * time.Second)
	for !gotLive {
		select {
		case <-mb.Notify():
			for _, ev := range mb.RetrieveAll() {
				if rs, ok := ev.(ctypes.EventDataRoundState); ok && rs.Height == 200 {
					gotLive = true
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for live RPC event while dead RPC was in pool")
		}
	}

	closeDone := make(chan struct{})
	go func() {
		pool.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("pool.Close() did not return promptly")
	}
}
