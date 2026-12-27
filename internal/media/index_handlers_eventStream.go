package media

import (
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/baalimago/go_away_boilerplate/pkg/ancli"
	"github.com/baalimago/kinoview/internal/model"
	"golang.org/x/net/websocket"
)

const (
	defaultHeartbeatInterval = 5 * time.Second
	defaultPongTimeout       = 1 * time.Second
	defaultPingWriteTimeout  = 1 * time.Second
	defaultPongGrace         = 10 * time.Second
)

func (i *Indexer) handleWebsocketConnection(ws *websocket.Conn) {
	defer ws.Close()

	// A connection is a person opening the app: the troupe's only trigger.
	i.noteAudience()

	// Trigger a suggestions cascade on connect so the user sees fresh
	// suggestions on arrival instead of one-session-behind.
	i.handleConnect()

	// Subscribe to suggestions broadcasts. The cascade triggered above
	// (or an existing one) will push results through this channel.
	suggestionsCh := i.subscribeSuggestions()
	defer i.unsubscribeSuggestions(suggestionsCh)

	pongChan := make(chan struct{})
	// done is closed once the socket read loop ends; every goroutine observes
	// the same broadcast instead of racing for a buffered error value.
	done := make(chan struct{})

	go i.readLoop(ws, pongChan, done)
	go i.broadcastToClient(ws, suggestionsCh, done)
	i.heartbeatLoop(ws, pongChan, done)
}

// broadcastToClient listens for server→client events and writes them to the
// websocket. Returns when the read loop ends or suggestions channel closes.
func (i *Indexer) broadcastToClient(ws *websocket.Conn, suggestionsCh <-chan model.SuggestionsPayload, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case payload, ok := <-suggestionsCh:
			if !ok {
				return
			}
			event := model.Event[model.SuggestionsPayload]{
				Type:    model.SuggestionsEvent,
				Created: time.Now(),
				Payload: payload,
			}
			i.wsWriteMu.Lock()
			err := websocket.JSON.Send(ws, event)
			i.wsWriteMu.Unlock()
			if err != nil {
				ancli.Warnf("broadcastToClient: failed to send suggestions event: %v", err)
				return
			}
		}
	}
}

// readLoop decodes a stream of JSON events from ws. A json.Decoder reading
// from the websocket connection reassembles fragmented messages across
// continuation frames, which websocket.JSON.Receive does not.
func (i *Indexer) readLoop(ws *websocket.Conn, pongChan chan<- struct{}, done chan<- struct{}) {
	defer close(done)
	dec := json.NewDecoder(ws)
	for {
		var rawEvent struct {
			Type    model.EventType `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := dec.Decode(&rawEvent); err != nil {
			if !errors.Is(err, io.EOF) {
				ancli.Warnf("websocket receive error: %v", err)
			}
			return
		}

		i.handleIncomingEvent(rawEvent.Type, rawEvent.Payload, pongChan)
	}
}

func (i *Indexer) handleIncomingEvent(eventType model.EventType, payload json.RawMessage, pongChan chan<- struct{}) {
	switch eventType {
	case model.HealthEvent:
		select {
		case pongChan <- struct{}{}:
		default:
		}
	case model.ClientContextEvent:
		var userCtx model.ClientContext
		if err := json.Unmarshal(payload, &userCtx); err != nil {
			ancli.Warnf("failed to unmarshal context: %v", err)
			return
		}
		if i.clientContextMgr == nil {
			ancli.Warnf("user context manager not set; dropping client context")
			return
		}
		if err := i.clientContextMgr.StoreClientContext(userCtx); err != nil {
			ancli.Warnf("failed to store client context: %v", err)
			return
		}
		ancli.Okf("stored client context")
	}
}

// heartbeatLoop periodically sends a health ping and expects a pong response.
//
// Timings are intentionally configurable (via Indexer fields) to make this
// routine testable without slow sleeps.
func (i *Indexer) heartbeatLoop(ws *websocket.Conn, pongChan <-chan struct{}, done <-chan struct{}) {
	interval := i.heartbeatInterval
	if interval <= 0 {
		interval = defaultHeartbeatInterval
	}
	pongTimeout := i.pongTimeout
	if pongTimeout <= 0 {
		pongTimeout = defaultPongTimeout
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-done:
			i.handleDisconnect(reasonSocketError)
			return
		case <-ticker.C:
			if err := i.sendHealthPing(ws); err != nil {
				ancli.Warnf("failed to send health ping: %v", err)
				i.handleDisconnect(reasonPingFailed)
				return
			}

			pong := i.waitForPong(pongChan, done, pongTimeout)
			if pong == pongTimedOut {
				ancli.Warnf("client health check timed out")
				// Grace period for pong timeout: the client may have
				// been backgrounded. Wait and see if it recovers.
				if i.pongGrace > 0 {
					select {
					case <-pongChan:
						ancli.Noticef("client recovered during pong grace period")
						continue
					case <-done:
						i.handleDisconnect(reasonSocketError)
						return
					case <-time.After(i.pongGrace):
					}
				}
				i.handleDisconnect(reasonPongTimeout)
				return
			}
			if pong == pongSocketClosed {
				i.handleDisconnect(reasonSocketError)
				return
			}
		}
	}
}

func (i *Indexer) sendHealthPing(ws *websocket.Conn) error {
	ping := model.Event[model.Health]{
		Type:    model.HealthEvent,
		Created: time.Now(),
		Payload: model.Health{},
	}

	writeTimeout := i.pingWriteTimeout
	if writeTimeout <= 0 {
		writeTimeout = defaultPingWriteTimeout
	}
	if err := ws.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	i.wsWriteMu.Lock()
	defer i.wsWriteMu.Unlock()
	return websocket.JSON.Send(ws, ping)
}

type pongResult int

const (
	pongReceived pongResult = iota
	pongTimedOut
	pongSocketClosed
)

func (i *Indexer) waitForPong(pongChan <-chan struct{}, done <-chan struct{}, timeout time.Duration) pongResult {
	if timeout <= 0 {
		timeout = defaultPongTimeout
	}
	select {
	case <-pongChan:
		return pongReceived
	case <-time.After(timeout):
		return pongTimedOut
	case <-done:
		return pongSocketClosed
	}
}
