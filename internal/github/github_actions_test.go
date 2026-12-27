// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ─── Dispatch Workflow Tests ─────────────────────────────────────────────────

func TestProvider_Execute_DispatchWorkflow(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/actions/workflows/ci.yml/dispatches", r.URL.Path)

		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck,gosec
		assert.Equal(t, "main", body["ref"])

		w.WriteHeader(http.StatusNoContent)
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":   "dispatch_workflow",
		"owner":       "test-org",
		"repo":        "test-repo",
		"api_base":    baseURL,
		"workflow_id": "ci.yml",
		"ref":         "main",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestExecuteDispatchWorkflow_MissingWorkflowID(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeDispatchWorkflow(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{
		"ref": "main",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "workflow_id")
}

func TestExecuteDispatchWorkflow_MissingRef(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeDispatchWorkflow(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{
		"workflow_id": "ci.yml",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "ref")
}

// ─── List Workflow Runs Tests ────────────────────────────────────────────────

func TestProvider_Execute_ListWorkflowRuns(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Contains(t, r.URL.Path, "/repos/test-org/test-repo/actions/runs")

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
			"total_count":   float64(1),
			"workflow_runs": []any{map[string]any{"id": float64(1), "status": "completed"}},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_workflow_runs",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, float64(1), result["total_count"])
}

// ─── Cancel/Rerun Workflow Tests ─────────────────────────────────────────────

func TestExecuteCancelWorkflowRun_MissingRunID(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeCancelWorkflowRun(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "run_id")
}

func TestExecuteRerunWorkflow_MissingRunID(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeRerunWorkflow(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "run_id")
}

// ─── Variable Tests ──────────────────────────────────────────────────────────

func TestProvider_Execute_ListRepoVariables(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Contains(t, r.URL.Path, "/repos/test-org/test-repo/actions/variables")

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
			"total_count": float64(1),
			"variables":   []any{map[string]any{"name": "MY_VAR", "value": "hello"}},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_repo_variables",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, float64(1), result["total_count"])
}

func TestExecuteCreateOrUpdateVariable_MissingName(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeCreateOrUpdateVariable(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{
		"variable_value": "val",
	})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "variable_name")
}

func TestExecuteDeleteVariable_MissingName(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeDeleteVariable(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "variable_name")
}

// ─── Environment Tests ───────────────────────────────────────────────────────

func TestProvider_Execute_ListEnvironments(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/environments", r.URL.Path)
		assert.Equal(t, "30", r.URL.Query().Get("per_page"))

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
			"total_count":  float64(1),
			"environments": []any{map[string]any{"name": "production"}},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_environments",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, float64(1), result["total_count"])
}

func TestExecuteCreateOrUpdateEnvironment_MissingName(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeCreateOrUpdateEnvironment(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "environment_name")
}

func TestExecuteDeleteEnvironment_MissingName(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeDeleteEnvironment(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "environment_name")
}

// ─── Repo Settings Tests ─────────────────────────────────────────────────────

func TestProvider_Execute_UpdateRepo(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo", r.URL.Path)

		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck,gosec
		assert.Equal(t, "new description", body["description"])
		assert.Equal(t, true, body["has_wiki"])

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"name": "test-repo"}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":   "update_repo",
		"owner":       "test-org",
		"repo":        "test-repo",
		"api_base":    baseURL,
		"description": "new description",
		"has_wiki":    true,
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestProvider_Execute_ListTopics(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/topics", r.URL.Path)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
			"names": []any{"go", "cli"},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_topics",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	names := result["names"].([]any)
	assert.Len(t, names, 2)
}

func TestProvider_Execute_ForkRepo(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/upstream-org/upstream-repo/forks", r.URL.Path)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]any{"full_name": "my-org/upstream-repo"}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":    "fork_repo",
		"owner":        "upstream-org",
		"repo":         "upstream-repo",
		"api_base":     baseURL,
		"organization": "my-org",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestExecuteCreateFromTemplate_MissingNewName(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeCreateFromTemplate(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "new_repo_name")
}

// ─── Cancel Workflow Run ─────────────────────────────────────────────────────

func TestProvider_Execute_CancelWorkflowRun(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/actions/runs/123/cancel", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		w.Write([]byte(`{}`)) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "cancel_workflow_run",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
		"run_id":    float64(123),
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Rerun Workflow ──────────────────────────────────────────────────────────

func TestProvider_Execute_RerunWorkflow(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/actions/runs/456/rerun", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte(`{}`)) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "rerun_workflow",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
		"run_id":    float64(456),
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Create or Update Variable ───────────────────────────────────────────────

func TestProvider_Execute_CreateOrUpdateVariable(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		// First call is PATCH (update attempt), respond with success
		if r.Method == http.MethodPatch {
			assert.Equal(t, "/repos/test-org/test-repo/actions/variables/MY_VAR", r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		t.Errorf("unexpected method: %s", r.Method)
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":      "create_or_update_variable",
		"owner":          "test-org",
		"repo":           "test-repo",
		"api_base":       baseURL,
		"variable_name":  "MY_VAR",
		"variable_value": "my-value",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestProvider_Execute_CreateOrUpdateVariable_CreateFallback(t *testing.T) {
	t.Parallel()

	callCount := 0
	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		callCount++
		if r.Method == http.MethodPatch {
			// Variable doesn't exist - return 404
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"message":"Not Found"}`)) //nolint:errcheck,gosec
			return
		}
		if r.Method == http.MethodPost {
			assert.Equal(t, "/repos/test-org/test-repo/actions/variables", r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"name":"MY_VAR","value":"my-value"}`)) //nolint:errcheck,gosec
			return
		}
		t.Errorf("unexpected method: %s", r.Method)
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":      "create_or_update_variable",
		"owner":          "test-org",
		"repo":           "test-repo",
		"api_base":       baseURL,
		"variable_name":  "MY_VAR",
		"variable_value": "my-value",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
	assert.Equal(t, 2, callCount, "should have made PATCH then POST")
}

func TestProvider_Execute_CreateOrUpdateVariable_NoFallbackOnNon404(t *testing.T) {
	t.Parallel()

	callCount := 0
	p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
		callCount++
		// Return 403 Forbidden -- should NOT trigger create fallback
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"message":"Resource not accessible by integration"}`)) //nolint:errcheck,gosec
	})

	_, err := p.execute(context.Background(), map[string]any{
		"operation":      "create_or_update_variable",
		"owner":          "test-org",
		"repo":           "test-repo",
		"api_base":       baseURL,
		"variable_name":  "MY_VAR",
		"variable_value": "my-value",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "updating variable")
	assert.Equal(t, 1, callCount, "should have made only the PATCH call, no POST fallback")
}

// ─── Delete Variable ─────────────────────────────────────────────────────────

func TestProvider_Execute_DeleteVariable(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/actions/variables/MY_VAR", r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":     "delete_variable",
		"owner":         "test-org",
		"repo":          "test-repo",
		"api_base":      baseURL,
		"variable_name": "MY_VAR",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Create or Update Environment ────────────────────────────────────────────

func TestProvider_Execute_CreateOrUpdateEnvironment(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/environments/staging", r.URL.Path)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"name": "staging"}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":        "create_or_update_environment",
		"owner":            "test-org",
		"repo":             "test-repo",
		"api_base":         baseURL,
		"environment_name": "staging",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Delete Environment ──────────────────────────────────────────────────────

func TestProvider_Execute_DeleteEnvironment(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/environments/staging", r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":        "delete_environment",
		"owner":            "test-org",
		"repo":             "test-repo",
		"api_base":         baseURL,
		"environment_name": "staging",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Replace Topics ──────────────────────────────────────────────────────────

func TestProvider_Execute_ReplaceTopics(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/topics", r.URL.Path)

		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck,gosec
		names := body["names"].([]any)
		assert.Len(t, names, 2)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"names": []string{"go", "cli"}}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "replace_topics",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
		"topics":    []any{"go", "cli"},
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestProvider_Execute_ReplaceTopics_Empty(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"names": []string{}}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "replace_topics",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Create from Template ────────────────────────────────────────────────────

func TestProvider_Execute_CreateFromTemplate(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/template-org/template-repo/generate", r.URL.Path)

		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck,gosec
		assert.Equal(t, "new-project", body["name"])
		assert.Equal(t, "my-org", body["owner"])

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"full_name": "my-org/new-project"}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":     "create_from_template",
		"owner":         "template-org",
		"repo":          "template-repo",
		"api_base":      baseURL,
		"new_repo_name": "new-project",
		"new_owner":     "my-org",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Update Repo ─────────────────────────────────────────────────────────────

func TestProvider_Execute_UpdateRepo_BoolSettings(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo", r.URL.Path)

		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body) //nolint:errcheck,gosec
		assert.Equal(t, false, body["has_wiki"])
		assert.Equal(t, true, body["allow_squash_merge"])
		assert.Equal(t, true, body["has_issues"])
		assert.Equal(t, false, body["has_projects"])
		assert.Equal(t, true, body["allow_merge_commit"])
		assert.Equal(t, false, body["allow_rebase_merge"])
		assert.Equal(t, true, body["delete_branch_on_merge"])
		assert.Equal(t, false, body["archived"])
		assert.Equal(t, "Updated desc", body["description"])
		assert.Equal(t, "https://example.com", body["homepage"])
		assert.Equal(t, "private", body["visibility"])
		assert.Equal(t, "develop", body["default_branch"])

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"full_name": "test-org/test-repo"}) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":              "update_repo",
		"owner":                  "test-org",
		"repo":                   "test-repo",
		"api_base":               baseURL,
		"has_wiki":               false,
		"allow_squash_merge":     true,
		"has_issues":             true,
		"has_projects":           false,
		"allow_merge_commit":     true,
		"allow_rebase_merge":     false,
		"delete_branch_on_merge": true,
		"archived":               false,
		"description":            "Updated desc",
		"homepage":               "https://example.com",
		"visibility":             "private",
		"default_branch":         "develop",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

// ─── Custom Properties Tests ─────────────────────────────────────────────────

func TestProvider_Execute_ListCustomProperties(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/properties/values", r.URL.Path)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]map[string]any{ //nolint:errcheck,gosec
			{"property_name": "environment", "value": "production"},
			{"property_name": "team", "value": "platform"},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_custom_properties",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"]
	props := result.([]any)
	assert.Len(t, props, 2)
}

func TestProvider_Execute_SetCustomProperties(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPatch, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/properties/values", r.URL.Path)

		body, _ := io.ReadAll(r.Body)
		var req map[string]any
		json.Unmarshal(body, &req) //nolint:errcheck,gosec
		props := req["properties"].([]any)
		assert.NotEmpty(t, props)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNoContent)
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "set_custom_properties",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
		"properties": map[string]any{
			"environment": "staging",
			"team":        "platform",
		},
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestProvider_Execute_SetCustomProperties_MissingProperties(t *testing.T) {
	t.Parallel()

	p, _ := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	_, err := p.execute(context.Background(), map[string]any{
		"operation": "set_custom_properties",
		"owner":     "test-org",
		"repo":      "test-repo",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "properties")
}

func BenchmarkActionsValidation(b *testing.B) {
	p := newProvider()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, _ = p.executeDispatchWorkflow(context.Background(), nil, "https://api.github.com", "o", "r", map[string]any{})
		_, _ = p.executeDeleteVariable(context.Background(), nil, "https://api.github.com", "o", "r", map[string]any{})
		_, _ = p.executeDeleteEnvironment(context.Background(), nil, "https://api.github.com", "o", "r", map[string]any{})
		_, _ = p.executeSetRepoActionsPermissions(context.Background(), nil, "https://api.github.com", "o", "r", map[string]any{})
	}
}

// ─── Actions & Workflow Permissions Tests ────────────────────────────────────

func TestActionsGovernance_RegistrationAndSchema(t *testing.T) {
	t.Parallel()

	p := newProvider()
	writeOps := p.Descriptor().WriteOperations
	schema := p.Descriptor().Schema
	validator := sdkprovider.NewSchemaValidator()

	expectedRead := []string{
		"get_repo_actions_permissions",
		"get_org_actions_permissions",
		"get_repo_workflow_permissions",
		"get_org_workflow_permissions",
		"list_environment_variables",
		"list_repo_secrets",
		"list_environment_secrets",
	}
	expectedWrite := []string{
		"set_repo_actions_permissions",
		"set_org_actions_permissions",
		"set_repo_workflow_permissions",
		"set_org_workflow_permissions",
		"create_or_update_environment_variable",
		"delete_environment_variable",
	}
	expectedOrgScoped := []string{
		"get_org_actions_permissions",
		"set_org_actions_permissions",
		"get_org_workflow_permissions",
		"set_org_workflow_permissions",
	}

	for _, op := range expectedRead {
		assert.Contains(t, allOperations, op)
		assert.True(t, readOperations[op], "%s must be in readOperations", op)
		assert.NotContains(t, writeOps, op)
	}
	for _, op := range expectedWrite {
		assert.Contains(t, allOperations, op)
		assert.False(t, readOperations[op], "%s must not be in readOperations", op)
		assert.Contains(t, writeOps, op)
	}
	for _, op := range expectedOrgScoped {
		assert.True(t, orgScopedOperations[op], "%s must be in orgScopedOperations", op)
	}
	assert.Len(t, orgScopedOperations, 19)

	// Verify schema accepts both object and explicit nil for deployment_branch_policy.
	require.NoError(t, validator.ValidateInputs(map[string]any{
		"operation":           "create_or_update_environment",
		"owner":               "my-org",
		"repo":                "my-repo",
		"environment_name":    "production",
		"prevent_self_review": true,
		"deployment_branch_policy": map[string]any{
			"protected_branches":     true,
			"custom_branch_policies": false,
		},
	}, schema))
	require.NoError(t, validator.ValidateInputs(map[string]any{
		"operation":                "create_or_update_environment",
		"owner":                    "my-org",
		"repo":                     "my-repo",
		"environment_name":         "production",
		"deployment_branch_policy": nil,
	}, schema))
	require.NoError(t, validator.ValidateInputs(map[string]any{
		"operation":            "set_org_actions_permissions",
		"owner":                "my-org",
		"enabled_repositories": "selected",
		"allowed_actions":      "selected",
		"sha_pinning_required": true,
		"github_owned_allowed": true,
		"verified_allowed":     false,
		"patterns_allowed":     []any{"actions/*"},
	}, schema))

	// Verify schema rejects malformed deployment_branch_policy shapes.
	assert.Error(t, validator.ValidateInputs(map[string]any{
		"operation":                "create_or_update_environment",
		"owner":                    "my-org",
		"repo":                     "my-repo",
		"environment_name":         "production",
		"deployment_branch_policy": map[string]any{"protected_branches": true},
	}, schema))
	assert.Error(t, validator.ValidateInputs(map[string]any{
		"operation":                "create_or_update_environment",
		"owner":                    "my-org",
		"repo":                     "my-repo",
		"environment_name":         "production",
		"deployment_branch_policy": map[string]any{"protected_branches": true, "custom_branch_policies": false, "extra": true},
	}, schema))
	assert.Error(t, validator.ValidateInputs(map[string]any{
		"operation":                "create_or_update_environment",
		"owner":                    "my-org",
		"repo":                     "my-repo",
		"environment_name":         "production",
		"deployment_branch_policy": "protected",
	}, schema))
}

func TestActionsAndWorkflowPermissions_HappyPaths(t *testing.T) {
	t.Parallel()

	t.Run("get_repo_actions_permissions", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/repos/my-org/my-repo/actions/permissions", r.URL.EscapedPath())
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"enabled":              true,
				"allowed_actions":      "selected",
				"sha_pinning_required": true,
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "get_repo_actions_permissions",
			"owner":     "my-org",
			"repo":      "my-repo",
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, true, res["enabled"])
		assert.Equal(t, "selected", res["allowed_actions"])
	})

	t.Run("set_repo_actions_permissions without selected-actions", func(t *testing.T) {
		t.Parallel()

		var putCount atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			putCount.Add(1)
			assert.Equal(t, http.MethodPut, r.Method)
			assert.Equal(t, "/repos/my-org/my-repo/actions/permissions", r.URL.EscapedPath())

			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, true, body["enabled"])
			assert.Equal(t, "local_only", body["allowed_actions"])
			assert.Equal(t, true, body["sha_pinning_required"])
			w.WriteHeader(http.StatusNoContent)
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":            "set_repo_actions_permissions",
			"owner":                "my-org",
			"repo":                 "my-repo",
			"actions_enabled":      true,
			"allowed_actions":      "local_only",
			"sha_pinning_required": true,
			"api_base":             baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, int32(1), putCount.Load())
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, true, res["updated"])
		_, hasSelected := res["selected_actions_updated"]
		assert.False(t, hasSelected)
	})

	t.Run("set_repo_actions_permissions with selected-actions and empty patterns_allowed", func(t *testing.T) {
		t.Parallel()

		var paths []string
		var selectedBody map[string]any
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPut, r.Method)
			paths = append(paths, r.URL.EscapedPath())
			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			if strings.HasSuffix(r.URL.EscapedPath(), "/selected-actions") {
				selectedBody = body
			}
			w.WriteHeader(http.StatusNoContent)
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":            "set_repo_actions_permissions",
			"owner":                "my-org",
			"repo":                 "my-repo",
			"actions_enabled":      true,
			"allowed_actions":      "selected",
			"github_owned_allowed": true,
			"verified_allowed":     false,
			"patterns_allowed":     []any{},
			"api_base":             baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{
			"/repos/my-org/my-repo/actions/permissions",
			"/repos/my-org/my-repo/actions/permissions/selected-actions",
		}, paths)
		assert.Equal(t, true, selectedBody["github_owned_allowed"])
		assert.Equal(t, false, selectedBody["verified_allowed"])
		patterns, ok := selectedBody["patterns_allowed"].([]any)
		require.True(t, ok, "explicit empty patterns_allowed must be serialized as JSON array")
		assert.Empty(t, patterns)

		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, true, res["selected_actions_updated"])
	})

	t.Run("get_org_actions_permissions omits repo", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/orgs/my-org/actions/permissions", r.URL.EscapedPath())
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"enabled_repositories": "selected",
				"allowed_actions":      "all",
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "get_org_actions_permissions",
			"owner":     "my-org",
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, "selected", res["enabled_repositories"])
	})

	t.Run("set_org_actions_permissions enabled_repositories and actions_enabled mapping", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name        string
			inputs      map[string]any
			wantEnabled string
			wantSecond  bool
		}{
			{
				name: "actions_enabled true maps to all",
				inputs: map[string]any{
					"actions_enabled": true,
				},
				wantEnabled: "all",
			},
			{
				name: "actions_enabled false maps to none",
				inputs: map[string]any{
					"actions_enabled": false,
				},
				wantEnabled: "none",
			},
			{
				name: "enabled_repositories selected with selected-actions",
				inputs: map[string]any{
					"enabled_repositories": "selected",
					"allowed_actions":      "selected",
					"patterns_allowed":     []string{"my-org/*"},
				},
				wantEnabled: "selected",
				wantSecond:  true,
			},
			{
				name: "matching actions_enabled and enabled_repositories allowed",
				inputs: map[string]any{
					"actions_enabled":      true,
					"enabled_repositories": "all",
				},
				wantEnabled: "all",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				var gotPaths []string
				var gotFirstBody map[string]any
				p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, http.MethodPut, r.Method)
					gotPaths = append(gotPaths, r.URL.EscapedPath())
					var body map[string]any
					require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					if r.URL.EscapedPath() == "/orgs/my-org/actions/permissions" {
						gotFirstBody = body
					}
					w.WriteHeader(http.StatusNoContent)
				})

				in := map[string]any{
					"operation": "set_org_actions_permissions",
					"owner":     "my-org",
					"api_base":  baseURL,
				}
				for k, v := range tc.inputs {
					in[k] = v
				}

				_, err := p.execute(context.Background(), in)
				require.NoError(t, err)
				assert.Equal(t, tc.wantEnabled, gotFirstBody["enabled_repositories"])
				if tc.wantSecond {
					assert.Equal(t, []string{
						"/orgs/my-org/actions/permissions",
						"/orgs/my-org/actions/permissions/selected-actions",
					}, gotPaths)
				} else {
					assert.Equal(t, []string{"/orgs/my-org/actions/permissions"}, gotPaths)
				}
			})
		}
	})

	t.Run("workflow permissions get and set for repo and org", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.EscapedPath() == "/repos/my-org/my-repo/actions/permissions/workflow":
				_ = json.NewEncoder(w).Encode(map[string]any{"default_workflow_permissions": "read", "can_approve_pull_request_reviews": false})
			case r.Method == http.MethodPut && r.URL.EscapedPath() == "/repos/my-org/my-repo/actions/permissions/workflow":
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.Equal(t, "read", body["default_workflow_permissions"])
				assert.Equal(t, false, body["can_approve_pull_request_reviews"])
				w.WriteHeader(http.StatusNoContent)
			case r.Method == http.MethodGet && r.URL.EscapedPath() == "/orgs/my-org/actions/permissions/workflow":
				_ = json.NewEncoder(w).Encode(map[string]any{"default_workflow_permissions": "write", "can_approve_pull_request_reviews": true})
			case r.Method == http.MethodPut && r.URL.EscapedPath() == "/orgs/my-org/actions/permissions/workflow":
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.Equal(t, true, body["can_approve_pull_request_reviews"])
				_, hasRole := body["default_workflow_permissions"]
				assert.False(t, hasRole)
				w.WriteHeader(http.StatusNoContent)
			default:
				t.Errorf("unexpected %s %s", r.Method, r.URL.EscapedPath())
			}
		})

		repoGet, err := p.execute(context.Background(), map[string]any{
			"operation": "get_repo_workflow_permissions",
			"owner":     "my-org",
			"repo":      "my-repo",
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, "read", repoGet.Data.(map[string]any)["result"].(map[string]any)["default_workflow_permissions"])

		repoSet, err := p.execute(context.Background(), map[string]any{
			"operation":                        "set_repo_workflow_permissions",
			"owner":                            "my-org",
			"repo":                             "my-repo",
			"default_workflow_permissions":     "read",
			"can_approve_pull_request_reviews": false,
			"api_base":                         baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, true, repoSet.Data.(map[string]any)["success"])

		orgGet, err := p.execute(context.Background(), map[string]any{
			"operation": "get_org_workflow_permissions",
			"owner":     "my-org",
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, "write", orgGet.Data.(map[string]any)["result"].(map[string]any)["default_workflow_permissions"])

		orgSet, err := p.execute(context.Background(), map[string]any{
			"operation":                        "set_org_workflow_permissions",
			"owner":                            "my-org",
			"can_approve_pull_request_reviews": true,
			"api_base":                         baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, true, orgSet.Data.(map[string]any)["success"])
	})
}

func TestActionsAndWorkflowPermissions_ErrorsAndPartialFailures(t *testing.T) {
	t.Parallel()

	t.Run("pre-flight validation errors make zero network calls", func(t *testing.T) {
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
				name:    "set_repo_actions_permissions missing actions_enabled",
				inputs:  map[string]any{"operation": "set_repo_actions_permissions", "owner": "my-org", "repo": "my-repo"},
				wantErr: "'actions_enabled' is required",
			},
			{
				name:    "set_repo_actions_permissions non-bool actions_enabled",
				inputs:  map[string]any{"operation": "set_repo_actions_permissions", "owner": "my-org", "repo": "my-repo", "actions_enabled": "yes"},
				wantErr: "'actions_enabled' must be a boolean",
			},
			{
				name:    "set_repo_actions_permissions selected-action inputs rejected when allowed_actions is all",
				inputs:  map[string]any{"operation": "set_repo_actions_permissions", "owner": "my-org", "repo": "my-repo", "actions_enabled": true, "allowed_actions": "all", "github_owned_allowed": true},
				wantErr: "only valid when allowed_actions is \"selected\"",
			},
			{
				name:    "set_repo_actions_permissions selected-action inputs rejected when allowed_actions is local_only",
				inputs:  map[string]any{"operation": "set_repo_actions_permissions", "owner": "my-org", "repo": "my-repo", "actions_enabled": true, "allowed_actions": "local_only", "patterns_allowed": []string{"org/*"}},
				wantErr: "only valid when allowed_actions is \"selected\"",
			},
			{
				name:    "set_repo_actions_permissions selected-action inputs rejected when allowed_actions omitted",
				inputs:  map[string]any{"operation": "set_repo_actions_permissions", "owner": "my-org", "repo": "my-repo", "actions_enabled": true, "verified_allowed": false},
				wantErr: "only valid when allowed_actions is \"selected\"",
			},
			{
				name:    "set_repo_actions_permissions invalid allowed_actions",
				inputs:  map[string]any{"operation": "set_repo_actions_permissions", "owner": "my-org", "repo": "my-repo", "actions_enabled": true, "allowed_actions": "none"},
				wantErr: "invalid 'allowed_actions'",
			},
			{
				name:    "set_repo_actions_permissions empty string element in patterns_allowed",
				inputs:  map[string]any{"operation": "set_repo_actions_permissions", "owner": "my-org", "repo": "my-repo", "actions_enabled": true, "allowed_actions": "selected", "patterns_allowed": []any{"  "}},
				wantErr: "patterns_allowed[0] must be a non-empty string",
			},
			{
				name:    "set_org_actions_permissions missing both enabled_repositories and actions_enabled",
				inputs:  map[string]any{"operation": "set_org_actions_permissions", "owner": "my-org"},
				wantErr: "'enabled_repositories' is required",
			},
			{
				name:    "set_org_actions_permissions conflicting true and none",
				inputs:  map[string]any{"operation": "set_org_actions_permissions", "owner": "my-org", "actions_enabled": true, "enabled_repositories": "none"},
				wantErr: "conflicting inputs",
			},
			{
				name:    "set_org_actions_permissions conflicting true and selected",
				inputs:  map[string]any{"operation": "set_org_actions_permissions", "owner": "my-org", "actions_enabled": true, "enabled_repositories": "selected"},
				wantErr: "conflicting inputs",
			},
			{
				name:    "set_org_actions_permissions conflicting false and all",
				inputs:  map[string]any{"operation": "set_org_actions_permissions", "owner": "my-org", "actions_enabled": false, "enabled_repositories": "all"},
				wantErr: "conflicting inputs",
			},
			{
				name:    "set_org_actions_permissions invalid enabled_repositories",
				inputs:  map[string]any{"operation": "set_org_actions_permissions", "owner": "my-org", "enabled_repositories": "some"},
				wantErr: "invalid 'enabled_repositories'",
			},
			{
				name:    "set_repo_workflow_permissions requires at least one field",
				inputs:  map[string]any{"operation": "set_repo_workflow_permissions", "owner": "my-org", "repo": "my-repo"},
				wantErr: "at least one of 'default_workflow_permissions' or 'can_approve_pull_request_reviews' is required",
			},
			{
				name:    "set_org_workflow_permissions invalid default_workflow_permissions",
				inputs:  map[string]any{"operation": "set_org_workflow_permissions", "owner": "my-org", "default_workflow_permissions": "admin"},
				wantErr: "invalid 'default_workflow_permissions'",
			},
			{
				name:    "get_org_actions_permissions dot-segment owner",
				inputs:  map[string]any{"operation": "get_org_actions_permissions", "owner": ".."},
				wantErr: "dot segments are not allowed",
			},
			{
				name:    "get_org_workflow_permissions slash in owner",
				inputs:  map[string]any{"operation": "get_org_workflow_permissions", "owner": "org/sub"},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				in := make(map[string]any, len(tc.inputs)+1)
				for k, v := range tc.inputs {
					in[k] = v
				}
				in["api_base"] = baseURL

				_, err := p.execute(context.Background(), in)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			})
		}

		assert.Zero(t, calls.Load(), "validation errors must fail before making any network calls")
	})

	t.Run("selected-actions failure reports that actions/permissions was already updated", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name   string
			inputs map[string]any
		}{
			{
				name: "repo",
				inputs: map[string]any{
					"operation":            "set_repo_actions_permissions",
					"owner":                "my-org",
					"repo":                 "my-repo",
					"actions_enabled":      true,
					"allowed_actions":      "selected",
					"github_owned_allowed": true,
				},
			},
			{
				name: "org",
				inputs: map[string]any{
					"operation":            "set_org_actions_permissions",
					"owner":                "my-org",
					"enabled_repositories": "all",
					"allowed_actions":      "selected",
					"verified_allowed":     true,
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
					if strings.HasSuffix(r.URL.EscapedPath(), "/selected-actions") {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusUnprocessableEntity)
						_, _ = w.Write([]byte(`{"message":"invalid pattern"}`))
						return
					}
					w.WriteHeader(http.StatusNoContent)
				})

				in := make(map[string]any, len(tc.inputs)+1)
				for k, v := range tc.inputs {
					in[k] = v
				}
				in["api_base"] = baseURL

				_, err := p.execute(context.Background(), in)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "actions/permissions was updated before actions/permissions/selected-actions failed")
			})
		}
	})
}

// ─── Environment Governance, Variables & Secret Listing Tests ────────────────

func TestEnvironmentGovernance_VariablesAndSecrets(t *testing.T) {
	t.Parallel()

	t.Run("create_or_update_environment sends prevent_self_review, deployment_branch_policy, and explicit null", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name     string
			inputs   map[string]any
			wantPath string
			assertFn func(t *testing.T, rawJSON string, decoded map[string]any)
		}{
			{
				name: "protected_branches true and custom_branch_policies false",
				inputs: map[string]any{
					"environment_name":    "production",
					"prevent_self_review": true,
					"wait_timer":          10,
					"deployment_branch_policy": map[string]any{
						"protected_branches":     true,
						"custom_branch_policies": false,
					},
				},
				wantPath: "/repos/my-org/my-repo/environments/production",
				assertFn: func(t *testing.T, _ string, decoded map[string]any) {
					assert.Equal(t, true, decoded["prevent_self_review"])
					assert.Equal(t, float64(10), decoded["wait_timer"])
					policy := decoded["deployment_branch_policy"].(map[string]any)
					assert.Equal(t, true, policy["protected_branches"])
					assert.Equal(t, false, policy["custom_branch_policies"])
				},
			},
			{
				name: "slash in environment_name is URL-escaped and explicit nil clears deployment_branch_policy",
				inputs: map[string]any{
					"environment_name":         "preview/pr-1",
					"deployment_branch_policy": nil,
				},
				wantPath: "/repos/my-org/my-repo/environments/preview%2Fpr-1",
				assertFn: func(t *testing.T, rawJSON string, decoded map[string]any) {
					assert.Contains(t, rawJSON, `"deployment_branch_policy":null`)
					val, exists := decoded["deployment_branch_policy"]
					assert.True(t, exists)
					assert.Nil(t, val)
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				var rawBody string
				var decoded map[string]any
				p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, http.MethodPut, r.Method)
					assert.Equal(t, tc.wantPath, r.URL.EscapedPath())
					b, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					rawBody = string(b)
					require.NoError(t, json.Unmarshal(b, &decoded))

					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"name": tc.inputs["environment_name"]})
				})

				in := map[string]any{
					"operation": "create_or_update_environment",
					"owner":     "my-org",
					"repo":      "my-repo",
					"api_base":  baseURL,
				}
				for k, v := range tc.inputs {
					in[k] = v
				}

				out, err := p.execute(context.Background(), in)
				require.NoError(t, err)
				assert.Equal(t, true, out.Data.(map[string]any)["success"])
				tc.assertFn(t, rawBody, decoded)
			})
		}
	})

	t.Run("create_or_update_environment validation failures make zero network calls", func(t *testing.T) {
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
				name: "both branch policy booleans true",
				inputs: map[string]any{
					"environment_name": "prod",
					"deployment_branch_policy": map[string]any{
						"protected_branches":     true,
						"custom_branch_policies": true,
					},
				},
				wantErr: "cannot both be true",
			},
			{
				name: "both branch policy booleans false",
				inputs: map[string]any{
					"environment_name": "prod",
					"deployment_branch_policy": map[string]any{
						"protected_branches":     false,
						"custom_branch_policies": false,
					},
				},
				wantErr: "cannot both be false",
			},
			{
				name: "missing custom_branch_policies",
				inputs: map[string]any{
					"environment_name":         "prod",
					"deployment_branch_policy": map[string]any{"protected_branches": true},
				},
				wantErr: "deployment_branch_policy.custom_branch_policies",
			},
			{
				name: "unknown key in deployment_branch_policy",
				inputs: map[string]any{
					"environment_name": "prod",
					"deployment_branch_policy": map[string]any{
						"protected_branches":     true,
						"custom_branch_policies": false,
						"extra":                  true,
					},
				},
				wantErr: "unknown field \"extra\"",
			},
			{
				name: "non-object deployment_branch_policy",
				inputs: map[string]any{
					"environment_name":         "prod",
					"deployment_branch_policy": "protected",
				},
				wantErr: "'deployment_branch_policy' must be an object or null",
			},
			{
				name: "non-bool prevent_self_review",
				inputs: map[string]any{
					"environment_name":    "prod",
					"prevent_self_review": "yes",
				},
				wantErr: "'prevent_self_review' must be a boolean",
			},
			{
				name: "traversal segment in environment_name",
				inputs: map[string]any{
					"environment_name": "prod/../secrets",
				},
				wantErr: "dot segments are not allowed",
			},
			{
				name: "backslash in environment_name",
				inputs: map[string]any{
					"environment_name": `prod\secrets`,
				},
				wantErr: "backslashes and control characters are not allowed",
			},
			{
				name: "control character in environment_name",
				inputs: map[string]any{
					"environment_name": "prod\n",
				},
				wantErr: "backslashes and control characters are not allowed",
			},
			{
				name: "surrounding whitespace in environment_name",
				inputs: map[string]any{
					"environment_name": " production ",
				},
				wantErr: "leading or trailing whitespace is not allowed",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				in := map[string]any{
					"operation": "create_or_update_environment",
					"owner":     "my-org",
					"repo":      "my-repo",
					"api_base":  baseURL,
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

	t.Run("environment variables list, upsert, delete, and secret metadata listing", func(t *testing.T) {
		t.Parallel()

		t.Run("list_environment_variables", func(t *testing.T) {
			t.Parallel()

			p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/repos/my-org/my-repo/environments/prod%2Fus-east/variables", r.URL.EscapedPath())
				assert.Equal(t, "25", r.URL.Query().Get("per_page"))
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"total_count": float64(1),
					"variables":   []any{map[string]any{"name": "REGION", "value": "us-east-1"}},
				})
			})

			out, err := p.execute(context.Background(), map[string]any{
				"operation":        "list_environment_variables",
				"owner":            "my-org",
				"repo":             "my-repo",
				"environment_name": "prod/us-east",
				"per_page":         25,
				"api_base":         baseURL,
			})
			require.NoError(t, err)
			res := out.Data.(map[string]any)["result"].(map[string]any)
			assert.Equal(t, float64(1), res["total_count"])
		})

		t.Run("create_or_update_environment_variable PATCH success", func(t *testing.T) {
			t.Parallel()

			p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPatch, r.Method)
				assert.Equal(t, "/repos/my-org/my-repo/environments/production/variables/DEPLOY_TAG", r.URL.EscapedPath())
				w.WriteHeader(http.StatusNoContent)
			})

			out, err := p.execute(context.Background(), map[string]any{
				"operation":        "create_or_update_environment_variable",
				"owner":            "my-org",
				"repo":             "my-repo",
				"environment_name": "production",
				"variable_name":    "DEPLOY_TAG",
				"variable_value":   "v1.2.3",
				"api_base":         baseURL,
			})
			require.NoError(t, err)
			assert.Equal(t, true, out.Data.(map[string]any)["success"])
		})

		t.Run("create_or_update_environment_variable PATCH 404 falls back to empty-body POST 201", func(t *testing.T) {
			t.Parallel()

			var methods []string
			p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
				methods = append(methods, r.Method)
				if r.Method == http.MethodPatch {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"message":"Not Found"}`))
					return
				}
				assert.Equal(t, "/repos/my-org/my-repo/environments/production/variables", r.URL.EscapedPath())
				w.WriteHeader(http.StatusCreated)
			})

			out, err := p.execute(context.Background(), map[string]any{
				"operation":        "create_or_update_environment_variable",
				"owner":            "my-org",
				"repo":             "my-repo",
				"environment_name": "production",
				"variable_name":    "DEPLOY_TAG",
				"variable_value":   "v1.2.3",
				"api_base":         baseURL,
			})
			require.NoError(t, err)
			assert.Equal(t, []string{http.MethodPatch, http.MethodPost}, methods)
			assert.Equal(t, true, out.Data.(map[string]any)["success"])
		})

		t.Run("create_or_update_environment_variable PATCH non-404 does not fallback", func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32
			p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"message":"Forbidden"}`))
			})

			_, err := p.execute(context.Background(), map[string]any{
				"operation":        "create_or_update_environment_variable",
				"owner":            "my-org",
				"repo":             "my-repo",
				"environment_name": "production",
				"variable_name":    "DEPLOY_TAG",
				"variable_value":   "v1.2.3",
				"api_base":         baseURL,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "updating environment variable")
			assert.Equal(t, int32(1), calls.Load())
		})

		t.Run("delete_environment_variable", func(t *testing.T) {
			t.Parallel()

			p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodDelete, r.Method)
				assert.Equal(t, "/repos/my-org/my-repo/environments/production/variables/DEPLOY_TAG", r.URL.EscapedPath())
				w.WriteHeader(http.StatusNoContent)
			})

			out, err := p.execute(context.Background(), map[string]any{
				"operation":        "delete_environment_variable",
				"owner":            "my-org",
				"repo":             "my-repo",
				"environment_name": "production",
				"variable_name":    "DEPLOY_TAG",
				"api_base":         baseURL,
			})
			require.NoError(t, err)
			assert.Equal(t, true, out.Data.(map[string]any)["success"])
		})

		t.Run("list_repo_secrets and list_environment_secrets", func(t *testing.T) {
			t.Parallel()

			p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.EscapedPath() {
				case "/repos/my-org/my-repo/actions/secrets":
					assert.Equal(t, "40", r.URL.Query().Get("per_page"))
					_ = json.NewEncoder(w).Encode(map[string]any{
						"total_count": float64(1),
						"secrets":     []any{map[string]any{"name": "DEPLOY_KEY", "created_at": "2026-01-01T00:00:00Z"}},
					})
				case "/repos/my-org/my-repo/environments/production/secrets":
					assert.Equal(t, "30", r.URL.Query().Get("per_page"))
					_ = json.NewEncoder(w).Encode(map[string]any{
						"total_count": float64(1),
						"secrets":     []any{map[string]any{"name": "ENV_TOKEN", "created_at": "2026-01-01T00:00:00Z"}},
					})
				default:
					t.Errorf("unexpected path %s", r.URL.EscapedPath())
				}
			})

			repoOut, err := p.execute(context.Background(), map[string]any{
				"operation": "list_repo_secrets",
				"owner":     "my-org",
				"repo":      "my-repo",
				"per_page":  40,
				"api_base":  baseURL,
			})
			require.NoError(t, err)
			assert.Equal(t, float64(1), repoOut.Data.(map[string]any)["result"].(map[string]any)["total_count"])

			envOut, err := p.execute(context.Background(), map[string]any{
				"operation":        "list_environment_secrets",
				"owner":            "my-org",
				"repo":             "my-repo",
				"environment_name": "production",
				"api_base":         baseURL,
			})
			require.NoError(t, err)
			assert.Equal(t, float64(1), envOut.Data.(map[string]any)["result"].(map[string]any)["total_count"])
		})
	})

	t.Run("environment variable and secret list validation failures make zero network calls", func(t *testing.T) {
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
				name:    "list_environment_variables missing environment_name",
				inputs:  map[string]any{"operation": "list_environment_variables"},
				wantErr: "'environment_name' is required",
			},
			{
				name:    "list_environment_variables traversal environment_name",
				inputs:  map[string]any{"operation": "list_environment_variables", "environment_name": "../other"},
				wantErr: "dot segments are not allowed",
			},
			{
				name:    "create_or_update_environment_variable missing variable_name",
				inputs:  map[string]any{"operation": "create_or_update_environment_variable", "environment_name": "prod", "variable_value": "x"},
				wantErr: "'variable_name' is required",
			},
			{
				name:    "create_or_update_environment_variable missing variable_value",
				inputs:  map[string]any{"operation": "create_or_update_environment_variable", "environment_name": "prod", "variable_name": "FOO"},
				wantErr: "'variable_value' is required",
			},
			{
				name:    "create_or_update_environment_variable slash in variable_name",
				inputs:  map[string]any{"operation": "create_or_update_environment_variable", "environment_name": "prod", "variable_name": "FOO/BAR", "variable_value": "x"},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
			{
				name:    "delete_environment_variable missing variable_name",
				inputs:  map[string]any{"operation": "delete_environment_variable", "environment_name": "prod"},
				wantErr: "'variable_name' is required",
			},
			{
				name:    "list_repo_secrets invalid per_page",
				inputs:  map[string]any{"operation": "list_repo_secrets", "per_page": 101},
				wantErr: "'per_page' must be between 1 and 100",
			},
			{
				name:    "list_environment_secrets missing environment_name",
				inputs:  map[string]any{"operation": "list_environment_secrets"},
				wantErr: "'environment_name' is required",
			},
			{
				name:    "create_or_update_variable whitespace in variable_name",
				inputs:  map[string]any{"operation": "create_or_update_variable", "variable_name": "FOO\n", "variable_value": "x"},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
			{
				name:    "dispatch_workflow slash in workflow_id",
				inputs:  map[string]any{"operation": "dispatch_workflow", "workflow_id": "ci/cd.yml", "ref": "main"},
				wantErr: "slashes, control characters, and non-space whitespace are not allowed",
			},
			{
				name:    "dispatch_workflow dot-segment workflow_id",
				inputs:  map[string]any{"operation": "dispatch_workflow", "workflow_id": "..", "ref": "main"},
				wantErr: "dot segments are not allowed",
			},
			{
				name:    "dispatch_workflow control character in workflow_id",
				inputs:  map[string]any{"operation": "dispatch_workflow", "workflow_id": "ci.yml\x00", "ref": "main"},
				wantErr: "slashes, control characters, and non-space whitespace are not allowed",
			},
			{
				name:    "dispatch_workflow leading whitespace in workflow_id",
				inputs:  map[string]any{"operation": "dispatch_workflow", "workflow_id": " ci.yml", "ref": "main"},
				wantErr: "leading or trailing whitespace is not allowed",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				in := map[string]any{
					"owner":    "my-org",
					"repo":     "my-repo",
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
}

func TestActionsAndEnvironment_DryRunAndDescribeWhatIf(t *testing.T) {
	t.Parallel()

	p := newProvider()
	plug := NewPlugin()
	dryCtx := sdkprovider.WithDryRun(context.Background(), true)

	cases := []struct {
		name      string
		inputs    map[string]any
		isRead    bool
		wantWhat  string
		secretVal string
	}{
		{
			name:     "get_repo_actions_permissions",
			inputs:   map[string]any{"operation": "get_repo_actions_permissions", "owner": "my-org", "repo": "my-repo"},
			isRead:   true,
			wantWhat: "Would perform GitHub get_repo_actions_permissions on my-org/my-repo",
		},
		{
			name:     "set_repo_actions_permissions",
			inputs:   map[string]any{"operation": "set_repo_actions_permissions", "owner": "my-org", "repo": "my-repo", "actions_enabled": true},
			isRead:   false,
			wantWhat: "Would perform GitHub set_repo_actions_permissions on my-org/my-repo",
		},
		{
			name:      "get_org_actions_permissions formats org without trailing slash",
			inputs:    map[string]any{"operation": "get_org_actions_permissions", "owner": "my-org", "repo": "ignored", "token": "secret-tok"},
			isRead:    true,
			wantWhat:  "Would perform GitHub get_org_actions_permissions on my-org",
			secretVal: "secret-tok",
		},
		{
			name:     "set_org_actions_permissions formats org without trailing slash",
			inputs:   map[string]any{"operation": "set_org_actions_permissions", "owner": "my-org", "enabled_repositories": "all"},
			isRead:   false,
			wantWhat: "Would perform GitHub set_org_actions_permissions on my-org",
		},
		{
			name:     "get_repo_workflow_permissions",
			inputs:   map[string]any{"operation": "get_repo_workflow_permissions", "owner": "my-org", "repo": "my-repo"},
			isRead:   true,
			wantWhat: "Would perform GitHub get_repo_workflow_permissions on my-org/my-repo",
		},
		{
			name:     "set_repo_workflow_permissions",
			inputs:   map[string]any{"operation": "set_repo_workflow_permissions", "owner": "my-org", "repo": "my-repo", "default_workflow_permissions": "read"},
			isRead:   false,
			wantWhat: "Would perform GitHub set_repo_workflow_permissions on my-org/my-repo",
		},
		{
			name:     "get_org_workflow_permissions formats org without trailing slash",
			inputs:   map[string]any{"operation": "get_org_workflow_permissions", "owner": "my-org"},
			isRead:   true,
			wantWhat: "Would perform GitHub get_org_workflow_permissions on my-org",
		},
		{
			name:     "set_org_workflow_permissions formats org without trailing slash",
			inputs:   map[string]any{"operation": "set_org_workflow_permissions", "owner": "my-org", "can_approve_pull_request_reviews": false},
			isRead:   false,
			wantWhat: "Would perform GitHub set_org_workflow_permissions on my-org",
		},
		{
			name:     "list_environment_variables",
			inputs:   map[string]any{"operation": "list_environment_variables", "owner": "my-org", "repo": "my-repo", "environment_name": "prod"},
			isRead:   true,
			wantWhat: "Would perform GitHub list_environment_variables on my-org/my-repo",
		},
		{
			name:     "create_or_update_environment_variable",
			inputs:   map[string]any{"operation": "create_or_update_environment_variable", "owner": "my-org", "repo": "my-repo", "environment_name": "prod", "variable_name": "K", "variable_value": "V"},
			isRead:   false,
			wantWhat: "Would perform GitHub create_or_update_environment_variable on my-org/my-repo",
		},
		{
			name:     "delete_environment_variable",
			inputs:   map[string]any{"operation": "delete_environment_variable", "owner": "my-org", "repo": "my-repo", "environment_name": "prod", "variable_name": "K"},
			isRead:   false,
			wantWhat: "Would perform GitHub delete_environment_variable on my-org/my-repo",
		},
		{
			name:     "list_repo_secrets",
			inputs:   map[string]any{"operation": "list_repo_secrets", "owner": "my-org", "repo": "my-repo"},
			isRead:   true,
			wantWhat: "Would perform GitHub list_repo_secrets on my-org/my-repo",
		},
		{
			name:     "list_environment_secrets",
			inputs:   map[string]any{"operation": "list_environment_secrets", "owner": "my-org", "repo": "my-repo", "environment_name": "prod"},
			isRead:   true,
			wantWhat: "Would perform GitHub list_environment_secrets on my-org/my-repo",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			out, err := p.execute(dryCtx, tc.inputs)
			require.NoError(t, err)
			data := out.Data.(map[string]any)
			if tc.isRead {
				res := data["result"].(map[string]any)
				assert.Equal(t, true, res["dry_run"])
				assert.Equal(t, tc.inputs["operation"], res["operation"])
			} else {
				assert.Equal(t, true, data["success"])
				assert.Equal(t, tc.inputs["operation"], data["operation"])
			}

			whatIf, err := plug.DescribeWhatIf(context.Background(), ProviderName, tc.inputs)
			require.NoError(t, err)
			assert.Equal(t, tc.wantWhat, whatIf)
			if tc.secretVal != "" {
				assert.NotContains(t, whatIf, tc.secretVal)
			}
		})
	}
}

func TestDispatchWorkflow_SpacesAndEmptyNon2xxRejected(t *testing.T) {
	t.Parallel()

	t.Run("dispatch_workflow preserves and escapes spaces in workflow filename", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/repos/my-org/my-repo/actions/workflows/release%20build.yml/dispatches", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNoContent)
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":   "dispatch_workflow",
			"owner":       "my-org",
			"repo":        "my-repo",
			"workflow_id": "release build.yml",
			"ref":         "main",
			"api_base":    baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, true, out.Data.(map[string]any)["success"])
	})

	t.Run("doRESTRequest rejects empty non-2xx responses", func(t *testing.T) {
		t.Parallel()

		for _, status := range []int{http.StatusNotModified, http.StatusTemporaryRedirect} {
			p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
			})

			_, err := p.execute(context.Background(), map[string]any{
				"operation":                        "set_repo_workflow_permissions",
				"owner":                            "my-org",
				"repo":                             "my-repo",
				"can_approve_pull_request_reviews": false,
				"api_base":                         baseURL,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "parsing REST response JSON")
		}
	})
}
