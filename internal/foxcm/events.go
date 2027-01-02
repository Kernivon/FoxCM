package foxcm

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// ssePingInterval keeps idle streams alive through proxies and load balancers.
const ssePingInterval = 25 * time.Second

// eventHub fans out lightweight server-sent events to connected browsers.
// Slow subscribers are dropped rather than blocking publishers.
type eventHub struct {
	mu     sync.RWMutex
	topics map[string]map[chan sseEvent]struct{}
	closed bool
}

type sseEvent struct {
	Name string
	Data []byte
}

func newEventHub() *eventHub {
	return &eventHub{topics: map[string]map[chan sseEvent]struct{}{}}
}

func (h *eventHub) subscribe(topics []string) chan sseEvent {
	ch := make(chan sseEvent, 64)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		close(ch)
		return ch
	}
	for _, topic := range topics {
		if h.topics[topic] == nil {
			h.topics[topic] = map[chan sseEvent]struct{}{}
		}
		h.topics[topic][ch] = struct{}{}
	}
	return ch
}

func (h *eventHub) unsubscribe(ch chan sseEvent, topics []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, topic := range topics {
		if subs, ok := h.topics[topic]; ok {
			delete(subs, ch)
			if len(subs) == 0 {
				delete(h.topics, topic)
			}
		}
	}
}

func (h *eventHub) publish(topic, name string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed {
		return
	}
	for ch := range h.topics[topic] {
		select {
		case ch <- sseEvent{Name: name, Data: data}:
		default:
		}
	}
}

func (h *eventHub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for _, subs := range h.topics {
		for ch := range subs {
			close(ch)
		}
	}
	h.topics = map[string]map[chan sseEvent]struct{}{}
}

func videoTopic(filename string) string { return "video:" + filename }
func userTopic(userID string) string    { return "user:" + userID }

// serveSSE streams events for the given topics until the client disconnects.
func (a *App) serveSSE(c *gin.Context, topics []string) {
	if a.events == nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	ch := a.events.subscribe(topics)
	defer a.events.unsubscribe(ch, topics)

	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache, no-transform")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return
	}
	// Ask the browser to wait 5s before reconnecting and flush immediately so
	// EventSource fires `open` without waiting for the first event.
	_, _ = c.Writer.WriteString("retry: 5000\n\n")
	flusher.Flush()

	ctx := c.Request.Context()
	ping := time.NewTicker(ssePingInterval)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			_, _ = c.Writer.WriteString(": ping\n\n")
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			writeSSEEvent(c.Writer, ev)
			flusher.Flush()
		}
	}
}

func writeSSEEvent(w http.ResponseWriter, ev sseEvent) {
	_, _ = w.Write([]byte("event: " + ev.Name + "\ndata: "))
	_, _ = w.Write(ev.Data)
	_, _ = w.Write([]byte("\n\n"))
}

// handleVideoEvents serves the SSE stream for a single video. It immediately
// sends the current danmaku snapshot, then pushes incremental updates.
func (a *App) handleVideoEvents(c *gin.Context) {
	filename := c.Param("filename")
	v, ok := a.store.GetVideo(filename)
	if !ok {
		c.Status(http.StatusNotFound)
		return
	}
	if a.events == nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	topic := videoTopic(v.VideoFilename)
	ch := a.events.subscribe([]string{topic})
	defer a.events.unsubscribe(ch, []string{topic})

	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache, no-transform")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)
	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		return
	}
	items, _ := a.store.DanmakuForVideo(v.VideoFilename, 0)
	snapshot, _ := json.Marshal(map[string]any{"danmaku": items})
	writeSSEEvent(c.Writer, sseEvent{Name: "danmaku", Data: snapshot})
	_, _ = c.Writer.WriteString("retry: 5000\n\n")
	flusher.Flush()

	ctx := c.Request.Context()
	ping := time.NewTicker(ssePingInterval)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
			_, _ = c.Writer.WriteString(": ping\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			writeSSEEvent(c.Writer, ev)
			flusher.Flush()
		}
	}
}

func (a *App) handleNotificationEvents(c *gin.Context) {
	user, ok := a.currentUser(c)
	if !ok {
		apiError(c, http.StatusUnauthorized, "请先登录")
		return
	}
	a.serveSSE(c, []string{userTopic(user.ID)})
}
