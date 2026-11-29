// Package rewrite applies path and identifier substitutions to session data
// while keeping JSON valid. It records every substitution it makes so the
// dashboard can preview a migration before it is applied.
package rewrite

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/model"
)

// Rule is one literal substitution.
type Rule struct {
	From string
	To   string
	Kind string // label used when reporting changes
	// Bounded rules only match when the next character cannot continue a
	// path component, so "/a/proj" does not rewrite "/a/project".
	Bounded bool
}

// Rewriter applies a set of rules, longest match first, and tallies changes.
type Rewriter struct {
	rules   []Rule
	tally   map[string]*model.Change
	order   []string
	enabled bool

	safe int8 // 0 unknown, 1 json-safe, 2 not

	tokRe   *regexp.Regexp
	tokMap  map[string]string
	tokKind map[string]string
}

// SetTokens adds identifier substitutions resolved by map lookup: every match
// of re found in tokMap is replaced. This scales to thousands of ids, unlike
// literal rules.
func (rw *Rewriter) SetTokens(re *regexp.Regexp, tokMap map[string]string, kindOf func(string) string) {
	rw.tokRe = re
	rw.tokMap = tokMap
	rw.tokKind = map[string]string{}
	for k := range tokMap {
		rw.tokKind[k] = kindOf(k)
	}
	if len(tokMap) > 0 {
		rw.enabled = true
	}
}

func (rw *Rewriter) tokens(s string) string {
	if rw.tokRe == nil || len(rw.tokMap) == 0 {
		return s
	}
	return rw.tokRe.ReplaceAllStringFunc(s, func(m string) string {
		if to, ok := rw.tokMap[m]; ok {
			rw.note(Rule{From: m, To: to, Kind: rw.tokKind[m]}, 1)
			return to
		}
		return m
	})
}

// New builds a Rewriter. Rules with empty From or From == To are dropped.
func New(rules []Rule) *Rewriter {
	var kept []Rule
	seen := map[string]bool{}
	for _, r := range rules {
		if r.From == "" || r.From == r.To || seen[r.From] {
			continue
		}
		seen[r.From] = true
		kept = append(kept, r)
	}
	// Longest first so "/home/alex/proj" wins over "/home/alex".
	sort.SliceStable(kept, func(i, j int) bool { return len(kept[i].From) > len(kept[j].From) })
	return &Rewriter{
		rules:   kept,
		tally:   map[string]*model.Change{},
		enabled: len(kept) > 0,
	}
}

// Rules returns the effective rules in match order.
func (rw *Rewriter) Rules() []Rule { return rw.rules }

// String rewrites s, longest rule first at each position, and counts which
// rules fired.
func (rw *Rewriter) String(s string) string {
	if !rw.enabled || s == "" {
		return s
	}
	s = rw.tokens(s)
	hit := false
	for _, r := range rw.rules {
		if strings.Contains(s, r.From) {
			hit = true
			break
		}
	}
	if !hit {
		return s
	}
	// Jump between candidate positions with strings.Index (SIMD-fast)
	// instead of probing every byte against every rule.
	var sb strings.Builder
	changed := false
	i := 0
	for i < len(s) {
		next := -1
		for _, r := range rw.rules {
			if k := strings.Index(s[i:], r.From); k >= 0 && (next < 0 || k < next) {
				next = k
				if k == 0 {
					break
				}
			}
		}
		if next < 0 {
			break
		}
		pos := i + next
		matched := false
		for _, r := range rw.rules { // longest first
			if !strings.HasPrefix(s[pos:], r.From) {
				continue
			}
			end := pos + len(r.From)
			if r.Bounded && end < len(s) && pathChar(s[end]) {
				continue
			}
			if !changed {
				sb.Grow(len(s) + 16)
				changed = true
			}
			sb.WriteString(s[i:pos])
			sb.WriteString(r.To)
			rw.note(r, 1)
			i = end
			matched = true
			break
		}
		if !matched {
			if changed {
				sb.WriteString(s[i : pos+1])
			} else {
				// nothing written yet: keep scanning without copying
				sb.Grow(len(s) + 16)
				sb.WriteString(s[i : pos+1])
				changed = true
			}
			i = pos + 1
		}
	}
	if !changed {
		return s
	}
	sb.WriteString(s[i:])
	out := sb.String()
	if out == s {
		return s
	}
	return out
}

func pathChar(c byte) bool {
	return c == '-' || c == '_' || c == '.' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// Note records a change that was made outside String (e.g. a renamed folder).
func (rw *Rewriter) Note(kind, before, after string, n int) {
	rw.note(Rule{From: before, To: after, Kind: kind}, n)
}

func (rw *Rewriter) note(r Rule, n int) {
	key := r.Kind + "\x00" + r.From
	c, ok := rw.tally[key]
	if !ok {
		c = &model.Change{Kind: r.Kind, Before: r.From, After: r.To}
		rw.tally[key] = c
		rw.order = append(rw.order, key)
	}
	c.Count += n
}

// Changes returns the tally in first-seen order. Individual db-row id
// remaps are folded into one summary line.
func (rw *Rewriter) Changes() []model.Change {
	out := make([]model.Change, 0, len(rw.order))
	var rows, refs int
	for _, k := range rw.order {
		c := rw.tally[k]
		if c.Kind == "db-row-id" {
			rows++
			refs += c.Count
			continue
		}
		out = append(out, *c)
	}
	if rows > 0 {
		out = append(out, model.Change{Kind: "db-row", Before: fmt.Sprintf("%d row ids", rows), After: "re-issued to avoid collisions", Count: refs})
	}
	return out
}

// Value walks a decoded JSON value and rewrites every string, including
// object keys.
func (rw *Rewriter) Value(v any) any {
	switch t := v.(type) {
	case string:
		return rw.String(t)
	case []any:
		for i := range t {
			t[i] = rw.Value(t[i])
		}
		return t
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[rw.String(k)] = rw.Value(val)
		}
		return out
	default:
		return v
	}
}

