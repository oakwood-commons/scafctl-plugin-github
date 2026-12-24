// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ─── api_call Tests ──────────────────────────────────────────────────────────

func TestProvider_Execute_APICall_GET(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/labels", r.URL.Path)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]any{ //nolint:errcheck,gosec
			map[string]any{"name": "bug", "color": "d73a4a"},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "api_call",
		"api_base":  baseURL,
		"endpoint":  "/repos/test-org/test-repo/labels",
		"method":    "GET",
	})

	require.NoError(t, err)
	require.NotNil(t, output)
	result := output.Data.(map[string]any)["result"]
	labels, ok := result.([]any)
	require.True(t, ok)
	assert.Len(t, labels, 1)
}

func TestProvider_Execute_APICall_POST(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/labels", r.URL.Path)

		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck,gosec
		assert.Equal(t, "enhancement", body["name"])

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"name": "enhancement", "id": float64(1)}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":    "api_call",
		"api_base":     baseURL,
		"endpoint":     "/repos/test-org/test-repo/labels",
		"method":       "POST",
		"request_body": map[string]any{"name": "enhancement", "color": "a2eeef"},
	})

	require.NoError(t, err)
	require.NotNil(t, output)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
	assert.Equal(t, "api_call", data["operation"])
}

func TestProvider_Execute_APICall_RejectsAbsoluteURL(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeAPICall(t.Context(), nil, "https://api.github.com", map[string]any{
		"endpoint": "https://evil.example.com/steal",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "relative path starting with /")
}

func TestProvider_Execute_APICall_RejectsSchemeInPath(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeAPICall(t.Context(), nil, "https://api.github.com", map[string]any{
		"endpoint": "/foo://bar",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "relative path")
}

func TestProvider_Execute_APICall_RejectsPathTraversal(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeAPICall(t.Context(), nil, "https://api.github.com", map[string]any{
		"endpoint": "/repos/../../../etc/passwd",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "path traversal")
}

func TestProvider_Execute_APICall_RejectsInvalidMethod(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeAPICall(t.Context(), nil, "https://api.github.com", map[string]any{
		"endpoint": "/repos/owner/repo",
		"method":   "TRACE",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported HTTP method")
}

func TestProvider_Execute_APICall_MissingEndpoint(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeAPICall(t.Context(), nil, "https://api.github.com", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "endpoint")
}

func TestProvider_Execute_APICall_DefaultsToGET(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"ok": true}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "api_call",
		"api_base":  baseURL,
		"endpoint":  "/repos/test-org/test-repo",
	})

	require.NoError(t, err)
	require.NotNil(t, output)
}

func TestProvider_Execute_APICall_QueryParams(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "100", r.URL.Query().Get("per_page"))
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]any{}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":    "api_call",
		"api_base":     baseURL,
		"endpoint":     "/repos/test-org/test-repo/labels",
		"query_params": map[string]any{"per_page": "100"},
	})

	require.NoError(t, err)
	require.NotNil(t, output)
}

func TestProvider_Execute_APICall_AllowsTripleDotEndpoint(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/repos/owner/repo/compare/main...feature", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"status": "ahead"}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "api_call",
		"api_base":  baseURL,
		"endpoint":  "/repos/owner/repo/compare/main...feature",
	})

	require.NoError(t, err)
	require.NotNil(t, output)
}

