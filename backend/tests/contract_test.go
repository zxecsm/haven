package tests

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/zxecsm/haven/backend/internal/httpapi/openapi"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "api", "openapi.yaml")); err != nil {
		t.Fatalf("cannot locate repo root from %s: %v", wd, err)
	}
	return root
}

func operationKeys(spec *openapi3.T) []string {
	var keys []string
	for path, item := range spec.Paths.Map() {
		for method := range item.Operations() {
			keys = append(keys, method+" "+path)
		}
	}
	return keys
}

func TestOpenAPISpecValid(t *testing.T) {
	root := repoRoot(t)
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = false
	spec, err := loader.LoadFromFile(filepath.Join(root, "api", "openapi.yaml"))
	if err != nil {
		t.Fatalf("load openapi.yaml: %v", err)
	}
	if err := spec.Validate(loader.Context); err != nil {
		t.Fatalf("openapi validation failed: %v", err)
	}
	if spec.Paths.Find("/api/health") == nil || spec.Paths.Find("/api/health").Get == nil {
		t.Fatal("GET /api/health missing from OpenAPI")
	}
	if spec.Components == nil || spec.Components.Schemas["ProblemDetails"] == nil {
		t.Fatal("ProblemDetails component missing")
	}
	problem := spec.Components.Schemas["ProblemDetails"].Value
	for _, required := range []string{"type", "title", "status", "code"} {
		if _, ok := problem.Properties[required]; !ok {
			t.Errorf("ProblemDetails missing property %s", required)
		}
	}

	seenOpID := map[string]bool{}
	declaredTags := map[string]bool{}
	for _, tag := range spec.Tags {
		declaredTags[tag.Name] = true
	}
	for path, item := range spec.Paths.Map() {
		if !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/rest") &&
			!strings.HasPrefix(path, "/i/") && !strings.HasPrefix(path, "/s/") {
			t.Errorf("unexpected path prefix: %s", path)
		}
		for method, op := range item.Operations() {
			if op.OperationID == "" {
				t.Errorf("%s %s missing operationId", strings.ToUpper(method), path)
			}
			if seenOpID[op.OperationID] {
				t.Errorf("duplicate operationId %s", op.OperationID)
			}
			seenOpID[op.OperationID] = true
			for _, tag := range op.Tags {
				if !declaredTags[tag] {
					t.Errorf("%s %s uses undeclared tag %s", strings.ToUpper(method), path, tag)
				}
			}
		}
	}
}

func TestEmbeddedSpecMatchesFile(t *testing.T) {
	root := repoRoot(t)
	loader := openapi3.NewLoader()
	fileSpec, err := loader.LoadFromFile(filepath.Join(root, "api", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := openapi.GetSwagger()
	if err != nil {
		t.Fatalf("embedded swagger: %v", err)
	}
	fileKeys := operationKeys(fileSpec)
	embeddedKeys := operationKeys(embedded)
	if len(fileKeys) != len(embeddedKeys) {
		t.Fatalf("embedded spec operations=%d file operations=%d; run `make gen`", len(embeddedKeys), len(fileKeys))
	}
	want := map[string]bool{}
	for _, k := range fileKeys {
		want[k] = true
	}
	for _, k := range embeddedKeys {
		if !want[k] {
			t.Errorf("embedded operation %s missing in api/openapi.yaml; run `make gen`", k)
		}
	}
}

func TestGeneratedFrontendTypesPresent(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "web", "src", "api", "generated", "schema.d.ts"))
	if err != nil {
		t.Fatalf("read generated frontend schema: %v (run `make gen`)", err)
	}
	text := string(data)
	for _, needle := range []string{`"/api/health"`, "ProblemDetails", "HealthResponse"} {
		if !strings.Contains(text, needle) {
			t.Errorf("generated schema.d.ts missing %q; run `make gen`", needle)
		}
	}
}