// JSON rewrites one JSON document. Numbers are preserved exactly and HTML
// characters are not escaped. If the input is not valid JSON the bytes are
// treated as text.
func (rw *Rewriter) JSON(data []byte) []byte {
	if !rw.enabled {
		return data
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return data
	}
	if rw.tokRe == nil && !rw.anyMatch(trimmed) {
		return data
	}
	// Fast path: when no rule contains a character JSON would escape, the
	// encoded form of every From/To is the literal itself, so rewriting the
	// raw text is equivalent to rewriting each decoded string and keeps the
	// document valid. Validate the result to be safe.
	if rw.jsonSafe() {
		out := []byte(rw.String(string(data)))
		if json.Valid(bytes.TrimSpace(out)) {
			return out
		}
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return []byte(rw.String(string(data)))
	}
	if _, err := dec.Token(); err != io.EOF {
		return []byte(rw.String(string(data)))
	}
	// Fast path: nothing to change.
	if rw.tokRe == nil && !rw.anyMatch(trimmed) {
		return data
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(rw.Value(v)); err != nil {
		return data
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// JSONL rewrites newline-delimited JSON, line by line.
func (rw *Rewriter) JSONL(data []byte) []byte {
	if !rw.enabled {
		return data
	}
	lines := bytes.Split(data, []byte("\n"))
	for i, l := range lines {
		if len(bytes.TrimSpace(l)) == 0 {
			continue
		}
		lines[i] = rw.JSON(l)
	}
	return bytes.Join(lines, []byte("\n"))
}

// Text rewrites a file's bytes: JSON/JSONL structurally, other UTF-8 text
// literally, binary data untouched.
func (rw *Rewriter) Text(name string, data []byte) []byte {
	if !rw.enabled {
		return data
	}
	switch {
	case strings.HasSuffix(name, ".jsonl"):
		return rw.JSONL(data)
	case strings.HasSuffix(name, ".json"):
		return rw.JSON(data)
	case utf8.Valid(data) && !bytes.ContainsRune(data, 0):
		return []byte(rw.String(string(data)))
	default:
		return data
	}
}

func (rw *Rewriter) jsonSafe() bool {
	if rw.safe != 0 {
		return rw.safe == 1
	}
	rw.safe = 1
	for _, r := range rw.rules {
		for _, str := range []string{r.From, r.To} {
			for i := 0; i < len(str); i++ {
				if c := str[i]; c == '"' || c == '\\' || c < 0x20 || c == '<' || c == '>' || c == '&' {
					rw.safe = 2
					return false
				}
			}
		}
	}
	return true
}

func (rw *Rewriter) anyMatch(b []byte) bool {
	for _, r := range rw.rules {
		// Paths can appear JSON-escaped (e.g. "\/") only in odd encoders;
		// plain contains is enough for the formats we handle.
		if bytes.Contains(b, []byte(r.From)) {
			return true
		}
	}
	return false
}

var nonAlnum = regexp.MustCompile(`[^a-zA-Z0-9]`)

// ClaudeProjectDir encodes an absolute path the way Claude Code names its
// per-project folder under ~/.claude/projects.
func ClaudeProjectDir(path string) string {
	return nonAlnum.ReplaceAllString(path, "-")
}

// MapPath applies path rules (longest prefix first, whole path segments only)
// to a single absolute path.
func MapPath(p string, rules []model.PathRule) string {
	best := -1
	for i, r := range rules {
		from := strings.TrimRight(r.From, "/")
		if from == "" {
			continue
		}
		if p == from || strings.HasPrefix(p, from+"/") {
			if best < 0 || len(from) > len(strings.TrimRight(rules[best].From, "/")) {
				best = i
			}
		}
	}
	if best < 0 {
		return p
	}
	from := strings.TrimRight(rules[best].From, "/")
	to := strings.TrimRight(rules[best].To, "/")
	return to + p[len(from):]
}

// RulesFor builds the literal rules for migrating a session whose project
// lives at srcProject to dstProject, plus the general prefix rules.
// The Claude folder encodings of both are included so references to
// ~/.claude/projects/<encoded> inside messages follow along.
func RulesFor(srcProject, dstProject string, prefix []model.PathRule) []Rule {
	var rules []Rule
	add := func(from, to, kind string, bounded bool) {
		if from != "" && from != to {
			rules = append(rules, Rule{From: from, To: to, Kind: kind, Bounded: bounded})
		}
	}
	add(srcProject, dstProject, "project-path", true)
	add(ClaudeProjectDir(srcProject), ClaudeProjectDir(dstProject), "project-dir", true)
	for _, p := range prefix {
		from := strings.TrimRight(p.From, "/")
		to := strings.TrimRight(p.To, "/")
		// Match the prefix only when followed by a separator or quote-ish
		// boundary; literal rules cannot express that, so add the common
		// forms explicitly.
		add(from+"/", to+"/", "path", false)
		add(from, to, "path", true) // the bare prefix, e.g. a session rooted at ~
		add(ClaudeProjectDir(from)+"-", ClaudeProjectDir(to)+"-", "project-dir", false)
	}
	return rules
}
