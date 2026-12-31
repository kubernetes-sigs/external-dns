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
	"unicode/utf8"

	dns "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/dns/armdns"
	privatedns "github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/privatedns/armprivatedns/v2"
)

// txtChunkSize is the maximum length of a TXT character-string (RFC 1035).
const txtChunkSize = 255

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

func splitTXTValue(value string) []*string {
	var chunks []*string
	for len(value) > txtChunkSize {
		n := txtChunkSize
		for n > txtChunkSize-utf8.UTFMax && !utf8.RuneStart(value[n]) {
			n--
		}
		chunks = append(chunks, new(value[:n]))
		value = value[n:]
	}
	return append(chunks, new(value))
}

func joinTXTValue(chunks []*string) string {
	var value strings.Builder
	for _, chunk := range chunks {
		if chunk != nil {
			value.WriteString(*chunk)
		}
	}
	return value.String()
}
