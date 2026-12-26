// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ─── Label Tests ─────────────────────────────────────────────────────────────

func TestProvider_Execute_ListLabels(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Contains(t, r.URL.Path, "/repos/test-org/test-repo/labels")

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]any{ //nolint:errcheck,gosec
			map[string]any{"name": "bug", "color": "d73a4a"},
			map[string]any{"name": "enhancement", "color": "a2eeef"},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_labels",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	require.NotNil(t, output)
	result := output.Data.(map[string]any)["result"]
	labels := result.([]any)
	assert.Len(t, labels, 2)
}

func TestProvider_Execute_CreateLabel(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/labels", r.URL.Path)

		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck,gosec
		assert.Equal(t, "bug", body["name"])
		assert.Equal(t, "d73a4a", body["color"])

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"name": "bug", "color": "d73a4a", "id": float64(1)}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":  "create_label",
		"owner":      "test-org",
		"repo":       "test-repo",
		"api_base":   baseURL,
		"label_name": "bug",
		"color":      "d73a4a",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestProvider_Execute_DeleteLabel(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/labels/bug", r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":  "delete_label",
		"owner":      "test-org",
		"repo":       "test-repo",
		"api_base":   baseURL,
		"label_name": "bug",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestExecuteCreateLabel_MissingName(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeCreateLabel(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "label_name")
}

func TestExecuteDeleteLabel_MissingName(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeDeleteLabel(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "label_name")
}

func TestProvider_Execute_AddLabelsToIssue(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/issues/5/labels", r.URL.Path)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]any{ //nolint:errcheck,gosec
			map[string]any{"name": "bug"},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "add_labels_to_issue",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
		"number":    float64(5),
		"labels":    []any{"bug"},
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestExecuteAddLabelsToIssue_MissingNumber(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeAddLabelsToIssue(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{
		"labels": []any{"bug"},
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "number")
}

func TestExecuteRemoveLabelFromIssue_MissingLabel(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeRemoveLabelFromIssue(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{
		"number": float64(5),
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "label_name")
}

// ─── Milestone Tests ─────────────────────────────────────────────────────────

func TestProvider_Execute_ListMilestones(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Contains(t, r.URL.Path, "/repos/test-org/test-repo/milestones")

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]any{ //nolint:errcheck,gosec
			map[string]any{"title": "v1.0", "number": float64(1)},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_milestones",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	require.NotNil(t, output)
	result := output.Data.(map[string]any)["result"]
	milestones := result.([]any)
	assert.Len(t, milestones, 1)
}

func TestProvider_Execute_CreateMilestone(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/milestones", r.URL.Path)

		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck,gosec
		assert.Equal(t, "v1.0", body["title"])

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"title": "v1.0", "number": float64(1)}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "create_milestone",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
		"title":     "v1.0",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestExecuteCreateMilestone_MissingTitle(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeCreateMilestone(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "title")
}

func TestExecuteUpdateMilestone_MissingNumber(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeUpdateMilestone(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{
		"title": "v2.0",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "milestone_number")
}

func TestExecuteDeleteMilestone_MissingNumber(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeDeleteMilestone(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "milestone_number")
}

// ─── Update Label Tests ──────────────────────────────────────────────────────

func TestProvider_Execute_UpdateLabel(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/labels/old-name", r.URL.Path)

		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck,gosec
		assert.Equal(t, "new-name", body["new_name"])
		assert.Equal(t, "ff0000", body["color"])

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"name": "new-name", "color": "ff0000"}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":      "update_label",
		"owner":          "test-org",
		"repo":           "test-repo",
		"api_base":       baseURL,
		"label_name":     "old-name",
		"new_label_name": "new-name",
		"color":          "ff0000",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestExecuteUpdateLabel_MissingName(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeUpdateLabel(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "label_name")
}

func TestProvider_Execute_UpdateLabel_DotSegmentsAndDescriptionClearing(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	var patchBody map[string]any
	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.NoError(t, json.NewDecoder(r.Body).Decode(&patchBody))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "bug"})
	})

	for _, badNewName := range []string{".", ".."} {
		_, err := p.execute(context.Background(), map[string]any{
			"operation":      "update_label",
			"owner":          "test-org",
			"repo":           "test-repo",
			"api_base":       baseURL,
			"label_name":     "bug",
			"new_label_name": badNewName,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "dot segments are not allowed")
	}
	assert.Zero(t, calls.Load())

	_, err := p.execute(context.Background(), map[string]any{
		"operation":  "update_label",
		"owner":      "test-org",
		"repo":       "test-repo",
		"api_base":   baseURL,
		"label_name": "bug",
		"color":      "d73a4a",
	})
	require.NoError(t, err)
	assert.NotContains(t, patchBody, "description", "omitted label_description must not send description in PATCH")

	_, err = p.execute(context.Background(), map[string]any{
		"operation":         "update_label",
		"owner":             "test-org",
		"repo":              "test-repo",
		"api_base":          baseURL,
		"label_name":        "bug",
		"label_description": "",
	})
	require.NoError(t, err)
	descVal, hasDesc := patchBody["description"]
	assert.True(t, hasDesc)
	assert.Equal(t, "", descVal)
}

// ─── Remove Label from Issue Tests ───────────────────────────────────────────

func TestProvider_Execute_RemoveLabelFromIssue(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/issues/5/labels/bug", r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":  "remove_label_from_issue",
		"owner":      "test-org",
		"repo":       "test-repo",
		"api_base":   baseURL,
		"number":     float64(5),
		"label_name": "bug",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Update Milestone Tests ──────────────────────────────────────────────────

func TestProvider_Execute_UpdateMilestone(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/milestones/1", r.URL.Path)

		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck,gosec
		assert.Equal(t, "v2.0", body["title"])

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"number": float64(1), "title": "v2.0"}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":        "update_milestone",
		"owner":            "test-org",
		"repo":             "test-repo",
		"api_base":         baseURL,
		"milestone_number": float64(1),
		"title":            "v2.0",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Delete Milestone Tests ──────────────────────────────────────────────────

func TestProvider_Execute_DeleteMilestone(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/milestones/1", r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":        "delete_milestone",
		"owner":            "test-org",
		"repo":             "test-repo",
		"api_base":         baseURL,
		"milestone_number": float64(1),
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Benchmarks ──────────────────────────────────────────────────────────────

func BenchmarkLabelMilestoneValidation(b *testing.B) {
	p := newProvider()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, _ = p.executeCreateLabel(context.Background(), nil, "https://api.github.com", "o", "r", map[string]any{})
		_, _ = p.executeCreateMilestone(context.Background(), nil, "https://api.github.com", "o", "r", map[string]any{})
	}
}

func TestProvider_Execute_CreateLabel_Upsert(t *testing.T) {
	t.Parallel()

	t.Run("upsert true creates directly when POST returns 201", func(t *testing.T) {
		t.Parallel()

		var postCount atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			postCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "triage", "color": "0e8a16"})
		})

		output, err := p.execute(context.Background(), map[string]any{
			"operation":  "create_label",
			"owner":      "test-org",
			"repo":       "test-repo",
			"api_base":   baseURL,
			"label_name": "triage",
			"color":      "0e8a16",
			"upsert":     true,
		})
		require.NoError(t, err)
		assert.Equal(t, int32(1), postCount.Load())
		assert.Equal(t, true, output.Data.(map[string]any)["success"])
	})

	t.Run("upsert true falls back to PATCH on HTTP 422 with escaped label name", func(t *testing.T) {
		t.Parallel()

		var patchPath string
		var patchBody map[string]any
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodPost {
				assert.Equal(t, "/repos/my%20org/my.repo/labels", r.URL.EscapedPath())
				w.WriteHeader(http.StatusUnprocessableEntity)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "Validation Failed"})
				return
			}
			assert.Equal(t, http.MethodPatch, r.Method)
			patchPath = r.URL.EscapedPath()
			require.NoError(t, json.NewDecoder(r.Body).Decode(&patchBody))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":        "area/api docs",
				"color":       "0052cc",
				"description": "Updated description",
			})
		})

		output, err := p.execute(context.Background(), map[string]any{
			"operation":         "create_label",
			"owner":             "my org",
			"repo":              "my.repo",
			"api_base":          baseURL,
			"label_name":        "area/api docs",
			"color":             "0052cc",
			"label_description": "Updated description",
			"upsert":            true,
		})
		require.NoError(t, err)
		assert.Equal(t, "/repos/my%20org/my.repo/labels/area%2Fapi%20docs", patchPath)
		assert.Equal(t, "0052cc", patchBody["color"])
		assert.Equal(t, "Updated description", patchBody["description"])
		res := output.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, "area/api docs", res["name"])
	})

	t.Run("upsert true allows clearing existing label_description with empty string and omits when unset", func(t *testing.T) {
		t.Parallel()

		var patchBody map[string]any
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodPost {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "Validation Failed"})
				return
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&patchBody))
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "bug"})
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation":  "create_label",
			"owner":      "test-org",
			"repo":       "test-repo",
			"api_base":   baseURL,
			"label_name": "bug",
			"color":      "d73a4a",
			"upsert":     true,
		})
		require.NoError(t, err)
		assert.NotContains(t, patchBody, "description", "omitted label_description must not send description in PATCH")

		_, err = p.execute(context.Background(), map[string]any{
			"operation":         "create_label",
			"owner":             "test-org",
			"repo":              "test-repo",
			"api_base":          baseURL,
			"label_name":        "bug",
			"label_description": "",
			"upsert":            true,
		})
		require.NoError(t, err)
		descVal, hasDesc := patchBody["description"]
		assert.True(t, hasDesc, "explicit empty label_description must be forwarded in PATCH to clear it")
		assert.Equal(t, "", descVal)
	})

	t.Run("upsert true returns error preserving both create 422 and PATCH error when PATCH fallback fails", func(t *testing.T) {
		t.Parallel()

		for _, patchStatus := range []int{http.StatusForbidden, http.StatusNotFound} {
			p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodPost {
					w.WriteHeader(http.StatusUnprocessableEntity)
					_ = json.NewEncoder(w).Encode(map[string]any{"message": "Validation Failed"})
					return
				}
				w.WriteHeader(patchStatus)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": http.StatusText(patchStatus)})
			})

			_, err := p.execute(context.Background(), map[string]any{
				"operation":  "create_label",
				"owner":      "test-org",
				"repo":       "test-repo",
				"api_base":   baseURL,
				"label_name": "bug",
				"upsert":     true,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "updating existing label")
			assert.Contains(t, err.Error(), "422")
		}
	})

	t.Run("mistyped inputs and dot segments fail before network call", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		})

		cases := []struct {
			name    string
			inputs  map[string]any
			wantErr string
		}{
			{
				name:    "non-bool upsert",
				inputs:  map[string]any{"operation": "create_label", "label_name": "bug", "upsert": "yes"},
				wantErr: "'upsert' must be a boolean",
			},
			{
				name:    "non-string color",
				inputs:  map[string]any{"operation": "create_label", "label_name": "bug", "color": 123456},
				wantErr: "'color' must be a string",
			},
			{
				name:    "non-string label_description",
				inputs:  map[string]any{"operation": "create_label", "label_name": "bug", "label_description": 42},
				wantErr: "'label_description' must be a string",
			},
			{
				name:    "dot-segment label_name on delete_label",
				inputs:  map[string]any{"operation": "delete_label", "label_name": ".."},
				wantErr: "dot segments are not allowed",
			},
			{
				name:    "dot-segment owner on create_label",
				inputs:  map[string]any{"operation": "create_label", "owner": "..", "label_name": "bug"},
				wantErr: "dot segments are not allowed",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				in := map[string]any{
					"owner":    "test-org",
					"repo":     "test-repo",
					"api_base": baseURL,
				}
				for k, v := range tc.inputs {
					in[k] = v
				}
				_, err := p.execute(context.Background(), in)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			})
		}
		assert.Zero(t, calls.Load())
	})

	t.Run("upsert true does not PATCH on non-422 POST error", func(t *testing.T) {
		t.Parallel()

		var patchCount atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPatch {
				patchCount.Add(1)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Forbidden"})
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation":  "create_label",
			"owner":      "test-org",
			"repo":       "test-repo",
			"api_base":   baseURL,
			"label_name": "bug",
			"upsert":     true,
		})
		require.Error(t, err)
		assert.Zero(t, patchCount.Load())
	})

	t.Run("upsert false or omitted fails on HTTP 422 without PATCH", func(t *testing.T) {
		t.Parallel()

		for _, upsertVal := range []any{nil, false} {
			var patchCount atomic.Int32
			p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPatch {
					patchCount.Add(1)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "Validation Failed"})
			})

			inputs := map[string]any{
				"operation":  "create_label",
				"owner":      "test-org",
				"repo":       "test-repo",
				"api_base":   baseURL,
				"label_name": "bug",
			}
			if upsertVal != nil {
				inputs["upsert"] = upsertVal
			}
			_, err := p.execute(context.Background(), inputs)
			require.Error(t, err)
			assert.Zero(t, patchCount.Load())
		}
	})

	t.Run("schema accepts upsert boolean", func(t *testing.T) {
		t.Parallel()

		p := newProvider()
		require.NoError(t, sdkprovider.NewSchemaValidator().ValidateInputs(map[string]any{
			"operation":  "create_label",
			"owner":      "my-org",
			"repo":       "my-repo",
			"label_name": "bug",
			"color":      "d73a4a",
			"upsert":     true,
		}, p.Descriptor().Schema))
	})
}
