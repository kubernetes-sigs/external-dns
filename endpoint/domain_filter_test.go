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

package endpoint

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type domainFilterTest struct {
	domainFilter          []string
	exclusions            []string
	domains               []string
	expected              bool
	expectedSerialization map[string][]string
}

type regexDomainFilterTest struct {
	regex                 *regexp.Regexp
	regexExclusion        *regexp.Regexp
	domains               []string
	expected              bool
	expectedSerialization map[string]string
}

var domainFilterTests = []domainFilterTest{
	{
		[]string{"google.com.", "exaring.de", "inovex.de"},
		[]string{},
		[]string{"google.com", "exaring.de", "inovex.de"},
		true,
		map[string][]string{
			"include": {"exaring.de", "google.com", "inovex.de"},
		},
	},
	{
		[]string{"google.com.", "exaring.de", "inovex.de"},
		[]string{},
		[]string{"google.com", "exaring.de", "inovex.de"},
		true,
		map[string][]string{
			"include": {"exaring.de", "google.com", "inovex.de"},
		},
	},
	{
		[]string{"google.com.", "exaring.de.", "inovex.de"},
		[]string{},
		[]string{"google.com", "exaring.de", "inovex.de"},
		true,
		map[string][]string{
			"include": {"exaring.de", "google.com", "inovex.de"},
		},
	},
	{
		[]string{"foo.org.      "},
		[]string{},
		[]string{"foo.org"},
		true,
		map[string][]string{
			"include": {"foo.org"},
		},
	},
	{
		[]string{"   foo.org"},
		[]string{},
		[]string{"foo.org"},
		true,
		map[string][]string{
			"include": {"foo.org"},
		},
	},
	{
		[]string{"foo.org."},
		[]string{},
		[]string{"foo.org"},
		true,
		map[string][]string{
			"include": {"foo.org"},
		},
	},
	{
		[]string{"foo.org."},
		[]string{},
		[]string{"baz.org"},
		false,
		map[string][]string{
			"include": {"foo.org"},
		},
	},
	{
		[]string{"baz.foo.org."},
		[]string{},
		[]string{"foo.org"},
		false,
		map[string][]string{
			"include": {"baz.foo.org"},
		},
	},
	{
		[]string{"", "foo.org."},
		[]string{},
		[]string{"foo.org"},
		true,
		map[string][]string{
			"include": {"foo.org"},
		},
	},
	{
		[]string{"", "foo.org."},
		[]string{},
		[]string{},
		true,
		map[string][]string{
			"include": {"foo.org"},
		},
	},
	{
		[]string{""},
		[]string{},
		[]string{"foo.org"},
		true,
		map[string][]string{},
	},
	{
		[]string{""},
		[]string{},
		[]string{},
		true,
		map[string][]string{},
	},
	{
		[]string{" "},
		[]string{},
		[]string{},
		true,
		map[string][]string{},
	},
	{
		[]string{"bar.sub.example.org"},
		[]string{},
		[]string{"foo.bar.sub.example.org"},
		true,
		map[string][]string{
			"include": {"bar.sub.example.org"},
		},
	},
	{
		[]string{"example.org"},
		[]string{},
		[]string{"anexample.org", "test.anexample.org"},
		false,
		map[string][]string{
			"include": {"example.org"},
		},
	},
	{
		[]string{".example.org"},
		[]string{},
		[]string{"anexample.org", "test.anexample.org"},
		false,
		map[string][]string{
			"include": {".example.org"},
		},
	},
	{
		[]string{".example.org"},
		[]string{},
		[]string{"example.org"},
		false,
		map[string][]string{
			"include": {".example.org"},
		},
	},
	{
		[]string{".example.org"},
		[]string{},
		[]string{"test.example.org"},
		true,
		map[string][]string{
			"include": {".example.org"},
		},
	},
	{
		[]string{"anexample.org"},
		[]string{},
		[]string{"example.org", "test.example.org"},
		false,
		map[string][]string{
			"include": {"anexample.org"},
		},
	},
	{
		[]string{".org"},
		[]string{},
		[]string{"example.org", "test.example.org", "foo.test.example.org"},
		true,
		map[string][]string{
			"include": {".org"},
		},
	},
	{
		[]string{"example.org"},
		[]string{"api.example.org"},
		[]string{"example.org", "test.example.org", "foo.test.example.org"},
		true,
		map[string][]string{
			"include": {"example.org"},
			"exclude": {"api.example.org"},
		},
	},
	{
		[]string{"example.org"},
		[]string{"api.example.org"},
		[]string{"foo.api.example.org", "api.example.org"},
		false,
		map[string][]string{
			"include": {"example.org"},
			"exclude": {"api.example.org"},
		},
	},
	{
		[]string{"   example.org. "},
		[]string{"   .api.example.org    "},
		[]string{"foo.api.example.org", "bar.baz.api.example.org."},
		false,
		map[string][]string{
			"include": {"example.org"},
			"exclude": {".api.example.org"},
		},
	},
	{
		[]string{"æøå.org"},
		[]string{"api.æøå.org"},
		[]string{"foo.api.æøå.org", "api.æøå.org"},
		false,
		map[string][]string{
			"include": {"æøå.org"},
			"exclude": {"api.æøå.org"},
		},
	},
	{
		[]string{"   æøå.org. "},
		[]string{"   .api.æøå.org    "},
		[]string{"foo.api.æøå.org", "bar.baz.api.æøå.org."},
		false,
		map[string][]string{
			"include": {"æøå.org"},
			"exclude": {".api.æøå.org"},
		},
	},
	{
		[]string{"example.org."},
		[]string{"api.example.org"},
		[]string{"dev-api.example.org", "qa-api.example.org"},
		true,
		map[string][]string{
			"include": {"example.org"},
			"exclude": {"api.example.org"},
		},
	},
	{
		[]string{"example.org."},
		[]string{"api.example.org"},
		[]string{"dev.api.example.org", "qa.api.example.org"},
		false,
		map[string][]string{
			"include": {"example.org"},
			"exclude": {"api.example.org"},
		},
	},
	{
		[]string{"example.org", "api.example.org"},
		[]string{"internal.api.example.org"},
		[]string{"foo.api.example.org"},
		true,
		map[string][]string{
			"include": {"api.example.org", "example.org"},
			"exclude": {"internal.api.example.org"},
		},
	},
	{
		[]string{"example.org", "api.example.org"},
		[]string{"internal.api.example.org"},
		[]string{"foo.internal.api.example.org"},
		false,
		map[string][]string{
			"include": {"api.example.org", "example.org"},
			"exclude": {"internal.api.example.org"},
		},
	},
	{
		[]string{"eXaMPle.ORG", "API.example.ORG"},
		[]string{"Foo-Bar.Example.Org"},
		[]string{"FoOoo.Api.Example.Org"},
		true,
		map[string][]string{
			"include": {"api.example.org", "example.org"},
			"exclude": {"foo-bar.example.org"},
		},
	},
	{
		[]string{"sTOnks📈.ORG", "API.xn--StonkS-u354e.ORG"},
		[]string{"Foo-Bar.stoNks📈.Org"},
		[]string{"FoOoo.Api.Stonks📈.Org"},
		true,
		map[string][]string{
			"include": {"api.stonks📈.org", "stonks📈.org"},
			"exclude": {"foo-bar.stonks📈.org"},
		},
	},
	{
		[]string{"eXaMPle.ORG", "API.example.ORG"},
		[]string{"api.example.org"},
		[]string{"foobar.Example.Org"},
		true,
		map[string][]string{
			"include": {"api.example.org", "example.org"},
			"exclude": {"api.example.org"},
		},
	},
	{
		[]string{"eXaMPle.ORG", "API.example.ORG"},
		[]string{"api.example.org"},
		[]string{"foobar.API.Example.Org"},
		false,
		map[string][]string{
			"include": {"api.example.org", "example.org"},
			"exclude": {"api.example.org"},
		},
	},
}

