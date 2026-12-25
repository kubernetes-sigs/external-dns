/*
Copyright 2017 The Kubernetes Authors.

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

package azure

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	dns "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
	privatedns "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/privatedns/armprivatedns/v2"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sigs.k8s.io/external-dns/endpoint"
)

func Test_parseMxTarget(t *testing.T) {
	type testCase[T interface {
		dns.MxRecord | privatedns.MxRecord
	}] struct {
		name    string
		args    string
		want    T
		wantErr assert.ErrorAssertionFunc
	}

	tests := []testCase[dns.MxRecord]{
		{
			name: "valid mx target",
			args: "10 example.com",
			want: dns.MxRecord{
				Preference: new(int32(10)),
				Exchange:   new("example.com"),
			},
			wantErr: assert.NoError,
		},
		{
			name: "valid mx target with a subdomain",
			args: "99 foo-bar.example.com",
			want: dns.MxRecord{
				Preference: new(int32(99)),
				Exchange:   new("foo-bar.example.com"),
			},
			wantErr: assert.NoError,
		},
		{
			name:    "invalid mx target with misplaced preference and exchange",
			args:    "example.com 10",
			want:    dns.MxRecord{},
			wantErr: assert.Error,
		},
		{
			name:    "invalid mx target without preference",
			args:    "example.com",
			want:    dns.MxRecord{},
			wantErr: assert.Error,
		},
		{
			name:    "invalid mx target with non numeric preference",
			args:    "aa example.com",
			want:    dns.MxRecord{},
			wantErr: assert.Error,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseMxTarget[dns.MxRecord](tt.args)
			if !tt.wantErr(t, err, fmt.Sprintf("parseMxTarget(%v)", tt.args)) {
				return
			}
			assert.Equalf(t, tt.want, got, "parseMxTarget(%v)", tt.args)
		})
	}
}

func Test_splitTXTValue(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  []int
	}{
		{name: "empty", value: "", want: []int{0}},
		{name: "short", value: strings.Repeat("a", 40), want: []int{40}},
		{name: "exactly one string", value: strings.Repeat("a", 255), want: []int{255}},
		{name: "one octet over", value: strings.Repeat("a", 256), want: []int{255, 1}},
		{name: "two strings", value: strings.Repeat("a", 410), want: []int{255, 155}},
		{name: "exactly two strings", value: strings.Repeat("a", 510), want: []int{255, 255}},
		{name: "several strings", value: strings.Repeat("a", 1300), want: []int{255, 255, 255, 255, 255, 25}},
		{name: "multi-byte character at the boundary", value: strings.Repeat("a", 254) + "é", want: []int{254, 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			chunks := splitTXTValue(tt.value)
			lengths := make([]int, len(chunks))
			for i, chunk := range chunks {
				require.NotNil(t, chunk)
				assert.True(t, utf8.ValidString(*chunk))
				lengths[i] = len(*chunk)
			}
			assert.Equal(t, tt.want, lengths)
			assert.Equal(t, tt.value, joinTXTValue(chunks))
		})
	}
}

func Test_joinTXTValue(t *testing.T) {
	assert.Empty(t, joinTXTValue(nil))
	assert.Equal(t, "ab", joinTXTValue([]*string{new("a"), nil, new("b")}))
}

func Test_longTXTValueRoundTrip(t *testing.T) {
	value := "v=DKIM1; k=rsa; p=" + strings.Repeat("A", 392)
	ep := endpoint.NewEndpointWithTTL("selector._domainkey.example.com", endpoint.RecordTypeTXT, 3600, value)

	t.Run("public zone", func(t *testing.T) {
		recordSet, err := (&AzureProvider{}).newRecordSet(ep)
		require.NoError(t, err)
		require.Len(t, recordSet.Properties.TxtRecords, 1)
		require.Len(t, recordSet.Properties.TxtRecords[0].Value, 2)
		assert.Equal(t, []string{value}, extractAzureTargets(&recordSet))
	})

	t.Run("private zone", func(t *testing.T) {
		recordSet, err := (&AzurePrivateDNSProvider{}).newRecordSet(ep)
		require.NoError(t, err)
		require.Len(t, recordSet.Properties.TxtRecords, 1)
		require.Len(t, recordSet.Properties.TxtRecords[0].Value, 2)
		assert.Equal(t, []string{value}, extractAzurePrivateDNSTargets(&recordSet))
	})
}
