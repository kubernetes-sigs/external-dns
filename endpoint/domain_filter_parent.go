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
	"regexp"
	"regexp/syntax"
	"unicode"
)

func regexFilterConfigured(regex, regexExclusion *regexp.Regexp) bool {
	return (regex != nil && regex.String() != "") || (regexExclusion != nil && regexExclusion.String() != "")
}

// matchRegexParent applies regex inclusion/exclusion to parent-zone matching.
// Exclusion of the candidate domain rejects it. An exclusion-only filter accepts
// every domain that is not excluded, matching empty plain include lists.
// An inclusion regex accepts the domain when some proper subdomain can match it.
func matchRegexParent(regex, regexExclusion *regexp.Regexp, domain string) bool {
	strippedDomain := normalizeDomain(domain)

	if regexExclusion != nil && regexExclusion.String() != "" && regexExclusion.MatchString(strippedDomain) {
		return false
	}
	if regex == nil || regex.String() == "" {
		return true
	}
	return regexMatchesProperSubdomain(regex, strippedDomain)
}

// regexMatchesProperSubdomain reports whether re can match at least one proper
// subdomain of parent. Matching uses the same unanchored MatchString semantics
// as DomainFilter.Match, applied to names in normalized form.
func regexMatchesProperSubdomain(re *regexp.Regexp, parent string) bool {
	if re == nil || re.String() == "" || parent == "" {
		return false
	}
	return regexMatchesSuffix(re.String(), []rune("."+parent))
}

type regexParentState struct {
	pc      uint32
	suf     int
	atBegin bool
	started bool
	matched bool
}

// regexMatchesSuffix reports whether pattern can match a normalized name that
// ends with suffix. It searches the product of the regex NFA and a suffix
// automaton, which is enough to decide parenthood without enumerating names.
func regexMatchesSuffix(pattern string, suffix []rune) bool {
	prog, ok := compileRegexProg(pattern)
	if !ok {
		return false
	}

	alphabet := candidateAlphabet(prog, suffix)
	runes := candidateRunes(alphabet, otherRune(alphabet))

	start := regexParentState{atBegin: true}
	seen := map[regexParentState]struct{}{}
	queue := []regexParentState{start}

	for len(queue) > 0 {
		st := queue[0]
		queue = queue[1:]
		if _, exists := seen[st]; exists {
			continue
		}
		seen[st] = struct{}{}

		endMatch, midMatch := regexParentMatchFlags(prog, st)
		if endMatch && st.suf == len(suffix) {
			return true
		}

		for _, next := range nextRegexParentStates(prog, st, suffix, runes, midMatch) {
			if _, exists := seen[next]; !exists {
				queue = append(queue, next)
			}
		}
	}
	return false
}

func compileRegexProg(pattern string) (*syntax.Prog, bool) {
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, false
	}
	prog, err := syntax.Compile(parsed.Simplify())
	if err != nil {
		return nil, false
	}
	return prog, true
}

func regexParentMatchFlags(prog *syntax.Prog, st regexParentState) (bool, bool) {
	endMatch := st.matched
	midMatch := st.matched
	if st.matched && !st.started {
		return endMatch, midMatch
	}
	pc := st.pc
	if !st.started {
		pc = uint32(prog.Start)
	}
	if reachesRegexMatch(prog, pc, st.atBegin, true) {
		endMatch = true
	}
	if reachesRegexMatch(prog, pc, st.atBegin, false) {
		midMatch = true
	}
	return endMatch, midMatch
}

func nextRegexParentStates(prog *syntax.Prog, st regexParentState, suffix []rune, runes []rune, midMatch bool) []regexParentState {
	var out []regexParentState
	if midMatch {
		out = append(out, consumeParentRunes(st.suf, suffix, runes, true)...)
	}
	if !st.started {
		out = append(out, regexParentState{pc: uint32(prog.Start), suf: st.suf, atBegin: st.atBegin, started: true, matched: st.matched})
		out = append(out, consumeParentRunes(st.suf, suffix, runes, st.matched)...)
		return out
	}
	return append(out, regexRuneTransitions(prog, st, suffix, runes)...)
}

func consumeParentRunes(suf int, suffix []rune, runes []rune, matched bool) []regexParentState {
	out := make([]regexParentState, 0, len(runes))
	for _, r := range runes {
		out = append(out, regexParentState{suf: nextSuffixState(suffix, suf, r), matched: matched})
	}
	return out
}

func regexRuneTransitions(prog *syntax.Prog, st regexParentState, suffix []rune, runes []rune) []regexParentState {
	var out []regexParentState
	seenPC := map[uint32]struct{}{}
	var walk func(pc uint32)
	walk = func(pc uint32) {
		if _, exists := seenPC[pc]; exists {
			return
		}
		seenPC[pc] = struct{}{}
		inst := prog.Inst[pc]
		switch inst.Op {
		case syntax.InstAlt, syntax.InstAltMatch:
			walk(inst.Out)
			walk(inst.Arg)
		case syntax.InstNop, syntax.InstCapture:
			walk(inst.Out)
		case syntax.InstEmptyWidth:
			if emptyWidthOK(syntax.EmptyOp(inst.Arg), st.atBegin, false) {
				walk(inst.Out)
			}
		case syntax.InstRune, syntax.InstRune1, syntax.InstRuneAny, syntax.InstRuneAnyNotNL:
			out = append(out, instRuneTransitions(inst, st, suffix, runes)...)
		}
	}
	walk(st.pc)
	return out
}