var regexDomainFilterTests = []regexDomainFilterTest{
	{
		regexp.MustCompile(`\.org$`),
		regexp.MustCompile(""),
		[]string{"foo.org", "bar.org", "foo.bar.org"},
		true,
		map[string]string{
			"regexInclude": "\\.org$",
		},
	},
	{
		regexp.MustCompile(`\.bar\.org$`),
		regexp.MustCompile(""),
		[]string{"foo.org", "bar.org", "example.com"},
		false,
		map[string]string{
			"regexInclude": "\\.bar\\.org$",
		},
	},
	{
		regexp.MustCompile(`(?:foo|bar)\.org$`),
		regexp.MustCompile(""),
		[]string{"foo.org", "bar.org", "example.foo.org", "example.bar.org", "a.example.foo.org", "a.example.bar.org"},
		true,
		map[string]string{
			"regexInclude": "(?:foo|bar)\\.org$",
		},
	},
	{
		regexp.MustCompile("(?:😍|🤩)\\.org$"),
		regexp.MustCompile(""),
		[]string{"😍.org", "xn--r28h.org", "🤩.org", "example.😍.org", "example.🤩.org", "a.example.xn--r28h.org", "a.example.🤩.org"},
		true,
		map[string]string{
			"regexInclude": "(?:😍|🤩)\\.org$",
		},
	},
	{
		regexp.MustCompile("(?:😍|🤩)\\.org$"),
		regexp.MustCompile("^example\\.(?:😍|🤩)\\.org$"),
		[]string{"example.😍.org", "example.🤩.org"},
		false,
		map[string]string{
			"regexInclude": "(?:😍|🤩)\\.org$",
			"regexExclude": "^example\\.(?:😍|🤩)\\.org$",
		},
	},
	{
		regexp.MustCompile("(?:foo|bar)\\.org$"),
		regexp.MustCompile("^example\\.(?:foo|bar)\\.org$"),
		[]string{"foo.org", "bar.org", "a.example.foo.org", "a.example.bar.org"},
		true,
		map[string]string{
			"regexInclude": `(?:foo|bar)\.org$`,
			"regexExclude": `^example\.(?:foo|bar)\.org$`,
		},
	},
	{
		regexp.MustCompile(`(?:foo|bar)\.org$`),
		regexp.MustCompile(`^example\.(?:foo|bar)\.org$`),
		[]string{"example.foo.org", "example.bar.org"},
		false,
		map[string]string{
			"regexInclude": "(?:foo|bar)\\.org$",
			"regexExclude": "^example\\.(?:foo|bar)\\.org$",
		},
	},
	{
		regexp.MustCompile(`(?:foo|bar)\.org$`),
		regexp.MustCompile(`^example\.(?:foo|bar)\.org$`),
		[]string{"foo.org", "bar.org", "a.example.foo.org", "a.example.bar.org"},
		true,
		map[string]string{
			"regexInclude": "(?:foo|bar)\\.org$",
			"regexExclude": "^example\\.(?:foo|bar)\\.org$",
		},
	},
	{
		// Test case: domain doesn't match include filter, also doesn't match exclusion
		// Should be REJECTED because it doesn't match the include filter
		regexp.MustCompile(`foo\.org$`),
		regexp.MustCompile(`^temp\.`),
		[]string{"bar.org", "example.com", "test.net"},
		false,
		map[string]string{
			"regexInclude": `foo\.org$`,
			"regexExclude": `^temp\.`,
		},
	},
	{
		// Test case: domain matches include filter, doesn't match exclusion
		// Should be ACCEPTED
		regexp.MustCompile(`\.prod\.example\.com$`),
		regexp.MustCompile(`^temp-`),
		[]string{"api.prod.example.com", "web.prod.example.com"},
		true,
		map[string]string{
			"regexInclude": `\.prod\.example\.com$`,
			"regexExclude": `^temp-`,
		},
	},
	{
		// Test case: domain matches both include and exclusion
		// Exclusion should take precedence - REJECTED
		regexp.MustCompile(`\.prod\.example\.com$`),
		regexp.MustCompile(`^temp-`),
		[]string{"temp-api.prod.example.com", "temp-web.prod.example.com"},
		false,
		map[string]string{
			"regexInclude": `\.prod\.example\.com$`,
			"regexExclude": `^temp-`,
		},
	},
	{
		// Test case: domain doesn't match include filter
		// Should be REJECTED even if exclusion doesn't match
		regexp.MustCompile(`\.staging\.example\.com$`),
		regexp.MustCompile(`^internal-`),
		[]string{"api.prod.example.com", "web.dev.example.com", "service.test.org"},
		false,
		map[string]string{
			"regexInclude": `\.staging\.example\.com$`,
			"regexExclude": `^internal-`,
		},
	},
}

