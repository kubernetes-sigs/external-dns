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
	"testing"

	dns "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
	privatedns "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/privatedns/armprivatedns/v2"

	"github.com/stretchr/testify/assert"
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

func Test_relativeRecordSetName(t *testing.T) {
	tests := []struct {
		name    string
		dnsName string
		zone    string
		want    string
	}{
		{name: "zone apex", dnsName: "example.com", zone: "example.com", want: "@"},
		{name: "subdomain", dnsName: "foo.example.com", zone: "example.com", want: "foo"},
		{name: "nested subdomain", dnsName: "a.b.example.com", zone: "example.com", want: "a.b"},
		{name: "case of ascii labels is kept", dnsName: "WWW.Example.com", zone: "example.com", want: "WWW"},
		{name: "underscore label", dnsName: "_acme-challenge.example.com", zone: "example.com", want: "_acme-challenge"},
		{name: "unicode apex of a punycode zone", dnsName: "bücher.example", zone: "xn--bcher-kva.example", want: "@"},
		{name: "unicode subdomain of a punycode zone", dnsName: "www.bücher.example", zone: "xn--bcher-kva.example", want: "www"},
		{name: "long subdomain of a punycode zone", dnsName: "verylongsubdomain.bücher.example", zone: "xn--bcher-kva.example", want: "verylongsubdomain"},
		{name: "punycode subdomain of a punycode zone", dnsName: "www.xn--bcher-kva.example", zone: "xn--bcher-kva.example", want: "www"},
		{name: "unicode label in the record name", dnsName: "café.example.com", zone: "example.com", want: "xn--caf-dma"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, relativeRecordSetName(tt.dnsName, tt.zone))
		})
	}
}
