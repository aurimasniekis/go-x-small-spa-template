package app

import (
	"context"
	"database/sql"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/aurimasniekis/go-x/buildinfo"
	"github.com/aurimasniekis/go-x/metrics"

	"github.com/aurimasniekis/go-x-small-spa-template/internal/config"
	"github.com/aurimasniekis/go-x-small-spa-template/internal/store"
)

func (a *App) wireMetrics(info buildinfo.Info) error {
	var err error
	a.metrics, err = metrics.New(config.Ident(), metrics.WithLogger(a.log),
		metrics.WithBuildInfo(metrics.BuildInfo{Version: info.Version, Revision: info.Commit}))
	if err != nil {
		return err
	}
	if err := a.metrics.RegisterStoreSizes(a.Store.Sizes); err != nil {
		return err
	}
	desc := func(name, help string, labels ...string) *prometheus.Desc {
		return prometheus.NewDesc(prometheus.BuildFQName(a.metrics.Namespace(), "", name), help, labels, nil)
	}
	a.Jobs.Observe = func(name string, started time.Time, err error) { a.metrics.JobRun(name, time.Since(started), err) }
	return a.metrics.Register(&collector{a: a,
		deliveries: desc("webhook_deliveries", "Stored webhook deliveries by status.", "status"),
		outbox:     desc("pulse_outbox_pending", "Events waiting to be published to Pulse."),
	})
}

// collector reads the state of event delivery at scrape time.
type collector struct {
	a                  *App
	deliveries, outbox *prometheus.Desc
}

// Describe implements prometheus.Collector.
func (c *collector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{c.deliveries, c.outbox} {
		ch <- d
	}
}

// Collect implements prometheus.Collector. What cannot be read is logged and
// left out.
func (c *collector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if c.a.Webhooks != nil {
		type count struct {
			status string
			n      int64
		}
		rows, err := c.a.Store.Read().QueryContext(ctx, `SELECT status, count(*) FROM webhook_deliveries GROUP BY status`)
		counts, err := store.Collect(rows, err, func(r *sql.Rows) (v count, err error) {
			err = r.Scan(&v.status, &v.n)
			return v, err
		})
		if err != nil {
			c.a.log.Warn("metrics: count webhook deliveries", "error", err)
		}
		for _, v := range counts {
			ch <- prometheus.MustNewConstMetric(c.deliveries, prometheus.GaugeValue, float64(v.n), v.status)
		}
	}
	if c.a.relay != nil {
		st, err := c.a.relay.Status(ctx)
		if err != nil {
			c.a.log.Warn("metrics: read the outbox", "error", err)
			return
		}
		ch <- prometheus.MustNewConstMetric(c.outbox, prometheus.GaugeValue, float64(st.Pending))
	}
}
