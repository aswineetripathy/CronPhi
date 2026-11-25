// Command wsclient is a test client for the live event stream. It prints every message as one JSON
// line and reconnects with ?since=<last seq>, exactly as the apps are expected to.
//
//	wsclient -url ws://localhost:8080/ws -auth "Bearer <access token>"
//	wsclient -url ws://localhost:8080/ws -auth "Device <device token>" -since 120
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"time"

	"github.com/coder/websocket"
)

func main() {
	rawURL := flag.String("url", "ws://localhost:8080/ws", "WebSocket URL")
	authz := flag.String("auth", os.Getenv("CRONPHI_AUTH"), `Authorization header value, e.g. "Bearer <jwt>" or "Device <token>" (or $CRONPHI_AUTH)`)
	since := flag.Int64("since", -1, "replay events after this seq (-1: live only)")
	once := flag.Bool("once", false, "exit instead of reconnecting when the connection closes")
	flag.Parse()
	if *authz == "" {
		log.Fatal("-auth is required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	last := *since
	backoff := time.Second
	for ctx.Err() == nil {
		err := connect(ctx, *rawURL, *authz, &last)
		if ctx.Err() != nil {
			return
		}
		fmt.Fprintf(os.Stderr, "disconnected: %v\n", err)
		if *once {
			os.Exit(1)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func connect(ctx context.Context, rawURL, authz string, last *int64) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	if *last >= 0 {
		q := u.Query()
		q.Set("since", strconv.FormatInt(*last, 10))
		u.RawQuery = q.Encode()
	}
	conn, _, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": []string{authz}},
		Subprotocols: []string{"cronphi.v1"},
	})
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	fmt.Fprintf(os.Stderr, "connected to %s\n", u.Redacted())
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) {
				return fmt.Errorf("closed %d %s", ce.Code, ce.Reason)
			}
			return err
		}
		fmt.Println(string(b))
		var msg struct {
			Type string `json:"type"`
			Seq  int64  `json:"seq"`
		}
		if json.Unmarshal(b, &msg) == nil && msg.Seq > *last {
			*last = msg.Seq
		}
		if msg.Type == "resync_required" {
			fmt.Fprintln(os.Stderr, "server asked for a resync: reload the snapshot, then continue from", msg.Seq)
		}
	}
}
