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

//nolint:staticcheck // Required due to the current dependency on a deprecated version of azure-sdk-for-go
package azure

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	dns "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
	privatedns "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/privatedns/armprivatedns/v2"

	"sigs.k8s.io/external-dns/internal/idna"
)

// relativeRecordSetName returns the name of dnsName relative to zone, as Azure
// expects it in a record set name, with "@" for the zone apex.
//
// Azure lists internationalized zones by their ASCII (punycode) name, while an
// endpoint can carry the Unicode form of the same hostname, so both are compared
// in ASCII form. Labels that are already ASCII are left as they are.
func relativeRecordSetName(dnsName, zone string) string {
	name := asciiLabels(dnsName)
	zone = asciiLabels(zone)
	if strings.EqualFold(name, zone) {
		return "@"
	}
	if suffix := "." + zone; len(name) > len(suffix) && strings.EqualFold(name[len(name)-len(suffix):], suffix) {
		return name[:len(name)-len(suffix)]
	}
	return name
}

// asciiLabels converts each label of name that contains non-ASCII characters
// to its punycode form.
func asciiLabels(name string) string {
	labels := strings.Split(name, ".")
	for i, label := range labels {
		if strings.IndexFunc(label, func(r rune) bool { return r > unicode.MaxASCII }) < 0 {
			continue
		}
		if converted, err := idna.Profile.ToASCII(label); err == nil {
			labels[i] = converted
		}
	}
	return strings.Join(labels, ".")
}

// Helper function (shared with test code)
func parseMxTarget[T dns.MxRecord | privatedns.MxRecord](mxTarget string) (T, error) {
	targetParts := strings.SplitN(mxTarget, " ", 2)
	if len(targetParts) != 2 {
		return T{}, fmt.Errorf("mx target needs to be of form '10 example.com'")
	}

	preferenceRaw, exchange := targetParts[0], targetParts[1]
	preference, err := strconv.ParseInt(preferenceRaw, 10, 32)
	if err != nil {
		return T{}, fmt.Errorf("invalid preference specified")
	}

	return T{
		Preference: new(int32(preference)),
		Exchange:   new(exchange),
	}, nil
}
