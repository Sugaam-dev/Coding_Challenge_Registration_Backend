package middleware

import (
	"fmt"
	"net/http"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type MetricsRegistry struct {
	mu           sync.RWMutex
	reqCounts    map[string]*atomic.Int64
	durationSum  atomic.Int64
	durationCnt  atomic.Int64
	inFlight     atomic.Int64
	DBStats      func() (total, idle, acquired int32)
	QueueStats   func() (highDepth, stdDepth int)
}

func NewMetricsRegistry() *MetricsRegistry {
	return &MetricsRegistry{
		reqCounts: make(map[string]*atomic.Int64),
	}
}

func (m *MetricsRegistry) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/metrics" {
			next.ServeHTTP(w, r)
			return
		}
		m.inFlight.Add(1)
		defer m.inFlight.Add(-1)

		start := time.Now()
		rw := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rw, r)

		elapsedMs := time.Since(start).Milliseconds()
		m.durationSum.Add(elapsedMs)
		m.durationCnt.Add(1)

		label := fmt.Sprintf("%s|%d", r.Method, rw.status)
		m.mu.RLock()
		counter, ok := m.reqCounts[label]
		m.mu.RUnlock()
		if !ok {
			m.mu.Lock()
			counter, ok = m.reqCounts[label]
			if !ok {
				counter = &atomic.Int64{}
				m.reqCounts[label] = counter
			}
			m.mu.Unlock()
		}
		counter.Add(1)
	})
}

func (m *MetricsRegistry) Handler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")

	fmt.Fprintf(w, "# HELP pmrg_http_requests_in_flight Current active HTTP requests.\n")
	fmt.Fprintf(w, "# TYPE pmrg_http_requests_in_flight gauge\n")
	fmt.Fprintf(w, "pmrg_http_requests_in_flight %d\n", m.inFlight.Load())

	fmt.Fprintf(w, "# HELP pmrg_http_request_duration_ms_sum Total HTTP request duration in milliseconds.\n")
	fmt.Fprintf(w, "# TYPE pmrg_http_request_duration_ms_sum counter\n")
	fmt.Fprintf(w, "pmrg_http_request_duration_ms_sum %d\n", m.durationSum.Load())

	fmt.Fprintf(w, "# HELP pmrg_http_request_duration_ms_count Total HTTP requests measured.\n")
	fmt.Fprintf(w, "# TYPE pmrg_http_request_duration_ms_count counter\n")
	fmt.Fprintf(w, "pmrg_http_request_duration_ms_count %d\n", m.durationCnt.Load())

	m.mu.RLock()
	keys := make([]string, 0, len(m.reqCounts))
	for k := range m.reqCounts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(w, "# HELP pmrg_http_requests_total Total HTTP requests by method and status.\n")
	fmt.Fprintf(w, "# TYPE pmrg_http_requests_total counter\n")
	for _, k := range keys {
		var method string
		var status int
		_, _ = fmt.Sscanf(k, "%[^|]|%d", &method, &status)
		fmt.Fprintf(w, "pmrg_http_requests_total{method=%q,status=%q} %d\n", method, fmt.Sprintf("%d", status), m.reqCounts[k].Load())
	}
	m.mu.RUnlock()

	if m.DBStats != nil {
		total, idle, acquired := m.DBStats()
		fmt.Fprintf(w, "# HELP pmrg_db_pool_total_conns Total DB pool connections.\n# TYPE pmrg_db_pool_total_conns gauge\npmrg_db_pool_total_conns %d\n", total)
		fmt.Fprintf(w, "# HELP pmrg_db_pool_idle_conns Idle DB pool connections.\n# TYPE pmrg_db_pool_idle_conns gauge\npmrg_db_pool_idle_conns %d\n", idle)
		fmt.Fprintf(w, "# HELP pmrg_db_pool_acquired_conns Acquired DB pool connections.\n# TYPE pmrg_db_pool_acquired_conns gauge\npmrg_db_pool_acquired_conns %d\n", acquired)
	}

	if m.QueueStats != nil {
		high, std := m.QueueStats()
		fmt.Fprintf(w, "# HELP pmrg_notif_high_queue_depth Queued high-priority OTP emails.\n# TYPE pmrg_notif_high_queue_depth gauge\npmrg_notif_high_queue_depth %d\n", high)
		fmt.Fprintf(w, "# HELP pmrg_notif_std_queue_depth Queued standard emails.\n# TYPE pmrg_notif_std_queue_depth gauge\npmrg_notif_std_queue_depth %d\n", std)
	}
}