func TestDomainFilterMatch(t *testing.T) {
	for i, tt := range domainFilterTests {
		if len(tt.exclusions) > 0 {
			t.Logf("NewDomainFilter() doesn't support exclusions - skipping test %+v", tt)
			continue
		}
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			domainFilter := NewDomainFilter(tt.domainFilter)

			assertSerializes(t, domainFilter, tt.expectedSerialization)
			deserialized := deserialize(t, map[string][]string{
				"include": tt.domainFilter,
			})

			for _, domain := range tt.domains {
				assert.Equal(t, tt.expected, domainFilter.Match(domain), "%v", domain)
				assert.Equal(t, tt.expected, domainFilter.Match(domain+"."), "%v", domain+".")

				assert.Equal(t, tt.expected, deserialized.Match(domain), "deserialized %v", domain)
				assert.Equal(t, tt.expected, deserialized.Match(domain+"."), "deserialized %v", domain+".")
			}
		})
	}
}

func TestDomainFilterWithExclusions(t *testing.T) {
	for i, tt := range domainFilterTests {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			if len(tt.exclusions) == 0 {
				tt.exclusions = append(tt.exclusions, "")
			}
			domainFilter := NewDomainFilterWithOptions(
				WithDomainFilter(tt.domainFilter),
				WithDomainExclude(tt.exclusions))

			assertSerializes(t, domainFilter, tt.expectedSerialization)
			deserialized := deserialize(t, map[string][]string{
				"include": tt.domainFilter,
				"exclude": tt.exclusions,
			})

			for _, domain := range tt.domains {
				assert.Equal(t, tt.expected, domainFilter.Match(domain), "%v", domain)
				assert.Equal(t, tt.expected, domainFilter.Match(domain+"."), "%v", domain+".")

				assert.Equal(t, tt.expected, deserialized.Match(domain), "deserialized %v", domain)
				assert.Equal(t, tt.expected, deserialized.Match(domain+"."), "deserialized %v", domain+".")
			}
		})
	}
}

func TestDomainFilterMatchWithEmptyFilter(t *testing.T) {
	for _, tt := range domainFilterTests {
		domainFilter := DomainFilter{}
		for i, domain := range tt.domains {
			assert.True(t, domainFilter.Match(domain), "should not fail: %v in test-case #%v", domain, i)
			assert.True(t, domainFilter.Match(domain+"."), "should not fail: %v in test-case #%v", domain+".", i)
		}
	}
}

func TestDomainFilterMatch_NilReceiver(t *testing.T) {
	// A nil *DomainFilter must match everything.
	assert.True(t, (*DomainFilter)(nil).Match("example.com"))
	assert.True(t, (*DomainFilter)(nil).Match(""))
}

func TestMatchAllDomainFilters(t *testing.T) {
	allow := NewDomainFilter([]string{"example.com"})
	deny := NewDomainFilter([]string{"other.com"})

	t.Run("empty filter list returns true", func(t *testing.T) {
		assert.True(t, MatchAllDomainFilters(nil).Match("example.com"))
	})
	t.Run("all filters pass returns true", func(t *testing.T) {
		assert.True(t, MatchAllDomainFilters{allow, allow}.Match("sub.example.com"))
	})
	t.Run("one filter fails returns false", func(t *testing.T) {
		assert.False(t, MatchAllDomainFilters{allow, deny}.Match("sub.example.com"))
	})
	t.Run("nil filter entry is skipped", func(t *testing.T) {
		assert.True(t, MatchAllDomainFilters{nil, allow}.Match("sub.example.com"))
	})
}

func TestNewDomainFilterWithExclusionsHandlesEmptyInputs(t *testing.T) {
	tests := []struct {
		name    string
		filters []string
		exclude []string
	}{
		{
			name:    "NilSlices",
			filters: nil,
			exclude: nil,
		},
		{
			name:    "EmptySlices",
			filters: []string{},
			exclude: []string{},
		},
		{
			name:    "WhitespaceOnly",
			filters: []string{" ", ""},
			exclude: []string{"", " "},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			domainFilter := NewDomainFilterWithOptions(WithDomainFilter(tt.filters), WithDomainExclude(tt.exclude))

			assert.False(t, domainFilter.IsConfigured())
			assert.Empty(t, domainFilter.Filters)
			assert.Empty(t, domainFilter.exclude)
			assert.True(t, domainFilter.Match("example.com"))
		})
	}
}

func TestRegexDomainFilter(t *testing.T) {
	for i, tt := range regexDomainFilterTests {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			domainFilter := NewDomainFilterWithOptions(
				WithRegexDomainFilter(tt.regex), WithRegexDomainExclude(tt.regexExclusion))

			assertSerializes(t, domainFilter, tt.expectedSerialization)
			deserialized := deserialize(t, map[string]string{
				"regexInclude": tt.regex.String(),
				"regexExclude": tt.regexExclusion.String(),
			})

			for _, domain := range tt.domains {
				assert.Equal(t, tt.expected, domainFilter.Match(domain), "%v", domain)
				assert.Equal(t, tt.expected, domainFilter.Match(domain+"."), "%v", domain+".")

				assert.Equal(t, tt.expected, deserialized.Match(domain), "deserialized %v", domain)
				assert.Equal(t, tt.expected, deserialized.Match(domain+"."), "deserialized %v", domain+".")
			}
		})
	}
}

func TestMatchRegex(t *testing.T) {
	for _, tt := range []struct {
		name   string
		regex  string
		excl   string
		domain string
		want   bool
	}{
		{
			name:   "inclusion matches",
			regex:  `\.org$`,
			domain: "foo.org",
			want:   true,
		},
		{
			name:   "inclusion does not match",
			regex:  `\.org$`,
			domain: "foo.com",
			want:   false,
		},
		{
			name:   "exclusion rejects domain",
			regex:  `\.org$`,
			excl:   `^excluded\.`,
			domain: "excluded.foo.org",
			want:   false,
		},
		{
			name:   "only exclusion set — domain not excluded is accepted",
			excl:   `^excluded\.`,
			domain: "allowed.example.com",
			want:   true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, matchRegex(regexp.MustCompile(tt.regex), regexp.MustCompile(tt.excl), tt.domain))
		})
	}
}