func TestProvider_Execute_APICall_RejectsPercentEncodedTraversal(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeAPICall(t.Context(), nil, "https://api.github.com", map[string]any{
		"endpoint": "/repos/%2e%2e/%2e%2e/etc/passwd",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "path traversal")
}

func TestProvider_Execute_APICall_RejectsQueryStringInEndpoint(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeAPICall(t.Context(), nil, "https://api.github.com", map[string]any{
		"endpoint": "/repos/owner/repo/labels?per_page=100",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "query_params")
}

func TestPrepareAPICall(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		apiBase        string
		inputs         map[string]any
		wantEndpoint   string
		wantMethod     string
		wantRequestURL string
		wantBody       any
		wantErrSub     string
	}{
		{
			name:           "defaults method to GET and omits body",
			apiBase:        "https://api.github.com",
			inputs:         map[string]any{"endpoint": "/repos/owner/repo/labels", "request_body": map[string]any{"ignored": true}},
			wantEndpoint:   "/repos/owner/repo/labels",
			wantMethod:     http.MethodGet,
			wantRequestURL: "https://api.github.com/repos/owner/repo/labels",
			wantBody:       nil,
		},
		{
			name:    "encodes sorted query parameters",
			apiBase: "https://api.github.com",
			inputs: map[string]any{
				"endpoint":     "/repos/owner/repo/labels",
				"method":       http.MethodGet,
				"query_params": map[string]any{"per_page": 50, "direction": "asc"},
			},
			wantEndpoint:   "/repos/owner/repo/labels",
			wantMethod:     http.MethodGet,
			wantRequestURL: "https://api.github.com/repos/owner/repo/labels?direction=asc&per_page=50",
		},
		{
			name:    "retains request_body for mutating method",
			apiBase: "https://api.github.com",
			inputs: map[string]any{
				"endpoint":     "/repos/owner/repo/labels",
				"method":       http.MethodPost,
				"request_body": map[string]any{"name": "bug"},
			},
			wantEndpoint:   "/repos/owner/repo/labels",
			wantMethod:     http.MethodPost,
			wantRequestURL: "https://api.github.com/repos/owner/repo/labels",
			wantBody:       map[string]any{"name": "bug"},
		},
		{
			name:    "ignores request_body for DELETE",
			apiBase: "https://api.github.com",
			inputs: map[string]any{
				"endpoint":     "/repos/owner/repo/labels/bug",
				"method":       http.MethodDelete,
				"request_body": map[string]any{"ignored": true},
			},
			wantEndpoint:   "/repos/owner/repo/labels/bug",
			wantMethod:     http.MethodDelete,
			wantRequestURL: "https://api.github.com/repos/owner/repo/labels/bug",
			wantBody:       nil,
		},
		{
			name:       "rejects invalid percent-encoding",
			apiBase:    "https://api.github.com",
			inputs:     map[string]any{"endpoint": "/repos/%zz/labels"},
			wantErrSub: "invalid endpoint encoding",
		},
		{
			name:       "rejects path traversal",
			apiBase:    "https://api.github.com",
			inputs:     map[string]any{"endpoint": "/repos/%2e%2e/secret"},
			wantErrSub: "path traversal",
		},
		{
			name:       "rejects unsupported HTTP method",
			apiBase:    "https://api.github.com",
			inputs:     map[string]any{"endpoint": "/repos/owner/repo", "method": http.MethodTrace},
			wantErrSub: "unsupported HTTP method",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := prepareAPICall(tt.apiBase, tt.inputs)
			if tt.wantErrSub != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErrSub)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantEndpoint, got.endpoint)
			assert.Equal(t, tt.wantMethod, got.method)
			assert.Equal(t, tt.wantRequestURL, got.requestURL)
			assert.Equal(t, tt.wantBody, got.body)
		})
	}
}

func TestProvider_Execute_APICall_NilClient(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		inputs     map[string]any
		wantErrSub string
	}{
		{
			name: "valid GET returns uninitialized HTTP client error",
			inputs: map[string]any{
				"endpoint": "/repos/owner/repo/labels",
				"method":   http.MethodGet,
			},
			wantErrSub: "api_call GET /repos/owner/repo/labels: HTTP client is not initialized",
		},
		{
			name: "valid POST returns uninitialized HTTP client error",
			inputs: map[string]any{
				"endpoint":     "/repos/owner/repo/labels",
				"method":       http.MethodPost,
				"request_body": map[string]any{"name": "bug"},
			},
			wantErrSub: "api_call POST /repos/owner/repo/labels: HTTP client is not initialized",
		},
		{
			name: "invalid endpoint fails validation before client check",
			inputs: map[string]any{
				"endpoint": "https://evil.example.com/steal",
			},
			wantErrSub: "relative path starting with /",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := newProvider()
			var out any
			var err error
			require.NotPanics(t, func() {
				out, err = p.executeAPICall(t.Context(), nil, "https://api.github.com", tt.inputs)
			})
			assert.Nil(t, out)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErrSub)
		})
	}
}

// ─── Benchmarks ──────────────────────────────────────────────────────────────

func BenchmarkAPICallValidation(b *testing.B) {
	inputs := map[string]any{
		"endpoint": "/repos/owner/repo/labels",
		"method":   http.MethodGet,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := prepareAPICall("https://api.github.com", inputs); err != nil {
			b.Fatal(err)
		}
	}
}
