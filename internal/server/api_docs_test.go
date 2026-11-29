package server

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The API reference (web/src/apiDocs.ts, which feeds the dashboard's API
// page and docs/API.md), openapi.json and the real routes must agree.
func TestAPIDocsMatchRoutes(t *testing.T) {
	code, err := os.ReadFile("api_v1.go")
	if err != nil {
		t.Fatal(err)
	}
	docs, err := os.ReadFile("../../web/src/apiDocs.ts")
	if err != nil {
		t.Skip("web sources not present")
	}
	routes := map[string]string{} // "GET /path" -> scope
	for _, m := range regexp.MustCompile(`(read|full)\("(GET|POST) /api/v1([^"]*)"`).FindAllStringSubmatch(string(code), -1) {
		p := strings.TrimSuffix(m[3], "/{$}")
		if p == "" {
			p = "/"
		}
		if m[2] == "GET" && p == "/mcp" {
			continue // 405 helper
		}
		routes[m[2]+" "+p] = m[1]
	}
	documented := map[string]string{}
	for _, m := range regexp.MustCompile(`method: "(GET|POST)", path: "([^"]+)",[^}]*?scope: "(read|full)"`).FindAllStringSubmatch(string(docs), -1) {
		documented[m[1]+" "+m[2]] = m[3]
	}
	keys := func(m map[string]string) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	if len(routes) < 19 || len(documented) < 19 {
		t.Fatalf("parsed too few: %d routes, %d documented", len(routes), len(documented))
	}
	if strings.Join(keys(routes), ",") != strings.Join(keys(documented), ",") {
		t.Fatalf("routes and docs differ:\nroutes: %v\ndocs:   %v", keys(routes), keys(documented))
	}
	for k, scope := range routes {
		if documented[k] != scope {
			t.Errorf("%s: route needs %s, docs say %s", k, scope, documented[k])
		}
	}
	var spec struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal([]byte(openAPISpec), &spec); err != nil {
		t.Fatal(err)
	}
	for k := range routes {
		method, path, _ := strings.Cut(k, " ")
		if _, ok := spec.Paths[path][strings.ToLower(method)]; !ok {
			t.Errorf("openapi.json lacks %s", k)
		}
	}
}
