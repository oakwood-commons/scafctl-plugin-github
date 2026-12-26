// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/oakwood-commons/httpc"
	sdkplugin "github.com/oakwood-commons/scafctl-plugin-sdk/plugin"
	"github.com/oakwood-commons/scafctl-plugin-sdk/plugin/proto"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestSearchOperations_EndpointsAndOutputShape(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		operation    string
		wantPath     string
		query        string
		searchSort   string
		order        string
		wantSort     string
		wantOrder    string
		responseBody map[string]any
	}{
		{
			name:       "search_repos hits /search/repositories without owner or repo",
			operation:  "search_repos",
			wantPath:   "/search/repositories",
			query:      "org:my-org topic:scafctl",
			searchSort: "updated",
			order:      "ASC",
			wantSort:   "updated",
			wantOrder:  "asc",
			responseBody: map[string]any{
				"total_count":        float64(2),
				"incomplete_results": false,
				"items": []any{
					map[string]any{"full_name": "my-org/repo-a"},
					map[string]any{"full_name": "my-org/repo-b"},
				},
			},
		},
		{
			name:      "search_code hits /search/code without sort or order",
			operation: "search_code",
			wantPath:  "/search/code",
			query:     "org:my-org path:actions.yaml",
			responseBody: map[string]any{
				"total_count":        float64(1),
				"incomplete_results": true,
				"items": []any{
					map[string]any{"path": "actions.yaml"},
				},
			},
		},
		{
			name:       "search_issues hits /search/issues with reaction sort and default order",
			operation:  "search_issues",
			wantPath:   "/search/issues",
			query:      "org:my-org is:issue is:open",
			searchSort: "reactions-+1",
			wantSort:   "reactions-+1",
			wantOrder:  "desc",
			responseBody: map[string]any{
				"total_count":        float64(0),
				"incomplete_results": false,
				"items":              []any{},
			},
		},
		{
			name:      "search_repos with explicit order and omitted search_sort sends order without sort",
			operation: "search_repos",
			wantPath:  "/search/repositories",
			query:     "org:my-org",
			order:     "asc",
			wantOrder: "asc",
			responseBody: map[string]any{
				"total_count":        float64(1),
				"incomplete_results": false,
				"items":              []any{map[string]any{"full_name": "my-org/repo-a"}},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, tc.wantPath, r.URL.Path)
				q := r.URL.Query()
				assert.Equal(t, tc.query, q.Get("q"))
				assert.Equal(t, "30", q.Get("per_page"))
				assert.Equal(t, "1", q.Get("page"))
				assert.Equal(t, tc.wantSort, q.Get("sort"))
				assert.Equal(t, tc.wantOrder, q.Get("order"))

				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(tc.responseBody)
			})

			inputs := map[string]any{
				"operation": tc.operation,
				"query":     tc.query,
				"api_base":  baseURL,
			}
			if tc.searchSort != "" {
				inputs["search_sort"] = tc.searchSort
			}
			if tc.order != "" {
				inputs["order"] = tc.order
			}

			out, err := p.execute(context.Background(), inputs)
			require.NoError(t, err)
			require.NotNil(t, out)

			res := out.Data.(map[string]any)["result"].(map[string]any)
			assert.Equal(t, int(tc.responseBody["total_count"].(float64)), res["total_count"])
			assert.Equal(t, tc.responseBody["incomplete_results"], res["incomplete_results"])
			items, ok := res["items"].([]any)
			require.True(t, ok)
			assert.Equal(t, tc.responseBody["items"], items)
		})
	}
}