func TestPrepareFiltersStripsWhitespaceAndDotSuffix(t *testing.T) {
	for _, tt := range []struct {
		input  []string
		output []string
	}{
		{
			[]string{},
			nil,
		},
		{
			[]string{""},
			nil,
		},
		{
			[]string{" ", "   ", ""},
			nil,
		},
		{
			[]string{"  foo   ", "  bar. ", "baz.", "xn--bar-zna"},
			[]string{"foo", "bar", "baz", "øbar"},
		},
		{
			[]string{"foo.bar", "  foo.bar.  ", " foo.bar.baz ", " foo.bar.baz.  "},
			[]string{"foo.bar", "foo.bar", "foo.bar.baz", "foo.bar.baz"},
		},
	} {
		t.Run("test string", func(t *testing.T) {
			assert.Equal(t, tt.output, prepareFilters(tt.input))
		})
	}
}

func TestMatchFilterReturnsProperEmptyVal(t *testing.T) {
	emptyFilters := []string{}
	assert.True(t, matchFilter(emptyFilters, "somedomain.com", true))
	assert.False(t, matchFilter(emptyFilters, "somedomain.com", false))
}

func TestMatchFilter_EmptyStringInList(t *testing.T) {
	// An empty string entry inside a non-empty filter list is skipped;
	// subsequent valid entries are still evaluated.
	assert.True(t, matchFilter([]string{"", "example.com"}, "sub.example.com", true))
}

func TestDomainFilterIsConfigured(t *testing.T) {
	for i, tt := range []struct {
		filters  []string
		exclude  []string
		expected bool
	}{
		{
			[]string{""},
			[]string{""},
			false,
		},
		{
			[]string{"    "},
			[]string{"    "},
			false,
		},
		{
			[]string{"", ""},
			[]string{""},
			false,
		},
		{
			[]string{" . "},
			[]string{" . "},
			false,
		},
		{
			[]string{" notempty.com "},
			[]string{"  "},
			true,
		},
		{
			[]string{" notempty.com "},
			[]string{"  thisdoesntmatter.com "},
			true,
		},
		{
			[]string{""},
			[]string{"  thisdoesntmatter.com "},
			true,
		},
	} {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			df := NewDomainFilterWithExclusions(tt.filters, tt.exclude)
			assert.Equal(t, tt.expected, df.IsConfigured())
		})
	}
}

func TestRegexDomainFilterIsConfigured(t *testing.T) {
	for i, tt := range []struct {
		regex        string
		regexExclude string
		expected     bool
	}{
		{
			"",
			"",
			false,
		},
		{
			"(?:foo|bar)\\.org$",
			"",
			true,
		},
		{
			"",
			"\\.org$",
			true,
		},
		{
			"(?:foo|bar)\\.org$",
			"\\.org$",
			true,
		},
	} {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			df := NewDomainFilterWithOptions(
				WithRegexDomainFilter(regexp.MustCompile(tt.regex)),
				WithRegexDomainExclude(regexp.MustCompile(tt.regexExclude)))
			assert.Equal(t, tt.expected, df.IsConfigured())
		})
	}
}

func TestDomainFilterNilReceiver(t *testing.T) {
	t.Run("IsConfigured returns false", func(t *testing.T) {
		assert.False(t, (*DomainFilter)(nil).IsConfigured())
	})
	t.Run("MarshalJSON returns empty include/exclude", func(t *testing.T) {
		b, err := (*DomainFilter)(nil).MarshalJSON()
		require.NoError(t, err)
		assert.JSONEq(t, `{}`, string(b))
	})
	t.Run("MatchParent returns true", func(t *testing.T) {
		assert.True(t, (*DomainFilter)(nil).MatchParent("example.com"))
	})
}

func TestDomainFilterDeserializeError(t *testing.T) {
	for _, tt := range []struct {
		name          string
		serialized    map[string]any
		expectedError string
	}{
		{
			name: "invalid json",
			serialized: map[string]any{
				"include": 3,
			},
			expectedError: "json: cannot unmarshal number into Go struct field domainFilterSerde.include of type []string",
		},
		{
			name: "include and regexInclude",
			serialized: map[string]any{
				"include":      []string{"example.com"},
				"regexInclude": "example.com",
			},
			expectedError: "cannot have both domain list and regex",
		},
		{
			name: "exclude and regexInclude",
			serialized: map[string]any{
				"exclude":      []string{"example.com"},
				"regexInclude": "example.com",
			},
			expectedError: "cannot have both domain list and regex",
		},
		{
			name: "include and regexExclude",
			serialized: map[string]any{
				"include":      []string{"example.com"},
				"regexExclude": "example.com",
			},
			expectedError: "cannot have both domain list and regex",
		},
		{
			name: "exclude and regexExclude",
			serialized: map[string]any{
				"exclude":      []string{"example.com"},
				"regexExclude": "example.com",
			},
			expectedError: "cannot have both domain list and regex",
		},
		{
			name: "invalid regexInclude",
			serialized: map[string]any{
				"regexInclude": "*",
			},
			expectedError: "invalid regexInclude: error parsing regexp: missing argument to repetition operator: `*`",
		},
		{
			name: "invalid regexExclude",
			serialized: map[string]any{
				"regexExclude": "*",
			},
			expectedError: "invalid regexExclude: error parsing regexp: missing argument to repetition operator: `*`",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var deserialized DomainFilter
			toJson, err := json.Marshal(tt.serialized)
			require.NoError(t, err)
			err = json.Unmarshal(toJson, &deserialized)
			require.EqualError(t, err, tt.expectedError)
		})
	}
}

func TestDomainFilterMarshalDoesNotMutate(t *testing.T) {
	filter := NewDomainFilterWithExclusions(
		[]string{"b.example.com", "a.example.com"},
		[]string{"z.example.com", "y.example.com"},
	)

	assertSerializes(t, filter, map[string][]string{
		"include": {"a.example.com", "b.example.com"},
		"exclude": {"y.example.com", "z.example.com"},
	})

	assert.Equal(t, []string{"b.example.com", "a.example.com"}, filter.Filters, "marshaling must not reorder the filter")
	assert.Equal(t, []string{"z.example.com", "y.example.com"}, filter.exclude, "marshaling must not reorder the exclusions")
}

func TestDomainFilterMarshalConcurrentMatch(t *testing.T) {
	filter := NewDomainFilterWithExclusions(
		[]string{"b.example.com", "a.example.com"},
		[]string{"z.example.com", "y.example.com"},
	)

	var wg sync.WaitGroup
	for range 10 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if _, err := json.Marshal(filter); err != nil {
				t.Errorf("marshaling concurrently: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			_ = filter.Match("a.example.com")
		}()
	}
	wg.Wait()
}

