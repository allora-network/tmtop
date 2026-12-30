package fetcher

import (
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	butils "github.com/brynbellomy/go-utils"
	cmtjson "github.com/cometbft/cometbft/libs/json"
	rpctypes "github.com/cometbft/cometbft/rpc/core/types"
	jsonrpctypes "github.com/cometbft/cometbft/rpc/jsonrpc/types"
	ctypes "github.com/cometbft/cometbft/types"
	"github.com/gorilla/websocket"
	"github.com/rs/zerolog"
)

const (
	wsReconnectBaseDelay = 500 * time.Millisecond
	wsReconnectMaxDelay  = 30 * time.Second
	wsJitterFrac         = 0.2
)

// CometRPCWebsocket maintains a single websocket connection to a
// CometBFT node, redialing on failure with jittered exponential backoff
// and resubscribing automatically.
//
// Startup is non-blocking: the initial dial happens inside the
// connectionManager goroutine so a slow or unreachable endpoint never
// stalls caller startup (critical when fanning in across multiple RPCs).
//
// Concurrency model:
//   - muConn guards the conn pointer (swapped in resetConnection, closed in
//     Close / terminateConnection).
//   - muWrite serializes WriteJSON calls (gorilla/websocket forbids concurrent
//     writers on a single Conn).
//   - Only connectionManager reads from conn.
type CometRPCWebsocket struct {
	url    string
	logger zerolog.Logger

	muConn  sync.Mutex
	conn    *websocket.Conn
	muWrite sync.Mutex

	subIDNonce atomic.Int64
	subs       *butils.SyncMap[int, sub]

	chStop    chan struct{}
	closeOnce sync.Once
	wgDone    *sync.WaitGroup
}

type sub struct {
	id     int
	events []string
	mb     *butils.Mailbox[ctypes.TMEventData]
}

func buildWebsocketURL(rpcURL string) (string, error) {
	u, err := url.Parse(rpcURL)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	}
	raw := strings.TrimRight(u.String(), "/")
	if !strings.HasSuffix(raw, "/websocket") {
		raw += "/websocket"
	}
	return raw, nil
}

func NewCometRPCWebsocket(rpcURL string, logger zerolog.Logger) *CometRPCWebsocket {
	cometLogger := logger.With().
		Str("component", "comet_rpc_websocket").
		Str("rpc_url", rpcURL).
		Logger()

	wsURL, err := buildWebsocketURL(rpcURL)
	if err != nil {
		cometLogger.Fatal().Err(err).Msg("bad url")
	}

	ws := &CometRPCWebsocket{
		url:    wsURL,
		logger: cometLogger,
		subs:   butils.NewSyncMap[int, sub](),
		chStop: make(chan struct{}),
		wgDone: &sync.WaitGroup{},
	}

	ws.wgDone.Add(1)
	go ws.connectionManager()

	return ws
}

// URL returns the normalized websocket URL this client connects to.
func (ws *CometRPCWebsocket) URL() string {
	return ws.url
}

func (ws *CometRPCWebsocket) Close() {
	ws.closeOnce.Do(func() {
		close(ws.chStop)
		// Close any active socket immediately so a blocked ReadJSON unblocks
		// without waiting for a network timeout.
		ws.muConn.Lock()
		conn := ws.conn
		ws.conn = nil
		ws.muConn.Unlock()
		if conn != nil {
			_ = conn.Close()
		}
	})
	ws.wgDone.Wait()
}

func (ws *CometRPCWebsocket) connectionManager() {
	defer ws.wgDone.Done()
	defer ws.terminateConnection()

	attempt := 0
	for {
		if !ws.resetConnection(&attempt) {
			return
		}

		stop, gotMessage := ws.readConnection()
		if stop {
			return
		}
		if gotMessage {
			attempt = 0
		}

		delay := wsReconnectDelay(attempt)
		attempt++
		ws.logger.Info().Dur("delay", delay).Int("attempt", attempt).Msg("websocket connection lost, reconnecting")
		select {
		case <-ws.chStop:
			return
		case <-time.After(delay):
		}
	}
}

func wsReconnectDelay(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 30 {
		attempt = 30
	}
	d := float64(wsReconnectBaseDelay) * float64(int64(1)<<uint(attempt))
	if d > float64(wsReconnectMaxDelay) {
		d = float64(wsReconnectMaxDelay)
	}
	jitter := d * wsJitterFrac * (2*rand.Float64() - 1)
	return time.Duration(d + jitter)
}

