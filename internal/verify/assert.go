package verify

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"k8s.io/client-go/util/jsonpath"

	"github.com/m0r4a/kubecracked/internal/challenge"
)

// Extract evaluates a kubectl-style JSONPath against obj. Paths may omit the
// surrounding braces: ".spec.replicas" == "{.spec.replicas}".
func Extract(obj any, path string) ([]any, error) {
	p := strings.TrimSpace(path)
	if p == "" {
		return []any{obj}, nil
	}
	if !strings.HasPrefix(p, "{") {
		p = "{" + p + "}"
	}
	jp := jsonpath.New("check").AllowMissingKeys(true)
	if err := jp.Parse(p); err != nil {
		return nil, fmt.Errorf("bad path %q: %w", path, err)
	}
	res, err := jp.FindResults(obj)
	if err != nil {
		return nil, err
	}
	var out []any
	for _, set := range res {
		for _, v := range set {
			out = append(out, unwrap(v))
		}
	}
	return out, nil
}

func unwrap(v reflect.Value) any {
	for v.IsValid() && (v.Kind() == reflect.Interface || v.Kind() == reflect.Pointer) {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if !v.IsValid() {
		return nil
	}
	return v.Interface()
}

// str renders a value the way a human would type it in YAML.
func str(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(t), 'f', -1, 32)
	case map[string]any, []any:
		b, _ := json.Marshal(t)
		return string(b)
	default:
		return fmt.Sprint(t)
	}
}

func num(v any) (float64, bool) {
	switch t := v.(type) {
	case int:
		return float64(t), true
	case int32:
		return float64(t), true
	case int64:
		return float64(t), true
	case float64:
		return t, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		return f, err == nil
	}
	return 0, false
}

func length(v any) int {
	switch t := v.(type) {
	case nil:
		return 0
	case string:
		return len(t)
	case []any:
		return len(t)
	case map[string]any:
		return len(t)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Map, reflect.Array, reflect.String:
		return rv.Len()
	}
	return 1
}

func pathLabel(a challenge.Assertion) string {
	if a.Path == "" {
		return "value"
	}
	return strings.Trim(a.Path, "{}")
}

// Evaluate applies a to obj and returns "" on success or a failure reason.
func Evaluate(obj any, a challenge.Assertion) string {
	vals, err := Extract(obj, a.Path)
	if err != nil {
		return err.Error()
	}
	return EvaluateValues(vals, a)
}

// EvaluateValues applies a to already extracted values.
func EvaluateValues(vals []any, a challenge.Assertion) string {
	// Drop nils produced by AllowMissingKeys.
	clean := vals[:0:0]
	for _, v := range vals {
		if v != nil {
			clean = append(clean, v)
		}
	}
	vals = clean
	label := pathLabel(a)
	fail := func(f string, args ...any) string {
		if a.Message != "" {
			return a.Message
		}
		return label + ": " + fmt.Sprintf(f, args...)
	}

	if a.Exists != nil {
		if *a.Exists && len(vals) == 0 {
			return fail("expected to be set")
		}
		if !*a.Exists && len(vals) > 0 {
			return fail("expected to be unset, got %s", short(str(agg(vals))))
		}
		return ""
	}
	if a.Each {
		if len(vals) == 0 {
			return fail("no values found")
		}
		for _, v := range vals {
			if msg := op([]any{v}, a, fail); msg != "" {
				return msg
			}
		}
		return ""
	}
	return op(vals, a, fail)
}

// agg collapses the extracted values into one: a single value stays as is,
// several become a list.
func agg(vals []any) any {
	switch len(vals) {
	case 0:
		return nil
	case 1:
		return vals[0]
	}
	return vals
}

func joined(v any) string {
	if l, ok := v.([]any); ok {
		parts := make([]string, len(l))
		for i, x := range l {
			parts[i] = str(x)
		}
		return strings.Join(parts, " ")
	}
	return str(v)
}

func short(s string) string {
	if len(s) > 80 {
		return s[:77] + "..."
	}
	if s == "" {
		return "<empty>"
	}
	return s
}

func containsVal(hay any, needle any) bool {
	n := str(needle)
	switch h := hay.(type) {
	case []any:
		for _, x := range h {
			if str(x) == n {
				return true
			}
		}
		return false
	case map[string]any:
		_, ok := h[n]
		return ok
	case nil:
		return false
	}
	return strings.Contains(str(hay), n)
}

func op(vals []any, a challenge.Assertion, fail func(string, ...any) string) string {
	v := agg(vals)
	got := short(joined(v))
	switch {
	case a.Equals != nil:
		if joined(v) != str(a.Equals) {
			return fail("expected %q, got %s", str(a.Equals), got)
		}
	case a.NotEquals != nil:
		if joined(v) == str(a.NotEquals) {
			return fail("must not be %q", str(a.NotEquals))
		}
	case a.Contains != nil:
		if !containsVal(v, a.Contains) {
			return fail("expected to contain %q, got %s", str(a.Contains), got)
		}
	case a.NotContains != nil:
		if containsVal(v, a.NotContains) {
			return fail("must not contain %q", str(a.NotContains))
		}
	case a.Matches != "":
		re, err := regexp.Compile(a.Matches)
		if err != nil {
			return fail("bad regex %q", a.Matches)
		}
		if !re.MatchString(joined(v)) {
			return fail("expected to match /%s/, got %s", a.Matches, got)
		}
	case a.In != nil:
		s := joined(v)
		for _, x := range a.In {
			if str(x) == s {
				return ""
			}
		}
		return fail("got %s, expected one of %v", got, a.In)
	case a.Len != nil:
		n := len(vals)
		if len(vals) == 1 {
			n = length(vals[0])
		}
		if n != *a.Len {
			return fail("expected length %d, got %d", *a.Len, n)
		}
	case a.Gt != nil || a.Gte != nil || a.Lt != nil || a.Lte != nil:
		f, ok := num(v)
		if !ok {
			return fail("expected a number, got %s", got)
		}
		if a.Gt != nil && !(f > *a.Gt) {
			return fail("expected > %v, got %v", *a.Gt, f)
		}
		if a.Gte != nil && !(f >= *a.Gte) {
			return fail("expected >= %v, got %v", *a.Gte, f)
		}
		if a.Lt != nil && !(f < *a.Lt) {
			return fail("expected < %v, got %v", *a.Lt, f)
		}
		if a.Lte != nil && !(f <= *a.Lte) {
			return fail("expected <= %v, got %v", *a.Lte, f)
		}
	default:
		// No operator: the path just has to resolve to something.
		if len(vals) == 0 {
			return fail("expected to be set")
		}
	}
	return ""
}
