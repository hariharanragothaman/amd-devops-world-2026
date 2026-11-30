package engine

import (
	"github.com/prometheus/client_golang/prometheus"
)

var (
	findingsDesc = prometheus.NewDesc(
		"oblivious_findings",
		"Findings currently asserted, by detector and reason.",
		[]string{"detector", "reason"}, nil)
	lastSuccessDesc = prometheus.NewDesc(
		"oblivious_detector_last_success_timestamp_seconds",
		"Unix time of the detector's last successful run. Alert on this going stale: a watcher that cannot look reports nothing.",
		[]string{"detector"}, nil)
	errorsDesc = prometheus.NewDesc(
		"oblivious_detector_errors_total",
		"Detector runs that failed.",
		[]string{"detector"}, nil)
)

// Collector exposes the engine's state to Prometheus at scrape time.
type Collector struct{ Engine *Engine }

func (c Collector) Describe(ch chan<- *prometheus.Desc) {
	ch <- findingsDesc
	ch <- lastSuccessDesc
	ch <- errorsDesc
}

func (c Collector) Collect(ch chan<- prometheus.Metric) {
	state := c.Engine.State()

	type key struct{ detector, reason string }
	counts := map[key]int{}
	for _, rec := range state.Active {
		counts[key{rec.Detector, rec.Reason}]++
	}
	for k, n := range counts {
		ch <- prometheus.MustNewConstMetric(findingsDesc, prometheus.GaugeValue, float64(n), k.detector, k.reason)
	}

	for _, d := range state.Detectors {
		if d.LastSuccess != nil {
			ch <- prometheus.MustNewConstMetric(lastSuccessDesc, prometheus.GaugeValue,
				float64(d.LastSuccess.UnixNano())/1e9, d.Name)
		}
		ch <- prometheus.MustNewConstMetric(errorsDesc, prometheus.CounterValue, float64(d.Errors), d.Name)
	}
}
