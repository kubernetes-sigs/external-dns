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
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
)

func TestMergeEndpointsConflictMetric(t *testing.T) {
	for _, recordType := range []string{RecordTypeCNAME, RecordTypeDNAME} {
		t.Run(recordType, func(t *testing.T) {
			before := testutil.ToFloat64(mergeConflictsTotal.CounterVec.WithLabelValues(recordType))
			MergeEndpoints([]*Endpoint{
				NewEndpoint("conflict.example.com", recordType, "first.example.com"),
				NewEndpoint("conflict.example.com", recordType, "second.example.com"),
			})
			after := testutil.ToFloat64(mergeConflictsTotal.CounterVec.WithLabelValues(recordType))
			assert.Equal(t, before+1, after)
		})
	}
}
