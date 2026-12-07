package main

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	core "k8s.io/api/core/v1"
)

type counter struct {
	label, metric string
}

var spanCounters = []counter{
	{"Receiver accepted spans", "otelcol_receiver_accepted_spans"},
	{"Receiver refused spans", "otelcol_receiver_refused_spans"},
	{"Exporter sent spans", "otelcol_exporter_sent_spans"},
	{"Exporter failed span sends", "otelcol_exporter_send_failed_spans"},
}

func (c cluster) collectorMetrics(ctx context.Context, pods []core.Pod) string {
	const heading = "Collector span counters · estimated increase over 10m\n"
	if c.config.PrometheusURL == "" {
		return heading + "Prometheus is not configured; only Kubernetes and log evidence was collected.\n"
	}
	endpoint, err := trustedURL(c.config.PrometheusURL)
	if err != nil {
		return heading + "Prometheus endpoint must be configured as verified HTTPS or numeric loopback HTTP.\n"
	}
	var names []string
	for _, pod := range pods {
		if pod.DeletionTimestamp == nil {
			names = append(names, regexp.QuoteMeta(pod.Name))
		}
	}
	if len(names) == 0 {
		return heading + "No owned Pods are available to scope the metrics query.\n"
	}
	scoped := strings.Join(names[:min(20, len(names))], "|")
	labels := "namespace=" + strconv.Quote(c.config.Namespace) + ",pod=~" + strconv.Quote(scoped)
	client := withoutRedirects(&http.Client{Timeout: 4 * time.Second})
	var values [4]float64
	var available [4]bool
	var lines [4]string
	var reads sync.WaitGroup
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for i, metric := range spanCounters {
		reads.Go(func() {
			query := fmt.Sprintf(`sum(increase({__name__=~"%s(_total)?",%s}[10m]))`, metric.metric, labels)
			var response struct {
				Status   string   `json:"status"`
				Warnings []string `json:"warnings"`
				Data     struct {
					ResultType string `json:"resultType"`
					Result     []struct {
						Value []any `json:"value"`
					} `json:"result"`
				} `json:"data"`
			}
			err := getJSON(ctx, client, endpoint, "/api/v1/query", url.Values{"query": {query}, "time": {now}, "timeout": {"3s"}}, &response)
			prefix := "  " + metric.label + ": "
			rows := response.Data.Result
			switch {
			case err != nil || response.Status != "success" || response.Data.ResultType != "vector":
				lines[i] = prefix + "unavailable\n"
			case len(response.Warnings) > 0:
				lines[i] = prefix + "inconclusive (Prometheus reported warnings)\n"
			case len(rows) != 1 || len(rows[0].Value) != 2:
				lines[i] = prefix + "no usable samples\n"
			default:
				raw, _ := rows[0].Value[1].(string)
				value, err := strconv.ParseFloat(raw, 64)
				if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
					lines[i] = prefix + "no usable samples\n"
					return
				}
				values[i], available[i] = value, true
				lines[i] = fmt.Sprintf("%s%.2f\n", prefix, value)
			}
		})
	}
	reads.Wait()
	output := heading + strings.Join(lines[:], "")
	if len(names) > 20 {
		output += "Metrics include up to 20 observed Pods.\n"
	}
	if available[0] && available[3] && values[0] > 0 && values[3] > 0 {
		output += "Receiver accepted spans and exporter failures were observed in the same window. Check exporter log evidence; this does not establish end-to-end loss.\n"
	}
	return output
}