func TestSearchOperations_PaginationAndMaxResults(t *testing.T) {
	t.Parallel()

	t.Run("defaults to a single page even when Link rel=next is present", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Link", fmt.Sprintf(`<%s/search/repositories?q=test&page=2>; rel="next"`, r.Host))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":        float64(90),
				"incomplete_results": false,
				"items":              []any{map[string]any{"id": 1}, map[string]any{"id": 2}},
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "search_repos",
			"query":     "test",
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, int32(1), calls.Load())
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, 90, res["total_count"])
		assert.Len(t, res["items"].([]any), 2)
	})

	t.Run("max_results <= per_page fetches one page and truncates items", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			pageItems := make([]any, 10)
			for i := range pageItems {
				pageItems[i] = map[string]any{"id": i + 1}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":        float64(100),
				"incomplete_results": false,
				"items":              pageItems,
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":   "search_repos",
			"query":       "test",
			"per_page":    10,
			"max_results": 4,
			"api_base":    baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, int32(1), calls.Load())
		res := out.Data.(map[string]any)["result"].(map[string]any)
		items := res["items"].([]any)
		require.Len(t, items, 4)
		assert.Equal(t, float64(4), items[3].(map[string]any)["id"])
	})

	t.Run("paginates sequentially via Link header and truncates to max_results", func(t *testing.T) {
		t.Parallel()

		var pages []string
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			pageStr := r.URL.Query().Get("page")
			pages = append(pages, pageStr)
			assert.Equal(t, "2", r.URL.Query().Get("per_page"))

			w.Header().Set("Content-Type", "application/json")
			switch pageStr {
			case "1":
				w.Header().Set("Link", fmt.Sprintf(`<%s/search/issues?page=2>; rel="next"`, r.Host))
				_ = json.NewEncoder(w).Encode(map[string]any{
					"total_count":        float64(5),
					"incomplete_results": false,
					"items":              []any{map[string]any{"id": 1}, map[string]any{"id": 2}},
				})
			case "2":
				w.Header().Set("Link", fmt.Sprintf(`<%s/search/issues?page=3>; rel="next"`, r.Host))
				_ = json.NewEncoder(w).Encode(map[string]any{
					"total_count":        float64(5),
					"incomplete_results": true,
					"items":              []any{map[string]any{"id": 3}, map[string]any{"id": 4}},
				})
			default:
				t.Fatalf("unexpected page %s", pageStr)
			}
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":   "search_issues",
			"query":       "org:my-org",
			"per_page":    2,
			"max_results": 3,
			"api_base":    baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"1", "2"}, pages)

		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, 5, res["total_count"])
		assert.Equal(t, true, res["incomplete_results"])
		items := res["items"].([]any)
		require.Len(t, items, 3)
		assert.Equal(t, float64(1), items[0].(map[string]any)["id"])
		assert.Equal(t, float64(3), items[2].(map[string]any)["id"])
	})

	t.Run("stops when Link header has no rel=next", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				w.Header().Set("Link", fmt.Sprintf(`<%s/search/repositories?page=2>; rel="next"`, r.Host))
				_ = json.NewEncoder(w).Encode(map[string]any{
					"total_count":        float64(10),
					"incomplete_results": false,
					"items":              []any{map[string]any{"id": 1}, map[string]any{"id": 2}},
				})
				return
			}
			w.Header().Set("Link", fmt.Sprintf(`<%s/search/repositories?page=1>; rel="prev"`, r.Host))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":        float64(10),
				"incomplete_results": false,
				"items":              []any{map[string]any{"id": 3}, map[string]any{"id": 4}},
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":   "search_repos",
			"query":       "test",
			"per_page":    2,
			"max_results": 10,
			"api_base":    baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, int32(2), calls.Load())
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Len(t, res["items"].([]any), 4)
	})

	t.Run("paginates without Link header until short page", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"total_count":        float64(3),
					"incomplete_results": false,
					"items":              []any{map[string]any{"id": 1}, map[string]any{"id": 2}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":        float64(3),
				"incomplete_results": false,
				"items":              []any{map[string]any{"id": 3}},
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":   "search_repos",
			"query":       "test",
			"per_page":    2,
			"max_results": 10,
			"api_base":    baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, int32(2), calls.Load())
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Len(t, res["items"].([]any), 3)
	})

	t.Run("enforces GitHub 1000-item ceiling across pages", func(t *testing.T) {
		t.Parallel()

		var maxPageSeen atomic.Int64
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			page, err := strconv.Atoi(r.URL.Query().Get("page"))
			require.NoError(t, err)
			maxPageSeen.Store(int64(page))

			pageItems := make([]any, 30)
			for i := range pageItems {
				pageItems[i] = map[string]any{"id": (page-1)*30 + i + 1}
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Link", fmt.Sprintf(`<%s/search/repositories?page=%d>; rel="next"`, r.Host, page+1))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":        float64(5000),
				"incomplete_results": false,
				"items":              pageItems,
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":   "search_repos",
			"query":       "stars:>10",
			"per_page":    30,
			"max_results": 1000,
			"api_base":    baseURL,
		})
		require.NoError(t, err)
		// 34 * 30 = 1020 >= 1000, so page 34 retrieves items 991..1000 and stops before page 35.
		assert.Equal(t, int64(34), maxPageSeen.Load())
		res := out.Data.(map[string]any)["result"].(map[string]any)
		items := res["items"].([]any)
		require.Len(t, items, 1000)
		assert.Equal(t, float64(1000), items[999].(map[string]any)["id"])
	})

	t.Run("stops on empty items page without infinite loop", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Link", fmt.Sprintf(`<%s/search/repositories?page=%d>; rel="next"`, r.Host, n+1))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":        float64(50),
				"incomplete_results": false,
				"items":              []any{},
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":   "search_repos",
			"query":       "empty",
			"per_page":    10,
			"max_results": 50,
			"api_base":    baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, int32(1), calls.Load())
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Empty(t, res["items"].([]any))
	})

	t.Run("propagates HTTP error on page 2 without returning partial results", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Query().Get("page") == "1" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/search/repositories?page=2>; rel="next"`, r.Host))
				_ = json.NewEncoder(w).Encode(map[string]any{
					"total_count":        float64(4),
					"incomplete_results": false,
					"items":              []any{map[string]any{"id": 1}, map[string]any{"id": 2}},
				})
				return
			}
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "search backend error"})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":   "search_repos",
			"query":       "test",
			"per_page":    2,
			"max_results": 4,
			"api_base":    baseURL,
		})
		require.Error(t, err)
		assert.Nil(t, out)
		assert.Contains(t, err.Error(), "search backend error")
	})

	t.Run("stops before page 2 when context is cancelled", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(context.Background())
		var calls atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			cancel()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Link", fmt.Sprintf(`<%s/search/repositories?page=2>; rel="next"`, r.Host))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":        float64(4),
				"incomplete_results": false,
				"items":              []any{map[string]any{"id": 1}, map[string]any{"id": 2}},
			})
		})

		out, err := p.execute(ctx, map[string]any{
			"operation":   "search_repos",
			"query":       "test",
			"per_page":    2,
			"max_results": 4,
			"api_base":    baseURL,
		})
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, out)
		assert.Equal(t, int32(1), calls.Load())
	})
}

func TestSearchOperations_SchemaValidator(t *testing.T) {
	t.Parallel()

	schema := newProvider().Descriptor().Schema
	sv := sdkprovider.NewSchemaValidator()

	assert.NotContains(t, schema.Properties["search_sort"].Pattern, "(?i)")
	assert.NotContains(t, schema.Properties["order"].Pattern, "(?i)")

	validCases := []struct {
		name   string
		inputs map[string]any
	}{
		{
			name: "search_repos lowercase sort and max_results",
			inputs: map[string]any{
				"operation":   "search_repos",
				"query":       "org:my-org topic:scafctl",
				"search_sort": "updated",
				"order":       "desc",
				"per_page":    30,
				"max_results": 50,
			},
		},
		{
			name: "search_code uppercase sort and order",
			inputs: map[string]any{
				"operation":   "search_code",
				"query":       "x",
				"search_sort": "INDEXED",
				"order":       "ASC",
				"per_page":    1,
				"max_results": 1000,
			},
		},
		{
			name: "search_issues reaction sort uppercase",
			inputs: map[string]any{
				"operation":   "search_issues",
				"query":       strings.Repeat("a", 1000),
				"search_sort": "REACTIONS-+1",
			},
		},
		{
			name: "search_repos mixed-case sort and order",
			inputs: map[string]any{
				"operation":   "search_repos",
				"query":       "org:my-org",
				"search_sort": "Updated",
				"order":       "Asc",
			},
		},
		{
			name: "search_issues mixed-case reaction sort and order",
			inputs: map[string]any{
				"operation":   "search_issues",
				"query":       "org:my-org",
				"search_sort": "Reactions-+1",
				"order":       "DeSc",
			},
		},
	}

	for _, tc := range validCases {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			t.Parallel()
			require.NoError(t, sv.ValidateInputs(tc.inputs, schema))
		})
	}

	invalidCases := []struct {
		name   string
		inputs map[string]any
	}{
		{
			name:   "empty query violates minLength",
			inputs: map[string]any{"operation": "search_repos", "query": ""},
		},
		{
			name:   "query exceeding 1000 chars violates maxLength",
			inputs: map[string]any{"operation": "search_repos", "query": strings.Repeat("a", 1001)},
		},
		{
			name:   "unknown search_sort violates pattern",
			inputs: map[string]any{"operation": "search_repos", "query": "test", "search_sort": "relevance"},
		},
		{
			name:   "search_sort prefix/suffix match rejected",
			inputs: map[string]any{"operation": "search_repos", "query": "test", "search_sort": "updated_at"},
		},
		{
			name:   "search_sort literal plus is escaped not quantifier",
			inputs: map[string]any{"operation": "search_issues", "query": "test", "search_sort": "reactions-1"},
		},
		{
			name:   "unknown order violates pattern",
			inputs: map[string]any{"operation": "search_repos", "query": "test", "order": "sideways"},
		},
		{
			name:   "max_results 0 violates minimum",
			inputs: map[string]any{"operation": "search_repos", "query": "test", "max_results": 0},
		},
		{
			name:   "max_results 1001 violates maximum",
			inputs: map[string]any{"operation": "search_repos", "query": "test", "max_results": 1001},
		},
	}

	for _, tc := range invalidCases {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			t.Parallel()
			require.Error(t, sv.ValidateInputs(tc.inputs, schema))
		})
	}
}

func TestSearchOperations_ValidationBeforeDryRunAndNetwork(t *testing.T) {
	t.Parallel()

	var networkHits atomic.Int32
	p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
		networkHits.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	t.Cleanup(func() {
		assert.Equal(t, int32(0), networkHits.Load(), "validation errors must fail before network requests")
	})

	tooLongQuery := strings.Repeat("a", 1001)

	tests := []struct {
		name    string
		inputs  map[string]any
		wantErr string
	}{
		{
			name:    "missing query on search_repos",
			inputs:  map[string]any{"operation": "search_repos"},
			wantErr: "'query' is required for search_repos operation",
		},
		{
			name:    "nil query on search_code",
			inputs:  map[string]any{"operation": "search_code", "query": nil},
			wantErr: "'query' is required for search_code operation",
		},
		{
			name:    "empty query on search_issues",
			inputs:  map[string]any{"operation": "search_issues", "query": ""},
			wantErr: "'query' is required for search_issues operation",
		},
		{
			name:    "whitespace query rejected",
			inputs:  map[string]any{"operation": "search_repos", "query": "   \t "},
			wantErr: "'query' must not be empty or whitespace",
		},
		{
			name:    "non-string query rejected",
			inputs:  map[string]any{"operation": "search_repos", "query": 42},
			wantErr: "'query' must be a string",
		},
		{
			name:    "query over 1000 runes rejected",
			inputs:  map[string]any{"operation": "search_repos", "query": tooLongQuery},
			wantErr: "exceeds maximum length of 1000",
		},
		{
			name:    "search_repos rejects search_code sort indexed",
			inputs:  map[string]any{"operation": "search_repos", "query": "test", "search_sort": "indexed"},
			wantErr: "search_repos: invalid 'search_sort'",
		},
		{
			name:    "search_repos rejects search_issues sort comments",
			inputs:  map[string]any{"operation": "search_repos", "query": "test", "search_sort": "comments"},
			wantErr: "search_repos: invalid 'search_sort'",
		},
		{
			name:    "search_code rejects search_repos sort stars",
			inputs:  map[string]any{"operation": "search_code", "query": "test", "search_sort": "stars"},
			wantErr: "search_code: invalid 'search_sort'",
		},
		{
			name:    "search_issues rejects search_repos sort stars",
			inputs:  map[string]any{"operation": "search_issues", "query": "test", "search_sort": "stars"},
			wantErr: "search_issues: invalid 'search_sort'",
		},
		{
			name:    "non-string search_sort rejected",
			inputs:  map[string]any{"operation": "search_repos", "query": "test", "search_sort": 123},
			wantErr: "search_repos: 'search_sort' must be a string",
		},
		{
			name:    "invalid order rejected",
			inputs:  map[string]any{"operation": "search_repos", "query": "test", "order": "random"},
			wantErr: "search_repos: invalid 'order'",
		},
		{
			name:    "non-string order rejected",
			inputs:  map[string]any{"operation": "search_issues", "query": "test", "order": true},
			wantErr: "search_issues: 'order' must be a string",
		},
		{
			name:    "per_page above 100 rejected",
			inputs:  map[string]any{"operation": "search_repos", "query": "test", "per_page": 101},
			wantErr: "search_repos: 'per_page' must be between 1 and 100",
		},
		{
			name:    "per_page below 1 rejected",
			inputs:  map[string]any{"operation": "search_repos", "query": "test", "per_page": 0},
			wantErr: "search_repos: 'per_page' must be an integer >= 1",
		},
		{
			name:    "max_results below 1 rejected",
			inputs:  map[string]any{"operation": "search_repos", "query": "test", "max_results": 0},
			wantErr: "search_repos: 'max_results' must be between 1 and 1000",
		},
		{
			name:    "max_results above 1000 rejected",
			inputs:  map[string]any{"operation": "search_repos", "query": "test", "max_results": 1001},
			wantErr: "search_repos: 'max_results' must be between 1 and 1000",
		},
		{
			name:    "fractional max_results rejected",
			inputs:  map[string]any{"operation": "search_repos", "query": "test", "max_results": 10.5},
			wantErr: "search_repos: 'max_results' must be an integer",
		},
		{
			name:    "non-integer max_results rejected",
			inputs:  map[string]any{"operation": "search_code", "query": "test", "max_results": "50"},
			wantErr: "search_code: 'max_results' must be an integer",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			in := make(map[string]any, len(tc.inputs)+1)
			for k, v := range tc.inputs {
				in[k] = v
			}
			in["api_base"] = baseURL

			_, err := p.execute(context.Background(), in)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)

			dryCtx := sdkprovider.WithDryRun(context.Background(), true)
			_, dryErr := p.execute(dryCtx, in)
			require.Error(t, dryErr)
			assert.Contains(t, dryErr.Error(), tc.wantErr)
		})
	}
}

func TestSearchOperations_AllAllowedSortsAndQueryBoundary(t *testing.T) {
	t.Parallel()

	for op, sorts := range allowedSearchSorts {
		for _, sortVal := range sorts {
			t.Run(op+"/"+sortVal, func(t *testing.T) {
				t.Parallel()
				p := newProvider()
				dryCtx := sdkprovider.WithDryRun(context.Background(), true)
				out, err := p.execute(dryCtx, map[string]any{
					"operation":   op,
					"query":       strings.Repeat("x", 1000),
					"search_sort": strings.ToUpper(sortVal),
					"order":       "ASC",
					"per_page":    100,
					"max_results": 1000,
				})
				require.NoError(t, err)
				res := out.Data.(map[string]any)["result"].(map[string]any)
				assert.Equal(t, true, res["dry_run"])
				assert.Equal(t, op, res["operation"])
			})
		}
	}
}

func TestSearchCode_AuthPreflightAndCustomClientGuidance(t *testing.T) {
	t.Parallel()

	t.Run("unauthenticated HostClient fails fast before any HTTP call", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name        string
			hostHandler func(req *proto.GetAuthTokenRequest) (*proto.GetAuthTokenResponse, error)
			wantErrSub  string
		}{
			{
				name: "host returns error",
				hostHandler: func(_ *proto.GetAuthTokenRequest) (*proto.GetAuthTokenResponse, error) {
					return &proto.GetAuthTokenResponse{Error: "no active session for github"}, nil
				},
				wantErrSub: "no active session for github",
			},
			{
				name: "host returns empty token",
				hostHandler: func(_ *proto.GetAuthTokenRequest) (*proto.GetAuthTokenResponse, error) {
					return &proto.GetAuthTokenResponse{AccessToken: ""}, nil
				},
			},
			{
				name: "host returns whitespace token",
				hostHandler: func(_ *proto.GetAuthTokenRequest) (*proto.GetAuthTokenResponse, error) {
					return &proto.GetAuthTokenResponse{AccessToken: "  \t "}, nil
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				var serverHits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					serverHits.Add(1)
					w.WriteHeader(http.StatusOK)
				}))
				t.Cleanup(srv.Close)

				svc, hc := startTestAuthHostClient(t, tc.hostHandler)
				p := newProvider()
				p.allowPrivateIPs = true

				ctx := sdkplugin.WithHostClient(context.Background(), hc)
				_, err := p.execute(ctx, map[string]any{
					"operation": "search_code",
					"query":     "org:my-org",
					"api_base":  srv.URL,
				})
				require.Error(t, err)
				assert.Equal(t, int32(0), serverHits.Load())
				assert.Len(t, svc.getRequests(), 1)
				assert.Contains(t, err.Error(), "not authenticated with GitHub: run 'scafctl auth login github', set GITHUB_TOKEN, or pass 'token'")
				if tc.wantErrSub != "" {
					assert.Contains(t, err.Error(), tc.wantErrSub)
				}
			})
		}
	})

	t.Run("cancelled or deadline-exceeded context propagates cancellation instead of auth guidance", func(t *testing.T) {
		t.Parallel()

		var serverHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			serverHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)

		_, hc := startTestAuthHostClient(t, func(_ *proto.GetAuthTokenRequest) (*proto.GetAuthTokenResponse, error) {
			return nil, status.Error(codes.DeadlineExceeded, "host RPC deadline exceeded")
		})

		p := newProvider()
		p.allowPrivateIPs = true

		ctx := sdkplugin.WithHostClient(context.Background(), hc)
		_, err := p.execute(ctx, map[string]any{
			"operation": "search_code",
			"query":     "org:my-org",
			"api_base":  srv.URL,
		})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "not authenticated with GitHub")
		assert.Equal(t, int32(0), serverHits.Load())
	})

	t.Run("authenticated HostClient prefetches once across paginated search_code and propagates 401 refresh", func(t *testing.T) {
		t.Parallel()

		var authHeaders []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeaders = append(authHeaders, r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			page := r.URL.Query().Get("page")
			if page == "1" && r.Header.Get("Authorization") == "Bearer initial-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "token expired"})
				return
			}
			if page == "1" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/search/code?page=2>; rel="next"`, r.Host))
				_ = json.NewEncoder(w).Encode(map[string]any{
					"total_count":        float64(2),
					"incomplete_results": false,
					"items":              []any{map[string]any{"path": "a.go"}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":        float64(2),
				"incomplete_results": false,
				"items":              []any{map[string]any{"path": "b.go"}},
			})
		}))
		t.Cleanup(srv.Close)

		svc, hc := startTestAuthHostClient(t, func(req *proto.GetAuthTokenRequest) (*proto.GetAuthTokenResponse, error) {
			if req.ForceRefresh {
				return &proto.GetAuthTokenResponse{AccessToken: "refreshed-tok"}, nil
			}
			return &proto.GetAuthTokenResponse{AccessToken: "initial-tok"}, nil
		})

		p := newProvider()
		p.allowPrivateIPs = true

		ctx := sdkplugin.WithHostClient(context.Background(), hc)
		out, err := p.execute(ctx, map[string]any{
			"operation":   "search_code",
			"query":       "org:my-org",
			"per_page":    1,
			"max_results": 2,
			"api_base":    srv.URL,
		})
		require.NoError(t, err)
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Len(t, res["items"].([]any), 2)

		assert.Equal(t, []string{"Bearer initial-tok", "Bearer refreshed-tok", "Bearer refreshed-tok"}, authHeaders)
		reqs := svc.getRequests()
		require.Len(t, reqs, 2)
		assert.False(t, reqs[0].ForceRefresh)
		assert.True(t, reqs[1].ForceRefresh)
	})

	t.Run("custom WithClient without auth hook surfaces login guidance on 401 and 403", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			code int
			msg  string
		}{
			{code: http.StatusUnauthorized, msg: "Requires authentication"},
			{code: http.StatusForbidden, msg: "API rate limit exceeded"},
		} {
			t.Run(fmt.Sprintf("HTTP_%d", tc.code), func(t *testing.T) {
				t.Parallel()

				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.Empty(t, r.Header.Get("Authorization"))
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.code)
					_ = json.NewEncoder(w).Encode(map[string]any{"message": tc.msg})
				}))
				t.Cleanup(srv.Close)

				svc, unauthHC := startTestAuthHostClient(t, func(_ *proto.GetAuthTokenRequest) (*proto.GetAuthTokenResponse, error) {
					return &proto.GetAuthTokenResponse{Error: "not logged in"}, nil
				})

				customClient := httpc.NewClient(&httpc.ClientConfig{
					EnableCache: false,
					RetryMax:    0,
					IPPolicy:    httpc.AllowAllPrivateIPs(),
				})
				t.Cleanup(func() { _ = customClient.Close() })

				p := newProvider(WithClient(customClient))
				ctx := sdkplugin.WithHostClient(context.Background(), unauthHC)

				_, err := p.execute(ctx, map[string]any{
					"operation": "search_code",
					"query":     "org:my-org",
					"api_base":  srv.URL,
				})
				require.Error(t, err)
				assert.Contains(t, err.Error(), fmt.Sprintf("not authenticated with GitHub (HTTP %d): run 'scafctl auth login github', set GITHUB_TOKEN, or pass 'token'", tc.code))
				assert.Contains(t, err.Error(), tc.msg)
				var re *restError
				require.ErrorAs(t, err, &re)
				assert.Equal(t, tc.code, re.StatusCode)
				assert.Empty(t, svc.getRequests())
			})
		}
	})

	t.Run("search_repos and search_issues succeed unauthenticated against public API", func(t *testing.T) {
		t.Parallel()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Empty(t, r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":        float64(1),
				"incomplete_results": false,
				"items":              []any{map[string]any{"id": 1}},
			})
		}))
		t.Cleanup(srv.Close)

		_, unauthHC := startTestAuthHostClient(t, func(_ *proto.GetAuthTokenRequest) (*proto.GetAuthTokenResponse, error) {
			return &proto.GetAuthTokenResponse{Error: "not logged in"}, nil
		})

		p := newProvider()
		p.allowPrivateIPs = true
		ctx := sdkplugin.WithHostClient(context.Background(), unauthHC)

		for _, op := range []string{"search_repos", "search_issues"} {
			out, err := p.execute(ctx, map[string]any{
				"operation": op,
				"query":     "topic:scafctl",
				"api_base":  srv.URL,
			})
			require.NoError(t, err)
			res := out.Data.(map[string]any)["result"].(map[string]any)
			assert.Equal(t, 1, res["total_count"])
		}
	})
}