// readConnection is the single reader. Returns stop=true if shutdown was
// requested, and gotMessage=true if at least one valid frame was read.
func (ws *CometRPCWebsocket) readConnection() (stop bool, gotMessage bool) {
	defer func() {
		if perr := recover(); perr != nil {
			ws.logger.Error().Interface("panic", perr).Msg("recovered from panic in websocket reader")
			stop = false
		}
	}()

	ws.muConn.Lock()
	conn := ws.conn
	ws.muConn.Unlock()
	if conn == nil {
		return false, false
	}

	for {
		select {
		case <-ws.chStop:
			return true, gotMessage
		default:
		}

		var resp jsonrpctypes.RPCResponse
		if err := conn.ReadJSON(&resp); err != nil {
			select {
			case <-ws.chStop:
				return true, gotMessage
			default:
			}
			ws.logger.Error().Err(err).Msg("websocket read failed; will reconnect")
			return false, gotMessage
		}
		gotMessage = true

		if resp.Error != nil {
			ws.logger.Error().Err(*resp.Error).Msg("rpc received error")
			continue
		}

		if string(resp.Result) == "{}" {
			// Acknowledgment of subscription request.
			continue
		}

		var event rpctypes.ResultEvent
		if err := cmtjson.Unmarshal(resp.Result, &event); err != nil {
			ws.logger.Error().Err(err).Msg("could not unmarshal websocket msg")
			continue
		}

		intID, ok := resp.ID.(jsonrpctypes.JSONRPCIntID)
		if !ok {
			ws.logger.Error().Msgf("received response with unexpected ID type %T", resp.ID)
			continue
		}
		subID := int(intID)
		s, ok := ws.subs.Get(subID)
		if !ok {
			ws.logger.Error().Msgf("received event for unknown subscription ID %d", subID)
			continue
		}

		s.mb.Deliver(event.Data)
	}
}

// resetConnection closes any prior conn and dials until connected or chStop closes.
// Returns true once a live connection is installed and subscriptions replayed.
func (ws *CometRPCWebsocket) resetConnection(attempt *int) bool {
	ws.muConn.Lock()
	oldConn := ws.conn
	ws.conn = nil
	ws.muConn.Unlock()
	if oldConn != nil {
		if err := oldConn.Close(); err != nil {
			ws.logger.Debug().Err(err).Msg("error closing prior websocket connection")
		}
	}

	for {
		select {
		case <-ws.chStop:
			return false
		default:
		}

		dialer := *websocket.DefaultDialer
		dialer.HandshakeTimeout = 5 * time.Second
		conn, _, err := dialer.Dial(ws.url, nil)
		if err != nil {
			ws.logger.Error().Err(err).Msg("websocket dial failed")
			delay := wsReconnectDelay(*attempt)
			*attempt++
			select {
			case <-ws.chStop:
				return false
			case <-time.After(delay):
			}
			continue
		}

		// Hold muWrite while publishing conn and replaying subs so a concurrent
		// Subscribe call either runs before conn is visible (and gets replayed
		// here) or after replay completes (and sends once).
		ws.muWrite.Lock()
		ws.muConn.Lock()
		select {
		case <-ws.chStop:
			ws.muConn.Unlock()
			ws.muWrite.Unlock()
			_ = conn.Close()
			return false
		default:
			ws.conn = conn
		}
		ws.muConn.Unlock()

		ws.logger.Info().Str("remote", conn.RemoteAddr().String()).Msg("connected to comet rpc websocket")

		// Replay all live subscriptions on the new conn.
		for _, s := range ws.subs.Iter() {
			ws.logger.Debug().Msgf("resubscribing to subscription ID %d with events %v", s.id, s.events)
			ws.writeSubscribeLocked(conn, s)
		}
		ws.muWrite.Unlock()
		return true
	}
}

func (ws *CometRPCWebsocket) terminateConnection() {
	ws.muConn.Lock()
	conn := ws.conn
	ws.conn = nil
	ws.muConn.Unlock()

	if conn != nil {
		if err := conn.Close(); err != nil {
			ws.logger.Debug().Err(err).Msg("error closing websocket connection, giving up")
		} else {
			ws.logger.Info().Msg("websocket connection closed")
		}
	}
}

// Subscribe registers an event subscription and sends the SUBSCRIBE
// message on the active websocket if connected. Safe to call before
// the connection is established; resetConnection replays it once connected.
func (ws *CometRPCWebsocket) Subscribe(mb *butils.Mailbox[ctypes.TMEventData], events ...string) {
	s := sub{
		id:     int(ws.subIDNonce.Add(1)),
		events: events,
		mb:     mb,
	}

	ws.muWrite.Lock()
	defer ws.muWrite.Unlock()

	ws.subs.Set(s.id, s)

	ws.muConn.Lock()
	conn := ws.conn
	ws.muConn.Unlock()
	if conn == nil {
		return
	}

	ws.writeSubscribeLocked(conn, s)
}

func (ws *CometRPCWebsocket) writeSubscribeLocked(conn *websocket.Conn, s sub) {
	if conn == nil {
		return
	}

	subMsg := map[string]any{
		"jsonrpc": "2.0",
		"method":  "subscribe",
		"id":      s.id,
		"params": map[string]any{
			"query": "tm.event='" + strings.Join(s.events, "' OR tm.event='") + "'",
		},
	}

	ws.logger.Info().Msg("subscribing to " + strings.Join(s.events, ","))

	if err := conn.WriteJSON(subMsg); err != nil {
		ws.logger.Error().Err(err).Msg("could not write subscription message")
	}
}
