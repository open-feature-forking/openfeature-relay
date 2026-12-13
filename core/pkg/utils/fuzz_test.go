package utils

import (
	"encoding/json"
	"strings"
	"testing"
)

func FuzzConvertToJSON(f *testing.F) {
	for _, s := range []string{
		"{\"flags\":{}}", "flags:\n  f:\n    state: ENABLED\n    variants:\n      on: true\n    defaultVariant: on\n",
		"a: &x [1, 2]\nb: *x\n", "- 1\n- 2\n", "", ": :", "a: !!binary aGk=\n", "? [1]\n: v\n", "1: 2\n", "a: 1e999\n",
		"l1: &a [x, x]\nl2: &b [*a, *a]\nl3: &c [*b, *b]\nl4: [*c, *c]\n",
	} {
		f.Add([]byte(s), "yaml", "")
		f.Add([]byte(s), "json", "")
		f.Add([]byte(s), "", "application/yaml")
		f.Add([]byte(s), ".yml", "")
	}
	f.Fuzz(func(t *testing.T, data []byte, ext, mediaType string) {
		if len(data) > 1<<16 {
			t.Skip()
		}
		first, err1 := ConvertToJSON(data, ext, mediaType)
		second, err2 := ConvertToJSON(data, ext, mediaType)
		if first != second || (err1 == nil) != (err2 == nil) {
			t.Fatalf("not deterministic")
		}
		if err1 != nil {
			if first != "" {
				t.Fatalf("result %q together with error %v", first, err1)
			}
			return
		}
		if ext != "" && strings.EqualFold(alphanumericRegex.ReplaceAllString(ext, ""), "json") {
			if first != string(data) {
				t.Fatalf("a json file is passed through unchanged")
			}
			return
		}
		if first != "" && !json.Valid([]byte(first)) { // an empty YAML document converts to ""
			t.Fatalf("converted output is not valid JSON: %q", first)
		}
	})
}