func TestSearchOperations_ResponseFormatErrors(t *testing.T) {
	t.Parallel()

	t.Run("rejects non-object JSON payload", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`["unexpected"]`))
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation": "search_repos",
			"query":     "test",
			"api_base":  baseURL,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unexpected search_repos response format")
	})

	t.Run("rejects non-array items field", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"total_count": 1, "incomplete_results": false, "items": "invalid"}`))
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation": "search_issues",
			"query":     "test",
			"api_base":  baseURL,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "'items' is not an array")
	})
}

func TestPlugin_DescribeWhatIf_ScopeVariants(t *testing.T) {
	t.Parallel()

	plug := NewPlugin()
	secretVal := "ghp_secret_whatif_check" //nolint:gosec // synthetic test credential

	tests := []struct {
		name   string
		inputs map[string]any
		want   string
	}{
		{
			name:   "search_repos without owner or repo omits on and slash",
			inputs: map[string]any{"operation": "search_repos", "query": "org:my-org", "token": secretVal},
			want:   "Would perform GitHub search_repos",
		},
		{
			name:   "search_code without owner or repo omits on and slash",
			inputs: map[string]any{"operation": "search_code", "query": "func main"},
			want:   "Would perform GitHub search_code",
		},
		{
			name:   "search_issues without owner or repo omits on and slash",
			inputs: map[string]any{"operation": "search_issues", "query": "is:open"},
			want:   "Would perform GitHub search_issues",
		},
		{
			name:   "owner-only operation omits trailing slash",
			inputs: map[string]any{"operation": "list_org_repos", "owner": "my-org"},
			want:   "Would perform GitHub list_org_repos on my-org",
		},
		{
			name:   "repo-only operation omits leading slash",
			inputs: map[string]any{"operation": "create_repo", "repo": "my-repo"},
			want:   "Would perform GitHub create_repo on my-repo",
		},
		{
			name:   "both owner and repo formats owner/repo",
			inputs: map[string]any{"operation": "get_repo", "owner": "my-org", "repo": "my-repo"},
			want:   "Would perform GitHub get_repo on my-org/my-repo",
		},
		{
			name:   "whitespace owner and repo treated as empty",
			inputs: map[string]any{"operation": "api_call", "owner": "   ", "repo": "\t"},
			want:   "Would perform GitHub api_call",
		},
		{
			name:   "empty operation and empty target",
			inputs: map[string]any{},
			want:   "Would perform GitHub operation",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := plug.DescribeWhatIf(context.Background(), ProviderName, tc.inputs)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
			assert.NotContains(t, got, secretVal)
		})
	}
}

func TestValidateOperationScope_ThreeTierGuards(t *testing.T) {
	t.Parallel()

	p := newProvider()

	for _, op := range []string{"search_repos", "search_code", "search_issues"} {
		assert.True(t, noOwnerRepoOperations[op], "%s must be registered in noOwnerRepoOperations", op)
		assert.True(t, readOperations[op], "%s must be registered in readOperations", op)
		assert.Contains(t, allOperations, op)
	}

	t.Run("search operations succeed dry-run without owner or repo", func(t *testing.T) {
		t.Parallel()
		dryCtx := sdkprovider.WithDryRun(context.Background(), true)
		for _, op := range []string{"search_repos", "search_code", "search_issues"} {
			out, err := p.execute(dryCtx, map[string]any{
				"operation": op,
				"query":     "org:my-org",
			})
			require.NoError(t, err)
			res := out.Data.(map[string]any)["result"].(map[string]any)
			assert.Equal(t, true, res["dry_run"])
			assert.Equal(t, op, res["operation"])
		}
	})

	t.Run("default repo-scoped operation requires both owner and repo", func(t *testing.T) {
		t.Parallel()
		_, err := p.execute(context.Background(), map[string]any{
			"operation": "get_repo",
			"owner":     "my-org",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "github: 'owner' and 'repo' are required for get_repo operation")
	})

	t.Run("orgScoped tier requires owner without requiring repo", func(t *testing.T) {
		t.Parallel()
		orgSet := map[string]bool{"list_org_repos": true}

		err := validateOperationScopeWithSets("list_org_repos", "", "", noOwnerRepoOperations, orgSet)
		require.Error(t, err)
		assert.EqualError(t, err, "github: 'owner' is required for list_org_repos operation")

		err = validateOperationScopeWithSets("list_org_repos", "   ", "ignored", noOwnerRepoOperations, orgSet)
		require.Error(t, err)
		assert.EqualError(t, err, "github: 'owner' is required for list_org_repos operation")

		err = validateOperationScopeWithSets("list_org_repos", "my-org", "", noOwnerRepoOperations, orgSet)
		assert.NoError(t, err)
	})
}

func BenchmarkProvider_Execute_SearchRepos_DryRun(b *testing.B) {
	p := newProvider()
	ctx := sdkprovider.WithDryRun(context.Background(), true)
	inputs := map[string]any{
		"operation":   "search_repos",
		"query":       "org:my-org topic:scafctl",
		"search_sort": "updated",
		"order":       "desc",
		"max_results": 50,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, _ = p.execute(ctx, inputs)
	}
}
