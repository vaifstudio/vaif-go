package vaif_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	vaif "github.com/vaifstudio/vaif-go"
)

// The other realtime tests replace the dialer with a fake, so they never run
// gorilla/websocket itself. This one goes through the SDK's real dialer to a
// real gorilla server on loopback, so a websocket upgrade (such as the
// GO-2026-6278 fix) is exercised end to end: the dial, the masked client
// frames (a gorilla server refuses unmasked ones), the welcome, subscribed and
// db_change reads, and Close twice.
func TestRealtimeRealDialerLoopback(t *testing.T) {
	apiKey := "vk_" + "srv_" + "loopbacktest" // built at run time: no key-shaped literal in the tree
	var authOK atomic.Bool
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/realtime/ws" {
			http.NotFound(w, r)
			return
		}
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		var auth map[string]any
		if err := c.ReadJSON(&auth); err != nil {
			return
		}
		authOK.Store(auth["type"] == "auth" && auth["apiKey"] == apiKey)
		_ = c.WriteJSON(map[string]any{"type": "welcome", "heartbeatIntervalMs": 60000})
		var sub map[string]any
		if err := c.ReadJSON(&sub); err != nil {
			return
		}
		_ = c.WriteJSON(map[string]any{"type": "subscribed", "channel": sub["channel"]})
		_ = c.WriteJSON(map[string]any{"type": "db_change", "table": "notes", "op": "INSERT", "record": map[string]any{"id": "a"}})
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	client, err := vaif.NewClient("proj_test", apiKey, vaif.WithBaseURL(srv.URL))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sub, err := client.Realtime.Subscribe(ctx, "notes", nil)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	ev, err := sub.Next(ctx)
	if err != nil || ev.Op != "INSERT" || ev.Record["id"] != "a" {
		t.Fatalf("Next = %+v, %v; want the INSERT of row a", ev, err)
	}
	if !authOK.Load() {
		t.Fatal("the server did not read the SDK's auth frame")
	}
	if err := sub.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := sub.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
