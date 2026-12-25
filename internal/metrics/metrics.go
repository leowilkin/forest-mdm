// Package metrics exposes Prometheus text on a dedicated, opt-in listener.
package metrics

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"time"

	"forestmdm/internal/app"
)

type request struct {
	pattern string
	status  int
}

type totals struct {
	count    uint64
	duration time.Duration
}

type Collector struct {
	app      *app.App
	mu       sync.Mutex
	requests map[request]totals
}

func New(a *app.App) *Collector {
	return &Collector{app: a, requests: make(map[request]totals)}
}

// Observe uses the registered ServeMux pattern. Paths can contain enrollment secrets.
func (c *Collector) Observe(pattern string, status int, duration time.Duration) {
	key := request{pattern, status}
	c.mu.Lock()
	defer c.mu.Unlock()
	total := c.requests[key]
	total.count++
	total.duration += duration
	c.requests[key] = total
}

func (c *Collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.URL.Path != "/metrics" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "# TYPE forest_build_info gauge\nforest_build_info{version=%q} 1\n", app.Version)
	c.mu.Lock()
	snapshot := maps.Clone(c.requests)
	c.mu.Unlock()
	fmt.Fprintln(w, "# TYPE forest_http_requests_total counter")
	for k, v := range snapshot {
		fmt.Fprintf(w, "forest_http_requests_total{route=%q,status=\"%d\"} %d\n", k.pattern, k.status, v.count)
	}
	fmt.Fprintln(w, "# TYPE forest_http_request_duration_seconds summary")
	for k, v := range snapshot {
		fmt.Fprintf(w, "forest_http_request_duration_seconds_sum{route=%q,status=\"%d\"} %g\n", k.pattern, k.status, v.duration.Seconds())
		fmt.Fprintf(w, "forest_http_request_duration_seconds_count{route=%q,status=\"%d\"} %d\n", k.pattern, k.status, v.count)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	fmt.Fprintln(w, "# TYPE forest_database_up gauge")
	var counts strings.Builder
	if err := c.counts(ctx, &counts); err != nil {
		fmt.Fprintln(w, "forest_database_up 0")
		c.app.Log.Warn("cannot read fleet metrics", "err", err)
		return
	}
	fmt.Fprintln(w, "forest_database_up 1")
	fmt.Fprint(w, counts.String())
}

// Emit fleet gauges only for a complete scrape. The queries also check connectivity.
func (c *Collector) counts(ctx context.Context, out *strings.Builder) error {
	for _, group := range []struct{ query, name, labels string }{
		{"SELECT platform, status, COUNT(*) FROM devices GROUP BY platform, status", "devices", "platform=%q,status=%q"},
		{"SELECT '', status, COUNT(*) FROM commands GROUP BY status", "commands", "status=%[2]q"},
	} {
		rows, err := c.app.Store.Query(ctx, group.query)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "# TYPE forest_%s gauge\n", group.name)
		for rows.Next() {
			var platform, status string
			var n int64
			if err := rows.Scan(&platform, &status, &n); err != nil {
				rows.Close()
				return err
			}
			fmt.Fprintf(out, "forest_%s{%s} %d\n", group.name, fmt.Sprintf(group.labels, platform, status), n)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}
