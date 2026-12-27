package media

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/media/suggestions"
	"github.com/baalimago/kinoview/internal/model"
)

const (
	opcodeText         byte = 0x1
	opcodeContinuation byte = 0x0
)

type rawWSClient struct {
	conn net.Conn
	br   *bufio.Reader
}

func dialRawWS(t *testing.T, serverURL string) *rawWSClient {
	t.Helper()
	u, err := url.Parse(serverURL)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", u.Host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })

	key := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	req := fmt.Sprintf(
		"GET /ws HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nOrigin: http://localhost/\r\n\r\n",
		u.Host, key,
	)
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("handshake status = %d", resp.StatusCode)
	}
	return &rawWSClient{conn: conn, br: br}
}

// writeFrame writes one masked client->server RFC 6455 frame.
func (c *rawWSClient) writeFrame(t *testing.T, fin bool, opcode byte, payload []byte) {
	t.Helper()
	var buf bytes.Buffer
	var b0 byte = opcode
	if fin {
		b0 |= 0x80
	}
	buf.WriteByte(b0)
	key := [4]byte{0x12, 0x34, 0x56, 0x78}
	switch {
	case len(payload) < 126:
		buf.WriteByte(0x80 | byte(len(payload)))
	case len(payload) < 65536:
		buf.WriteByte(0x80 | 126)
		_ = binary.Write(&buf, binary.BigEndian, uint16(len(payload)))
	default:
		buf.WriteByte(0x80 | 127)
		_ = binary.Write(&buf, binary.BigEndian, uint64(len(payload)))
	}
	buf.Write(key[:])
	masked := make([]byte, len(payload))
	for i, b := range payload {
		masked[i] = b ^ key[i%4]
	}
	buf.Write(masked)
	if _, err := c.conn.Write(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
}

func clientContextEvent(t *testing.T, lastPlayed string) []byte {
	t.Helper()
	b, err := json.Marshal(model.Event[model.ClientContext]{
		Type:    model.ClientContextEvent,
		Created: time.Now(),
		Payload: model.ClientContext{LastPlayedName: lastPlayed},
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newWSIndexer(t *testing.T, butler agents.Butler) (*Indexer, *mockUserContextMgr) {
	t.Helper()
	ucm := newMockUserContextMgr()
	sm, err := suggestions.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	idx, err := NewIndexer(
		WithButler(butler),
		WithClientContextManager(ucm),
		WithSuggestionsManager(sm),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	idx.store = &mockStore{items: []model.Item{}}
	idx.heartbeatInterval = time.Hour
	idx.pongTimeout = time.Hour
	idx.pongGrace = 0
	return idx, ucm
}

func TestEventStream_ReassemblesFragmentedFrames(t *testing.T) {
	fb := &fakeButler{}
	idx, ucm := newWSIndexer(t, fb)
	server := httptest.NewServer(idx.Handler())
	defer server.Close()

	client := dialRawWS(t, server.URL)
	full := clientContextEvent(t, "Movie A")
	split := len(full) / 2
	client.writeFrame(t, false, opcodeText, full[:split])
	client.writeFrame(t, true, opcodeContinuation, full[split:])

	if !ucm.waitForAtLeast(1, 2*time.Second) {
		t.Fatal("fragmented clientContext message was not reassembled and stored")
	}

	client.writeFrame(t, true, opcodeText, clientContextEvent(t, "Movie B"))
	if !ucm.waitForAtLeast(2, 2*time.Second) {
		t.Fatal("connection stopped processing messages after a fragmented frame")
	}
	ctxs := ucm.AllClientContexts()
	if got := ctxs[len(ctxs)-1].LastPlayedName; got != "Movie B" {
		t.Errorf("last stored context = %q, want Movie B", got)
	}
}

func TestEventStream_SocketErrorTriggersDisconnectCascade(t *testing.T) {
	for i := range 8 {
		fb := &fakeButler{}
		idx, ucm := newWSIndexer(t, fb)
		server := httptest.NewServer(idx.Handler())

		client := dialRawWS(t, server.URL)
		client.writeFrame(t, true, opcodeText, clientContextEvent(t, "Movie"))
		if !ucm.waitForAtLeast(1, 2*time.Second) {
			t.Fatalf("iteration %d: context was not stored", i)
		}

		// A decode error must behave like a socket error: disconnect cascade
		// fires immediately and the socket closes without the pong grace wait.
		client.writeFrame(t, true, opcodeText, []byte("x"))

		deadline := time.Now().Add(1 * time.Second)
		for fb.callCount() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if fb.callCount() == 0 {
			t.Fatalf("iteration %d: socket receive error did not trigger a disconnect cascade promptly", i)
		}

		client.conn.SetReadDeadline(time.Now().Add(1 * time.Second))
		buf := make([]byte, 256)
		for {
			_, err := client.conn.Read(buf)
			if err != nil {
				if ne, ok := err.(net.Error); ok && ne.Timeout() {
					t.Fatalf("iteration %d: server did not close socket after receive error", i)
				}
				break
			}
		}
		server.Close()
	}
}
