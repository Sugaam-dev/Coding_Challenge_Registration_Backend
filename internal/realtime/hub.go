package realtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/pmrg/code-for-society/backend/internal/database"
)

const (
	ChannelPublic = "pmrg:rt:public"
	ChannelAdmin  = "pmrg:rt:admin"
)

// UserChannel returns the isolated Redis Pub/Sub channel for an authenticated participant email.
func UserChannel(email string) string {
	return "pmrg:rt:user:" + strings.ToLower(strings.TrimSpace(email))
}

// Publish broadcasts a lightweight invalidation event over Redis/Memory Pub/Sub without blocking callers.
func Publish(ctx context.Context, cache database.CacheStore, channel, eventType string, data map[string]interface{}) {
	if cache == nil || strings.TrimSpace(channel) == "" {
		return
	}
	payload := map[string]interface{}{
		"type": eventType,
		"ts":   time.Now().UTC().UnixMilli(),
	}
	for k, v := range data {
		payload[k] = v
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	pubCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = cache.Publish(pubCtx, channel, string(raw))
}

// ServeSSE streams real-time invalidation events over Server-Sent Events with periodic heartbeats.
func ServeSSE(w http.ResponseWriter, r *http.Request, cache database.CacheStore, channel string) {
	if cache == nil {
		http.Error(w, "realtime store unavailable", http.StatusServiceUnavailable)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// Clear http.Server WriteTimeout for this long-lived SSE connection.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	subCtx, cancelSub := context.WithCancel(r.Context())
	defer cancelSub()

	msgCh, unsubscribe, err := cache.Subscribe(subCtx, channel)
	if err != nil {
		http.Error(w, "failed to subscribe to event stream", http.StatusServiceUnavailable)
		return
	}
	defer unsubscribe()

	_, _ = fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ticker := time.NewTicker(25 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case payload, ok := <-msgCh:
			if !ok {
				return
			}
			if _, err := fmt.Fprintf(w, "event: update\ndata: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
