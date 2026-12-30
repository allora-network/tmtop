package fetcher

import (
	"sync"

	butils "github.com/brynbellomy/go-utils"
	ctypes "github.com/cometbft/cometbft/types"
	"github.com/rs/zerolog"
)

// WebsocketPool fans out subscriptions to one or more CometRPCWebsocket
// connections and merges all incoming events into the caller's mailbox.
//
// Each socket dials and reconnects independently so a lagging or down RPC
// never stalls event delivery from healthy peers.
type WebsocketPool struct {
	sockets []*CometRPCWebsocket
}

// NewWebsocketPool creates a pool of non-blocking websocket clients for the
// given unique RPC URLs.
func NewWebsocketPool(rpcURLs []string, logger zerolog.Logger) *WebsocketPool {
	seen := make(map[string]struct{}, len(rpcURLs))
	sockets := make([]*CometRPCWebsocket, 0, len(rpcURLs))
	for _, raw := range rpcURLs {
		if raw == "" {
			continue
		}
		if _, ok := seen[raw]; ok {
			continue
		}
		seen[raw] = struct{}{}
		sockets = append(sockets, NewCometRPCWebsocket(raw, logger))
	}
	return &WebsocketPool{sockets: sockets}
}

// Len returns the number of underlying websocket connections in the pool.
func (p *WebsocketPool) Len() int {
	return len(p.sockets)
}

// Subscribe registers the subscription on every websocket in the pool.
func (p *WebsocketPool) Subscribe(mb *butils.Mailbox[ctypes.TMEventData], events ...string) {
	for _, ws := range p.sockets {
		ws.Subscribe(mb, events...)
	}
}

// Close closes all websockets in the pool concurrently and waits for every
// connection goroutine to exit.
func (p *WebsocketPool) Close() {
	var wg sync.WaitGroup
	wg.Add(len(p.sockets))
	for _, ws := range p.sockets {
		go func(c *CometRPCWebsocket) {
			defer wg.Done()
			c.Close()
		}(ws)
	}
	wg.Wait()
}
