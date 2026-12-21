package cmd

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"go.ntppool.org/zonemanager/demand"
	"go.ntppool.org/zonemanager/smallzones"
)

// metrics are the server's Prometheus metrics.
type metrics struct {
	alloc              *allocCollector
	builds             *prometheus.CounterVec
	duration           prometheus.Histogram
	lastSuccess        prometheus.Gauge
	serial             prometheus.Gauge
	bytes              prometheus.Gauge
	demandFromSnapshot prometheus.Gauge
	demandFetched      prometheus.Gauge
	servers            *prometheus.GaugeVec
	zones              *prometheus.GaugeVec
	unsatisfied        *prometheus.GaugeVec
}

// newMetrics creates the metrics and registers them on reg.
func newMetrics(reg prometheus.Registerer) *metrics {
	m := &metrics{
		alloc: newAllocCollector(),
		builds: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "zonemanager_builds_total",
			Help: "Zone builds by outcome.",
		}, []string{"result"}),
		duration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name: "zonemanager_build_duration_seconds",
			Help: "Time for one zone build, success or failure.",
		}),
		lastSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "zonemanager_last_success_timestamp_seconds",
			Help: "Unix time of the last written zone.",
		}),
		serial: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "zonemanager_zone_serial",
			Help: "Serial of the last written zone.",
		}),
		bytes: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "zonemanager_zone_file_bytes",
			Help: "Size of the last written zone file.",
		}),
		demandFromSnapshot: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "zonemanager_demand_from_snapshot",
			Help: "1 when the last build used the demand snapshot, else 0.",
		}),
		demandFetched: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "zonemanager_demand_fetched_timestamp_seconds",
			Help: "Unix time the demand data of the last build was fetched.",
		}),
		servers: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "zonemanager_servers",
			Help: "Servers available in the last build.",
		}, []string{"ip_version"}),
		zones: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "zonemanager_zones",
			Help: "Country zones in the last build.",
		}, []string{"ip_version"}),
		unsatisfied: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "zonemanager_zones_unsatisfied",
			Help: "Country zones whose target wasn't met in the last build.",
		}, []string{"ip_version"}),
	}
	reg.MustRegister(m.builds, m.duration, m.lastSuccess, m.serial, m.bytes,
		m.demandFromSnapshot, m.demandFetched, m.servers, m.zones, m.unsatisfied, m.alloc)
	// Create both series at 0 so the first failure after a start shows
	// as an increase.
	m.builds.WithLabelValues("ok")
	m.builds.WithLabelValues("error")
	return m
}

// record sets the gauges from a successful build at now.
func (m *metrics) record(res buildResult, now time.Time) {
	m.alloc.set(res.Report.Results, res.Report.Shared)
	m.lastSuccess.Set(float64(now.Unix()))
	m.serial.Set(float64(res.Serial))
	m.bytes.Set(float64(len(res.Data)))

	fromSnapshot := 0.0
	if res.Report.Demand.Origin == demand.OriginSnapshot {
		fromSnapshot = 1
	}
	m.demandFromSnapshot.Set(fromSnapshot)
	m.demandFetched.Set(float64(res.Report.Demand.FetchedAt.Unix()))

	shared := smallzones.ByName(res.Report.Shared)
	for _, r := range res.Report.Results {
		v := string(r.IPVersion)
		// A shared zone counts once per member country with demand.
		total, unsatisfied := 0, 0
		for _, c := range r.Countries {
			n := 1
			if sz, ok := shared[c.Name]; ok {
				n = 0
				for _, member := range sz.Members {
					if member.Demand[r.IPVersion] > 0 {
						n++
					}
				}
			}
			total += n
			if !c.Satisfied {
				unsatisfied += n
			}
		}
		m.servers.WithLabelValues(v).Set(float64(r.Servers))
		m.zones.WithLabelValues(v).Set(float64(total))
		m.unsatisfied.WithLabelValues(v).Set(float64(unsatisfied))
	}
}
