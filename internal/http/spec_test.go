package http_test

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// The OpenAPI spec is what the frontend's client is generated from, so a
// route it leaves out is one the frontend calls by hand. Every route the
// router serves must be in the spec, and every operation in the spec must be
// served.
func TestOpenAPI_MatchesTheRouter(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("../../api/openapi.yaml")
	require.NoError(t, err)

	var spec struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &spec))

	methods := []string{"get", "put", "post", "delete", "patch", "head"}

	var documented []string

	for path, item := range spec.Paths {
		for key := range item {
			// A path item also holds shared parameters and descriptions.
			if slices.Contains(methods, key) {
				documented = append(documented, strings.ToUpper(key)+" "+path)
			}
		}
	}

	router, ok := newTestRouter(t).(chi.Routes)
	require.True(t, ok)

	var served []string

	err = chi.Walk(router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if method == http.MethodOptions {
			return nil
		}

		path := strings.TrimSuffix(strings.TrimPrefix(route, "/api/v1"), "/")
		served = append(served, method+" "+path)

		return nil
	})
	require.NoError(t, err)

	assert.Empty(t, missing(served, documented), "served but not in api/openapi.yaml")
	assert.Empty(t, missing(documented, served), "in api/openapi.yaml but not served")

	assert.Greater(t, len(served), 40, "the walk found too few routes to be the real tree")
}

// missing returns the entries of want that got lacks, sorted.
func missing(want, got []string) []string {
	var out []string

	for _, w := range want {
		if !slices.Contains(got, w) {
			out = append(out, w)
		}
	}

	slices.Sort(out)

	return out
}