func instRuneTransitions(inst syntax.Inst, st regexParentState, suffix []rune, runes []rune) []regexParentState {
	var out []regexParentState
	for _, r := range runes {
		if !instConsumesRune(inst, r) {
			continue
		}
		out = append(out, regexParentState{
			pc:      inst.Out,
			suf:     nextSuffixState(suffix, st.suf, r),
			started: true,
			matched: st.matched,
		})
	}
	return out
}

func instConsumesRune(inst syntax.Inst, r rune) bool {
	switch inst.Op {
	case syntax.InstRune:
		return inst.MatchRune(r)
	case syntax.InstRune1:
		return len(inst.Rune) > 0 && r == inst.Rune[0]
	case syntax.InstRuneAny:
		return true
	case syntax.InstRuneAnyNotNL:
		return r != '\n'
	default:
		return false
	}
}

func reachesRegexMatch(prog *syntax.Prog, pc uint32, atBegin, atEnd bool) bool {
	seen := map[uint32]struct{}{}
	var walk func(pc uint32) bool
	walk = func(pc uint32) bool {
		if _, exists := seen[pc]; exists {
			return false
		}
		seen[pc] = struct{}{}
		inst := prog.Inst[pc]
		switch inst.Op {
		case syntax.InstMatch:
			return true
		case syntax.InstAlt, syntax.InstAltMatch:
			return walk(inst.Out) || walk(inst.Arg)
		case syntax.InstNop, syntax.InstCapture:
			return walk(inst.Out)
		case syntax.InstEmptyWidth:
			return emptyWidthOK(syntax.EmptyOp(inst.Arg), atBegin, atEnd) && walk(inst.Out)
		default:
			return false
		}
	}
	return walk(pc)
}

func emptyWidthOK(op syntax.EmptyOp, atBegin, atEnd bool) bool {
	if op&syntax.EmptyBeginText != 0 && !atBegin {
		return false
	}
	if op&syntax.EmptyBeginLine != 0 && !atBegin {
		return false
	}
	if op&syntax.EmptyEndText != 0 && !atEnd {
		return false
	}
	if op&syntax.EmptyEndLine != 0 && !atEnd {
		return false
	}
	return true
}

func candidateAlphabet(prog *syntax.Prog, suffix []rune) map[rune]struct{} {
	alphabet := map[rune]struct{}{}
	add := func(r rune) {
		alphabet[unicode.ToLower(r)] = struct{}{}
	}
	for _, r := range suffix {
		add(r)
	}
	for _, inst := range prog.Inst {
		addInstRunes(alphabet, inst)
	}
	return alphabet
}

func addInstRunes(alphabet map[rune]struct{}, inst syntax.Inst) {
	add := func(r rune) {
		alphabet[unicode.ToLower(r)] = struct{}{}
	}
	switch inst.Op {
	case syntax.InstRune1:
		if len(inst.Rune) > 0 {
			add(inst.Rune[0])
		}
	case syntax.InstRune:
		if len(inst.Rune) == 1 {
			add(inst.Rune[0])
			if syntax.Flags(inst.Arg)&syntax.FoldCase != 0 {
				for folded := unicode.SimpleFold(inst.Rune[0]); folded != inst.Rune[0]; folded = unicode.SimpleFold(folded) {
					add(folded)
				}
			}
			return
		}
		for i := 0; i+1 < len(inst.Rune); i += 2 {
			add(inst.Rune[i])
		}
	}
}

func candidateRunes(alphabet map[rune]struct{}, other rune) []rune {
	out := make([]rune, 0, len(alphabet)+1)
	for r := range alphabet {
		out = append(out, r)
	}
	return append(out, other)
}

func otherRune(alphabet map[rune]struct{}) rune {
	for r := rune('a'); r <= 'z'; r++ {
		if _, exists := alphabet[r]; !exists {
			return r
		}
	}
	for r := rune('0'); r <= '9'; r++ {
		if _, exists := alphabet[r]; !exists {
			return r
		}
	}
	return '-'
}

func nextSuffixState(suffix []rune, state int, r rune) int {
	matched := append([]rune{}, suffix[:state]...)
	matched = append(matched, r)
	limit := state + 1
	if limit > len(suffix) {
		limit = len(suffix)
	}
	for n := limit; n > 0; n-- {
		if len(matched) >= n && runesEqual(matched[len(matched)-n:], suffix[:n]) {
			return n
		}
	}
	return 0
}

func runesEqual(a, b []rune) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
