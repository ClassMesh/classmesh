package rules

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/ClassMesh/classmesh"
)

func TestNewRejectsBadRules(t *testing.T) {
	empty, bad := "", "["
	cases := []struct {
		name string
		rule Rule
		want string
	}{
		{"category", Rule{Contains: []string{"x"}}, "category is required"},
		{"no matchers", Rule{Category: "x"}, "at least one matcher"},
		{"empty substring", Rule{Category: "x", Contains: []string{""}}, "empty contains"},
		{"empty pattern", Rule{Category: "x", Regex: []string{""}}, "empty regex"},
		{"bad pattern", Rule{Category: "x", Regex: []string{bad}}, "error parsing regexp"},
		{"empty any", Rule{Category: "x", Any: []Matcher{{}}}, "exactly one"},
		{"ambiguous all", Rule{Category: "x", All: []Matcher{{Contains: &bad, Regex: &bad}}}, "exactly one"},
		{"no path", Rule{Category: "x", Fields: []FieldMatcher{{Exact: &empty}}}, "needs a path"},
		{"no condition", Rule{Category: "x", Fields: []FieldMatcher{{Path: "k"}}}, "exactly one"},
		{"two conditions", Rule{Category: "x", Fields: []FieldMatcher{{Path: "k", Exact: &bad, Regex: &bad}}}, "exactly one"},
		{"empty field substring", Rule{Category: "x", Fields: []FieldMatcher{{Path: "k", Contains: &empty}}}, "empty contains"},
		{"bad field pattern", Rule{Category: "x", Fields: []FieldMatcher{{Path: "k", Regex: &bad}}}, "error parsing regexp"},
	}
	if _, err := New(nil); err == nil {
		t.Fatal("New(nil) should reject an empty ruleset")
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New([]Rule{tc.rule}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("New() error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestRuleGroupsAndPriority(t *testing.T) {
	get, post, ok, code := "GET", "^POST ", "ok", 200.0
	s, err := New([]Rule{
		{ID: "probe", Category: "noise", Contains: []string{"/health", "/live"},
			Any: []Matcher{{Contains: &get}, {Regex: &post}},
			All: []Matcher{{Contains: &ok}, {Field: &FieldMatcher{Path: "http.status", Exact: &ok}}}},
		{Category: "other", Fields: []FieldMatcher{{Path: "http.code", Gte: &code}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ data, status, category, reason string }{
		{"GET /live ok", "ok", "noise", "probe"},
		{"POST /health ok", "ok", "noise", "probe"},
		{"GET /home ok", "ok", "other", "other"},
		{"PUT /live ok", "ok", "other", "other"},
		{"GET /live", "ok", "other", "other"},
		{"GET /live ok", "down", "other", "other"},
	} {
		r := classmesh.Record{Data: []byte(tc.data), Fields: map[string]any{"http": map[string]any{"status": tc.status, "code": 200}}}
		c, err := s.Classify(context.Background(), r)
		if err != nil || c.Category != tc.category || c.Stage != s.Name() || s.Name() != Name || c.Confidence != 1 ||
			len(c.Reasons) != 1 || c.Reasons[0].Code != tc.reason {
			t.Errorf("Classify(%q, %q) = %+v, %v, want %s via %s", tc.data, tc.status, c, err, tc.category, tc.reason)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Classify(ctx, classmesh.Record{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Classify() error = %v, want cancellation", err)
	}
}

func TestFieldMatchers(t *testing.T) {
	type reading float64
	limit, yes, no := 10.0, true, false
	literal, prefix, anchored, digits := "10", "10[.]5", "^10$", "^[0-9]+$"
	field := func(v any) map[string]any { return map[string]any{"a.b": v} }
	for _, tc := range []struct {
		name string
		test FieldMatcher
		hit  map[string]any
		miss map[string]any
	}{
		{"exact", FieldMatcher{Exact: &literal}, field(reading(10)), field("100")},
		{"contains", FieldMatcher{Contains: &literal}, field("v10"), field([]any{"10"})},
		{"literal regex", FieldMatcher{Regex: &literal}, field("v10"), field("v1")},
		{"prefix regex", FieldMatcher{Regex: &prefix}, field("v10.5"), field("v10.6")},
		{"anchored regex", FieldMatcher{Regex: &anchored}, field("10"), field("110")},
		{"no prefix", FieldMatcher{Regex: &digits}, field("10"), field("v10")},
		{"gt", FieldMatcher{Gt: &limit}, field(11), field(10)},
		{"gte", FieldMatcher{Gte: &limit}, field(json.Number("10")), field("11")},
		{"lt", FieldMatcher{Lt: &limit}, field(9), field(10)},
		{"lte", FieldMatcher{Lte: &limit}, field(10), field(11)},
		{"exists", FieldMatcher{Exists: &yes}, field(nil), map[string]any{}},
		{"absent", FieldMatcher{Exists: &no}, map[string]any{}, field(nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.test.Path = "/a.b"
			s, err := New([]Rule{{Category: "hit", Fields: []FieldMatcher{tc.test}}})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Classify(context.Background(), classmesh.Record{Fields: tc.hit}); err != nil {
				t.Fatalf("hit: %v", err)
			}
			for _, fields := range []map[string]any{tc.miss, nil} {
				if _, err := s.Classify(context.Background(), classmesh.Record{Fields: fields}); !errors.Is(err, classmesh.ErrUnclassified) {
					t.Fatalf("fields %v: got %v, want ErrUnclassified", fields, err)
				}
			}
		})
	}
}

func TestLookupStringKinds(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  string
		ok    bool
	}{
		{"string", "hit", "hit", true},
		{"bool", true, "true", true},
		{"float64", 3.5, "3.5", true},
		{"json number", json.Number("17"), "17", true},
		{"int", int(-42), "-42", true},
		{"int8", int8(-8), "-8", true},
		{"int16", int16(-16), "-16", true},
		{"int32", int32(-32), "-32", true},
		{"int64", int64(-64), "-64", true},
		{"uint", uint(42), "42", true},
		{"uint8", uint8(8), "8", true},
		{"uint16", uint16(16), "16", true},
		{"uint32", uint32(32), "32", true},
		{"uint64", uint64(64), "64", true},
		{"float32", float32(1.5), "1.5", true},
		{"nil", nil, "", false},
		{"object", map[string]any{"x": 1}, "", false},
		{"array", []any{"x"}, "", false},
		{"complex", complex(1, 2), "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fields := map[string]any{"k": tc.value}
			got, ok := lookupString(fields, []string{"k"})
			if ok != tc.ok || got != tc.want {
				t.Fatalf("lookupString() = %q, %v, want %q, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
	if _, ok := lookupString(map[string]any{}, []string{"k"}); ok {
		t.Fatal("lookupString() ok = true for a missing path, want false")
	}
}

func TestLookupNumberKinds(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  float64
		ok    bool
	}{
		{"float64", 3.5, 3.5, true},
		{"json number", json.Number("17"), 17, true},
		{"json number invalid", json.Number("nope"), 0, false},
		{"int", int(-42), -42, true},
		{"int8", int8(-8), -8, true},
		{"int16", int16(-16), -16, true},
		{"int32", int32(-32), -32, true},
		{"int64", int64(-64), -64, true},
		{"uint", uint(42), 42, true},
		{"uint8", uint8(8), 8, true},
		{"uint16", uint16(16), 16, true},
		{"uint32", uint32(32), 32, true},
		{"uint64", uint64(64), 64, true},
		{"float32", float32(1.5), 1.5, true},
		{"numeric string", "12", 0, false},
		{"bool", true, 0, false},
		{"nil", nil, 0, false},
		{"object", map[string]any{"x": 1}, 0, false},
		{"complex", complex(1, 2), 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fields := map[string]any{"k": tc.value}
			got, ok := lookupNumber(fields, []string{"k"})
			if ok != tc.ok || got != tc.want {
				t.Fatalf("lookupNumber() = %v, %v, want %v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
	if _, ok := lookupNumber(map[string]any{}, []string{"k"}); ok {
		t.Fatal("lookupNumber() ok = true for a missing path, want false")
	}
}

// FuzzRegexRuleParity pins regex fast paths to plain regexp behavior.
func FuzzRegexRuleParity(f *testing.F) {
	patterns := []string{
		"^PING$", `\APING\z`, `\bPING\b`, `\BING\B`, "PING", "^PING", "PING$",
		"^GET /health$", "p[io]ng", "(warn|error) disk", "payment (failed|declined)",
	}
	stages := make([]classmesh.Stage, len(patterns))
	regexps := make([]*regexp.Regexp, len(patterns))
	for i, pattern := range patterns {
		stage, err := New([]Rule{{Category: "hit", Regex: []string{pattern}}})
		if err != nil {
			f.Fatalf("New(%q): %v", pattern, err)
		}
		stages[i] = stage
		regexps[i] = regexp.MustCompile(pattern)
	}
	f.Add("PING")
	f.Add("a PING b")
	f.Add("aPINGb")
	f.Add("GET /health 200")
	f.Add("payment declined for order 7")
	f.Add("")
	f.Fuzz(func(t *testing.T, data string) {
		record := classmesh.Record{ID: "f", Data: []byte(data)}
		for i, stage := range stages {
			_, err := stage.Classify(context.Background(), record)
			got := err == nil
			want := regexps[i].MatchString(data)
			if got != want {
				t.Fatalf("pattern %q on %q: rule matched=%v, regexp matched=%v", patterns[i], data, got, want)
			}
			if err != nil && !errors.Is(err, classmesh.ErrUnclassified) {
				t.Fatalf("pattern %q on %q: unexpected error %v", patterns[i], data, err)
			}
		}
	})
}