func assertSerializes[T any](t *testing.T, domainFilter *DomainFilter, expectedSerialization map[string]T) {
	serialized, err := json.Marshal(domainFilter)
	require.NoError(t, err, "serializing")
	expected, err := json.Marshal(expectedSerialization)
	require.NoError(t, err)
	assert.JSONEq(t, string(expected), string(serialized), "json serialization")
}

func deserialize[T any](t *testing.T, serialized map[string]T) *DomainFilter {
	inJson, err := json.Marshal(serialized)
	require.NoError(t, err)
	var deserialized DomainFilter
	err = json.Unmarshal(inJson, &deserialized)
	require.NoError(t, err, "deserializing")

	return &deserialized
}

func TestDomainFilterMatchParent(t *testing.T) {
	parentMatchTests := []domainFilterTest{
		{
			[]string{"a.example.com."},
			[]string{},
			[]string{"example.com"},
			true,
			map[string][]string{
				"include": {"a.example.com"},
			},
		},
		{
			[]string{" a.example.com "},
			[]string{},
			[]string{"example.com"},
			true,
			map[string][]string{
				"include": {"a.example.com"},
			},
		},
		{
			[]string{""},
			[]string{},
			[]string{"example.com"},
			true,
			map[string][]string{},
		},
		{
			[]string{".a.example.com."},
			[]string{},
			[]string{"example.com"},
			false,
			map[string][]string{
				"include": {".a.example.com"},
			},
		},
		{
			[]string{"a.example.com.", "b.example.com"},
			[]string{},
			[]string{"example.com"},
			true,
			map[string][]string{
				"include": {"a.example.com", "b.example.com"},
			},
		},
		{
			[]string{"a.xn--c1yn36f.æøå.", "b.點看.xn--5cab8c", "c.點看.æøå"},
			[]string{},
			[]string{"xn--c1yn36f.xn--5cab8c"},
			true,
			map[string][]string{
				"include": {"a.點看.æøå", "b.點看.æøå", "c.點看.æøå"},
			},
		},
		{
			[]string{"punycode.xn--c1yn36f.local", "å.點看.local.", "ø.點看.local"},
			[]string{},
			[]string{"點看.local"},
			true,
			map[string][]string{
				"include": {"punycode.點看.local", "å.點看.local", "ø.點看.local"},
			},
		},
		{
			[]string{"a.example.com"},
			[]string{},
			[]string{"b.example.com"},
			false,
			map[string][]string{
				"include": {"a.example.com"},
			},
		},
		{
			[]string{"example.com"},
			[]string{},
			[]string{"example.com"},
			false,
			map[string][]string{
				"include": {"example.com"},
			},
		},
		{
			[]string{"example.com"},
			[]string{},
			[]string{"anexample.com"},
			false,
			map[string][]string{
				"include": {"example.com"},
			},
		},
		{
			[]string{""},
			[]string{},
			[]string{""},
			true,
			map[string][]string{},
		},
		{
			// exclusion filter rejects the domain
			[]string{"example.com"},
			[]string{"excluded.example.com"},
			[]string{"excluded.example.com"},
			false,
			map[string][]string{
				"include": {"example.com"},
				"exclude": {"excluded.example.com"},
			},
		},
	}
	for i, tt := range parentMatchTests {
		t.Run(fmt.Sprintf("%d", i), func(t *testing.T) {
			domainFilter := NewDomainFilterWithOptions(
				WithDomainFilter(tt.domainFilter), WithDomainExclude(tt.exclusions))

			assertSerializes(t, domainFilter, tt.expectedSerialization)
			deserialized := deserialize(t, map[string][]string{
				"include": tt.domainFilter,
				"exclude": tt.exclusions,
			})

			for _, domain := range tt.domains {
				assert.Equal(t, tt.expected, domainFilter.MatchParent(domain), "%v", domain)
				assert.Equal(t, tt.expected, domainFilter.MatchParent(domain+"."), "%v", domain+".")

				assert.Equal(t, tt.expected, deserialized.MatchParent(domain), "deserialized %v", domain)
				assert.Equal(t, tt.expected, deserialized.MatchParent(domain+"."), "deserialized %v", domain+".")
			}
		})
	}
}

