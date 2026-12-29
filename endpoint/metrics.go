/*
Copyright 2026 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package endpoint

import (
	"github.com/prometheus/client_golang/prometheus"

	"sigs.k8s.io/external-dns/pkg/metrics"
)

var mergeConflictsTotal = metrics.NewCounterVecWithOpts(
	prometheus.CounterOpts{
		Subsystem: "endpoint",
		Name:      "merge_conflicts_total",
		Help:      "Number of conflicting CNAME or DNAME targets encountered while merging endpoints.",
	},
	[]string{"record_type"},
)

func init() {
	metrics.RegisterMetric.MustRegister(mergeConflictsTotal)
}

func recordMergeConflict(recordType string) {
	mergeConflictsTotal.CounterVec.WithLabelValues(recordType).Inc()
}