func TestDomainFilterMatchParentRegex(t *testing.T) {
	for _, tt := range []struct {
		name           string
		regex          string
		regexExclusion string
		domain         string
		want           bool
	}{
		{
			name:   "inclusion regex matches parent of anchored name",
			regex:  `^a\.example\.com$`,
			domain: "example.com",
			want:   true,
		},
		{
			name:   "inclusion regex matches ancestor of anchored name",
			regex:  `^a\.example\.com$`,
			domain: "com",
			want:   true,
		},
		{
			name:   "inclusion regex rejects unrelated domain",
			regex:  `^a\.example\.com$`,
			domain: "unrelated.org",
			want:   false,
		},
		{
			name:   "inclusion regex does not treat the matching name as its own parent",
			regex:  `^a\.example\.com$`,
			domain: "a.example.com",
			want:   false,
		},
		{
			name:   "inclusion regex rejects sibling domain",
			regex:  `^a\.example\.com$`,
			domain: "b.example.com",
			want:   false,
		},
		{
			name:   "inclusion regex rejects child of the matching name",
			regex:  `^a\.example\.com$`,
			domain: "sub.a.example.com",
			want:   false,
		},
		{
			name:   "inclusion regex parent with trailing dot",
			regex:  `^a\.example\.com$`,
			domain: "example.com.",
			want:   true,
		},
		{
			name:   "inclusion regex parent is case-insensitive after normalization",
			regex:  `^a\.example\.com$`,
			domain: "Example.COM",
			want:   true,
		},
		{
			name:   "inclusion regex itself remains case-sensitive",
			regex:  `^A\.example\.com$`,
			domain: "example.com",
			want:   false,
		},
		{
			name:   "suffix inclusion regex matches parent zone",
			regex:  `\.example\.com$`,
			domain: "example.com",
			want:   true,
		},
		{
			name:   "suffix inclusion regex matches parent of nested zone",
			regex:  `\.example\.com$`,
			domain: "foo.example.com",
			want:   true,
		},
		{
			name:   "suffix inclusion regex rejects unrelated parent",
			regex:  `\.example\.com$`,
			domain: "example.org",
			want:   false,
		},
		{
			name:           "exclusion regex rejects excluded domain",
			regexExclusion: `^internal\.example\.com$`,
			domain:         "internal.example.com",
			want:           false,
		},
		{
			name:           "exclusion regex rejects excluded domain with trailing dot",
			regexExclusion: `^internal\.example\.com$`,
			domain:         "internal.example.com.",
			want:           false,
		},
		{
			name:           "exclusion-only regex accepts domain that is not excluded",
			regexExclusion: `^internal\.example\.com$`,
			domain:         "example.com",
			want:           true,
		},
		{
			name:           "exclusion-only regex accepts unrelated domain",
			regexExclusion: `^internal\.example\.com$`,
			domain:         "unrelated.org",
			want:           true,
		},
		{
			name:           "combined regex accepts parent of included name",
			regex:          `^a\.example\.com$`,
			regexExclusion: `^blocked\.example\.com$`,
			domain:         "example.com",
			want:           true,
		},
		{
			name:           "combined regex rejects excluded parent domain",
			regex:          `\.example\.com$`,
			regexExclusion: `^example\.com$`,
			domain:         "example.com",
			want:           false,
		},
		{
			name:           "combined regex rejects unrelated domain",
			regex:          `^a\.example\.com$`,
			regexExclusion: `^internal\.`,
			domain:         "unrelated.org",
			want:           false,
		},
		{
			name:           "combined regex rejects parent excluded by pattern",
			regex:          `\.prod\.example\.com$`,
			regexExclusion: `^example\.com$`,
			domain:         "example.com",
			want:           false,
		},
		{
			name:   "empty regex filters keep match-all parent behavior",
			domain: "example.com",
			want:   true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var include, exclude *regexp.Regexp
			if tt.regex != "" {
				include = regexp.MustCompile(tt.regex)
			}
			if tt.regexExclusion != "" {
				exclude = regexp.MustCompile(tt.regexExclusion)
			}

			var domainFilter *DomainFilter
			if tt.regex == "" && tt.regexExclusion == "" {
				domainFilter = NewDomainFilter(nil)
			} else {
				domainFilter = NewRegexDomainFilter(include, exclude)
			}

			assert.Equal(t, tt.want, domainFilter.MatchParent(tt.domain))

			if tt.regex == "" && tt.regexExclusion == "" {
				return
			}

			serialized := map[string]string{}
			if tt.regex != "" {
				serialized["regexInclude"] = tt.regex
			}
			if tt.regexExclusion != "" {
				serialized["regexExclude"] = tt.regexExclusion
			}
			deserialized := deserialize(t, serialized)
			assert.Equal(t, tt.want, deserialized.MatchParent(tt.domain), "deserialized")
		})
	}
}

func TestDomainFilterMatchParentPlainAndEmptyUnchanged(t *testing.T) {
	for _, tt := range []struct {
		name    string
		include []string
		exclude []string
		domain  string
		want    bool
	}{
		{
			name:    "plain include matches parent zone",
			include: []string{"a.example.com"},
			domain:  "example.com",
			want:    true,
		},
		{
			name:    "plain include rejects unrelated zone",
			include: []string{"a.example.com"},
			domain:  "unrelated.org",
			want:    false,
		},
		{
			name:    "plain include does not treat the filter domain as its own parent",
			include: []string{"example.com"},
			domain:  "example.com",
			want:    false,
		},
		{
			name:    "plain exclusion rejects excluded parent candidate",
			include: []string{"example.com"},
			exclude: []string{"excluded.example.com"},
			domain:  "excluded.example.com",
			want:    false,
		},
		{
			name:   "empty include list matches every parent candidate",
			domain: "example.com",
			want:   true,
		},
		{
			name:    "plain parent match ignores trailing dot",
			include: []string{"a.example.com"},
			domain:  "example.com.",
			want:    true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			domainFilter := NewDomainFilterWithExclusions(tt.include, tt.exclude)
			assert.Equal(t, tt.want, domainFilter.MatchParent(tt.domain))
		})
	}
}

func TestSimpleDomainFilterWithExclusion(t *testing.T) {
	test := []struct {
		domainFilter    []string
		exclusionFilter []string
		domains         []string
		want            []string
	}{
		{
			domainFilter:    []string{"ex.com"},
			exclusionFilter: []string{"subdomain.ex.com"},
			domains:         []string{"subdomain.ex.com", "ex.com", "subdomain.ex.com.", ".subdomain.ex.com", "one.subdomain.ex.com", "ex.com."},
			want:            []string{"ex.com", "ex.com."},
		},
		{
			domainFilter:    []string{"ex.com"},
			exclusionFilter: []string{},
			domains:         []string{"subdomain.ex.com", "ex.com", "subdomain.ex.com.", ".subdomain.ex.com", "one.subdomain.ex.com", "ex.com."},
			want:            []string{"subdomain.ex.com", "ex.com", "subdomain.ex.com.", ".subdomain.ex.com", "one.subdomain.ex.com", "ex.com."},
		},
		{
			domainFilter:    []string{"ex.com"},
			exclusionFilter: []string{"one.subdomain.ex.com"},
			domains:         []string{"subdomain.ex.com", "ex.com", "subdomain.ex.com.", ".subdomain.ex.com", "one.subdomain.ex.com", "ex.com."},
			want:            []string{"subdomain.ex.com", "ex.com", "subdomain.ex.com.", ".subdomain.ex.com", "ex.com."},
		},
		{
			domainFilter:    []string{"ex.com"},
			exclusionFilter: []string{".ex.com"},
			domains:         []string{"subdomain.ex.com", "ex.com", "subdomain.ex.com.", ".subdomain.ex.com", "one.subdomain.ex.com", "ex.com."},
			want:            []string{"ex.com", "ex.com."},
		},
	}

	for _, tt := range test {
		t.Run(fmt.Sprintf("include:%s-exclude:%s", strings.Join(tt.domainFilter, "_"), strings.Join(tt.exclusionFilter, "_")), func(t *testing.T) {
			domainFilter := NewDomainFilterWithOptions(
				WithDomainFilter(tt.domainFilter), WithDomainExclude(tt.exclusionFilter))
			var got []string
			for _, domain := range tt.domains {
				if domainFilter.Match(domain) {
					got = append(got, domain)
				}
			}
			assert.Len(t, tt.want, len(got))
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDomainFilterNormalizeDomain(t *testing.T) {
	records := []struct {
		dnsName string
		expect  string
	}{
		{
			"3AAAA.FOO.BAR.COM",
			"3aaaa.foo.bar.com",
		},
		{
			"example.foo.com.",
			"example.foo.com",
		},
		{
			"example123.foo.com",
			"example123.foo.com",
		},
		{
			"foo.com.",
			"foo.com",
		},
		{
			"foo123.COM",
			"foo123.com",
		},
		{
			"my-exaMple3.FOO.BAR.COM",
			"my-example3.foo.bar.com",
		},
		{
			"my-example1214.FOO-1235.BAR-foo.COM",
			"my-example1214.foo-1235.bar-foo.com",
		},
		{
			"my-example-my-example-1214.FOO-1235.BAR-foo.COM",
			"my-example-my-example-1214.foo-1235.bar-foo.com",
		},
		{
			"xn--c1yn36f.org.",
			"點看.org",
		},
		{
			"xn--nordic--w1a.xn--xn--kItty-pd34d-hn01b3542b.com",
			"nordic-ø.xn--kitty-點看pd34d.com",
		},
		{
			"xn--nordic--w1a.xn--kItty-pd34d.com",
			"nordic-ø.kitty😸.com",
		},
		{
			"nordic-ø.kitty😸.COM",
			"nordic-ø.kitty😸.com",
		},
		{
			"xn--nordic--w1a.kiTTy😸.com.",
			"nordic-ø.kitty😸.com",
		},
	}
	for _, r := range records {
		gotName := normalizeDomain(r.dnsName)
		assert.Equal(t, r.expect, gotName)
	}
}

func TestMatchTargetFilterReturnsProperEmptyVal(t *testing.T) {
	var emptyFilters []string
	assert.True(t, matchFilter(emptyFilters, "sometarget.com", true))
	assert.False(t, matchFilter(emptyFilters, "sometarget.com", false))
}

func TestNewDomainFilterFromConfig(t *testing.T) {
	tests := []struct {
		name                 string
		domainFilter         []string
		domainExclude        []string
		regexDomainFilter    *regexp.Regexp
		regexDomainExclusion *regexp.Regexp
		expectedDomainFilter *DomainFilter
		isConfigured         bool
		matchDomain          string
		expectMatch          bool
	}{
		{
			name:                 "RegexDomainFilter with non regex filters ignored",
			regexDomainFilter:    regexp.MustCompile(`example\.com`),
			regexDomainExclusion: regexp.MustCompile(`excluded\.example\.com`),
			domainFilter:         []string{"example.com"},
			domainExclude:        []string{"excluded.example.com"},
			expectedDomainFilter: NewRegexDomainFilter(regexp.MustCompile(`example\.com`), regexp.MustCompile(`excluded\.example\.com`)),
			isConfigured:         true,
		},
		{
			name:                 "RegexDomainWithoutExclusionFilter and domainExclude is ignored",
			regexDomainFilter:    regexp.MustCompile(`example\.com`),
			domainExclude:        []string{"excluded.example.com"},
			expectedDomainFilter: NewRegexDomainFilter(regexp.MustCompile(`example\.com`), nil),
			isConfigured:         true,
		},
		{
			name:                 "DomainFilterWithExclusions",
			regexDomainFilter:    regexp.MustCompile(``),
			domainFilter:         []string{"example.com"},
			domainExclude:        []string{"excluded.example.com"},
			expectedDomainFilter: NewDomainFilterWithExclusions([]string{"example.com"}, []string{"excluded.example.com"}),
			isConfigured:         true,
		},
		{
			name:                 "DomainFilterWithExclusionsOnly",
			domainExclude:        []string{"excluded.example.com"},
			expectedDomainFilter: NewDomainFilterWithExclusions([]string{}, []string{"excluded.example.com"}),
			isConfigured:         true,
		},
		{
			name:                 "EmptyDomainFilter",
			domainFilter:         []string{},
			domainExclude:        []string{},
			expectedDomainFilter: NewDomainFilterWithExclusions([]string{}, []string{}),
			isConfigured:         false,
		},
		{
			name:                 "RegexDomainExclusionWithoutRegexFilter",
			regexDomainExclusion: regexp.MustCompile(`test-v1\.3\.example-test\.in`),
			expectedDomainFilter: NewRegexDomainFilter(nil, regexp.MustCompile(`test-v1\.3\.example-test\.in`)),
			isConfigured:         true,
			matchDomain:          "test-v1.3.example-test.in",
			expectMatch:          false,
		},
		{
			name:                 "RegexDomainFilterWithMultipleDomains",
			regexDomainFilter:    regexp.MustCompile(`(example\.com|test\.org)`),
			expectedDomainFilter: NewRegexDomainFilter(regexp.MustCompile(`(example\.com|test\.org)`), nil),
			isConfigured:         true,
			matchDomain:          "api.example.com",
			expectMatch:          true,
		},
		{
			name:                 "RegexDomainFilterWithWildcardPattern",
			regexDomainFilter:    regexp.MustCompile(`.*\.staging\..*`),
			expectedDomainFilter: NewRegexDomainFilter(regexp.MustCompile(`.*\.staging\..*`), nil),
			isConfigured:         true,
			matchDomain:          "app.staging.example.com",
			expectMatch:          true,
		},
		{
			name:                 "RegexDomainExclusionWithComplexPattern",
			regexDomainExclusion: regexp.MustCompile(`^(internal|private)-.*\.example\.com$`),
			expectedDomainFilter: NewRegexDomainFilter(nil, regexp.MustCompile(`^(internal|private)-.*\.example\.com$`)),
			isConfigured:         true,
			matchDomain:          "internal-service.example.com",
			expectMatch:          false,
		},
		{
			name:                 "RegexFilterAndExclusionBothPresent",
			regexDomainFilter:    regexp.MustCompile(`.*\.prod\..*`),
			regexDomainExclusion: regexp.MustCompile(`temp-.*\.prod\..*`),
			expectedDomainFilter: NewRegexDomainFilter(regexp.MustCompile(`.*\.prod\..*`), regexp.MustCompile(`temp-.*\.prod\..*`)),
			isConfigured:         true,
			matchDomain:          "temp-api.prod.example.com",
			expectMatch:          false,
		},
		{
			name:                 "RegexWithEscapedSpecialChars",
			regexDomainFilter:    regexp.MustCompile(`test\-api\.v\d+\.example\.com`),
			expectedDomainFilter: NewRegexDomainFilter(regexp.MustCompile(`test\-api\.v\d+\.example\.com`), nil),
			isConfigured:         true,
			matchDomain:          "test-api.v2.example.com",
			expectMatch:          true,
		},
		{
			name:                 "RegexExclusionWithNumericPattern",
			regexDomainExclusion: regexp.MustCompile(`\d{3,}-temp\..*`),
			expectedDomainFilter: NewRegexDomainFilter(nil, regexp.MustCompile(`\d{3,}-temp\..*`)),
			isConfigured:         true,
			matchDomain:          "123-temp.example.com",
			expectMatch:          false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filter := NewDomainFilterWithOptions(
				WithDomainFilter(tt.domainFilter),
				WithDomainExclude(tt.domainExclude),
				WithRegexDomainFilter(tt.regexDomainFilter),
				WithRegexDomainExclude(tt.regexDomainExclusion))

			assert.Equal(t, tt.isConfigured, filter.IsConfigured())
			assert.Equal(t, tt.expectedDomainFilter, filter)
			if tt.matchDomain != "" {
				assert.Equal(t, tt.expectMatch, filter.Match(tt.matchDomain))
			}
		})
	}
}

func TestRegexDomainFilterZoneNames(t *testing.T) {
	const (
		rootZone       = "test.com"
		usEast1Zone    = "us-east-1.test.com"
		euCentral1Zone = "eu-central-1.test.com"
		globalZone     = "global.test.com"
		wwwUsEast1     = "www.us-east-1.test.com"
		wwwEuCentral1  = "www.eu-central-1.test.com"
		wwwRoot        = "www.test.com"
	)

	tests := []struct {
		name       string
		regex      string
		domains    []string
		assertions func(t *testing.T, domain string, matched bool)
	}{
		{
			name:    `^[\w-]+\.us-east-1\.test\.com$: + requires label prefix, matches records under us-east-1.test.com`,
			regex:   `^[\w-]+\.us-east-1\.test\.com$`,
			domains: []string{wwwUsEast1},
			assertions: func(t *testing.T, domain string, matched bool) {
				assert.True(t, matched, domain)
			},
		},
		{
			name:    `^[\w-]+\.us-east-1\.test\.com$: + excludes zone apex and all non-us-east-1 domains`,
			regex:   `^[\w-]+\.us-east-1\.test\.com$`,
			domains: []string{usEast1Zone, rootZone, euCentral1Zone, globalZone, wwwRoot, wwwEuCentral1},
			assertions: func(t *testing.T, domain string, matched bool) {
				assert.False(t, matched, domain)
			},
		},
		{
			name:    `^([\w-]+\.)*us-east-1\.test\.com$: * makes label prefix optional, matches zone apex and records`,
			regex:   `^([\w-]+\.)*us-east-1\.test\.com$`,
			domains: []string{usEast1Zone, wwwUsEast1},
			assertions: func(t *testing.T, domain string, matched bool) {
				assert.True(t, matched, domain)
			},
		},
		{
			name:    `^([\w-]+\.)*us-east-1\.test\.com$: does not match root zone, other regions, or global`,
			regex:   `^([\w-]+\.)*us-east-1\.test\.com$`,
			domains: []string{rootZone, euCentral1Zone, globalZone, wwwRoot, wwwEuCentral1},
			assertions: func(t *testing.T, domain string, matched bool) {
				assert.False(t, matched, domain)
			},
		},
		{
			name:    `^[\w-]+\.(us-east-1|eu-central-1)\.test\.com$: + matches records under both regions`,
			regex:   `^[\w-]+\.(us-east-1|eu-central-1)\.test\.com$`,
			domains: []string{wwwUsEast1, wwwEuCentral1},
			assertions: func(t *testing.T, domain string, matched bool) {
				assert.True(t, matched, domain)
			},
		},
		{
			name:    `^[\w-]+\.(us-east-1|eu-central-1)\.test\.com$: + excludes both regional zone apexes`,
			regex:   `^[\w-]+\.(us-east-1|eu-central-1)\.test\.com$`,
			domains: []string{usEast1Zone, euCentral1Zone, rootZone, globalZone, wwwRoot},
			assertions: func(t *testing.T, domain string, matched bool) {
				assert.False(t, matched, domain)
			},
		},
		{
			name:    `^([\w-]+\.)*(?:us-east-1|eu-central-1)\.test\.com$: * matches zone apexes and records for both regions`,
			regex:   `^([\w-]+\.)*(?:us-east-1|eu-central-1)\.test\.com$`,
			domains: []string{usEast1Zone, euCentral1Zone, wwwUsEast1, wwwEuCentral1},
			assertions: func(t *testing.T, domain string, matched bool) {
				assert.True(t, matched, domain)
			},
		},
		{
			name:    `^([\w-]+\.)*(?:us-east-1|eu-central-1)\.test\.com$: does not match root zone, global, or root record`,
			regex:   `^([\w-]+\.)*(?:us-east-1|eu-central-1)\.test\.com$`,
			domains: []string{rootZone, globalZone, wwwRoot},
			assertions: func(t *testing.T, domain string, matched bool) {
				assert.False(t, matched, domain)
			},
		},
		{
			name:    `^www\.us-east-1\.test\.com$: exact record match, matches www.us-east-1.test.com only`,
			regex:   `^www\.us-east-1\.test\.com$`,
			domains: []string{wwwUsEast1},
			assertions: func(t *testing.T, domain string, matched bool) {
				assert.True(t, matched, domain)
			},
		},
		{
			name:    `^www\.us-east-1\.test\.com$: does not match zone apexes or other records`,
			regex:   `^www\.us-east-1\.test\.com$`,
			domains: []string{rootZone, usEast1Zone, euCentral1Zone, wwwRoot, wwwEuCentral1},
			assertions: func(t *testing.T, domain string, matched bool) {
				assert.False(t, matched, domain)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			df := NewRegexDomainFilter(regexp.MustCompile(tt.regex), nil)
			for _, domain := range tt.domains {
				tt.assertions(t, domain, df.Match(domain))
				tt.assertions(t, domain+".", df.Match(domain+"."))
			}
		})
	}
}
