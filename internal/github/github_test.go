// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oakwood-commons/httpc"
	sdkplugin "github.com/oakwood-commons/scafctl-plugin-sdk/plugin"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testProvider creates a Provider wired to a test server.
func testProvider(t testing.TB, handler http.HandlerFunc) (*Provider, string) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	client := httpc.NewClient(&httpc.ClientConfig{
		EnableCache: false,
		RetryMax:    0,
		IPPolicy:    httpc.AllowAllPrivateIPs(),
	})
	p := newProvider(
		WithClient(client),
		// Use near-zero delays for tests to avoid sleeping.
		WithRetryConfig(5, time.Millisecond, 15, time.Millisecond, 3, time.Millisecond),
	)
	return p, server.URL
}

// graphqlHandler creates an http handler that checks for GraphQL POST and returns a canned response.
func graphqlHandler(t testing.TB, checkQuery func(query string, vars map[string]any), response map[string]any) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/graphql", r.URL.Path)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var req graphqlRequest
		require.NoError(t, json.Unmarshal(body, &req))

		w.Header().Set("Content-Type", "application/json")

		// Intercept viewerPermission queries (from waitForWriteAccess)
		if strings.Contains(req.Query, "viewerPermission") {
			json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
				"data": map[string]any{
					"repository": map[string]any{"viewerPermission": "ADMIN"},
				},
			})
			return
		}

		if checkQuery != nil {
			checkQuery(req.Query, req.Variables)
		}

		json.NewEncoder(w).Encode(response) //nolint:errcheck,gosec
	}
}

// ─── Descriptor Tests ────────────────────────────────────────────────────────

func TestNewProvider(t *testing.T) {
	p := newProvider()
	desc := p.Descriptor()
	assert.Equal(t, ProviderName, desc.Name)
	assert.Equal(t, "GitHub API", desc.DisplayName)
	assert.NotEmpty(t, desc.Examples)
	assert.NotEmpty(t, desc.Links)
	assert.Contains(t, desc.Capabilities, sdkprovider.CapabilityFrom)
	assert.Contains(t, desc.Capabilities, sdkprovider.CapabilityAction)
	assert.Contains(t, desc.Capabilities, sdkprovider.CapabilityTransform)
	assert.Contains(t, desc.Capabilities, sdkprovider.CapabilityState)

	err := sdkprovider.ValidateDescriptor(desc)
	assert.NoError(t, err)
}

func TestPlugin_DescribeWhatIf(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		inputs map[string]any
		want   string
	}{
		{
			name:   "plain operation names the repo it writes to",
			inputs: map[string]any{"operation": "create_issue", "owner": "my-org", "repo": "my-repo"},
			want:   "Would perform GitHub create_issue on my-org/my-repo",
		},
		{
			name: "create_fork_pr names the fork it writes to",
			inputs: map[string]any{
				"operation": "create_fork_pr",
				"owner":     "upstream-org",
				"repo":      "upstream-repo",
				"fork_org":  "my-fork-org",
			},
			want: "Would perform GitHub create_fork_pr on upstream-org/upstream-repo via fork my-fork-org/upstream-repo",
		},
		{
			name: "create_fork_pr honours an explicit fork name",
			inputs: map[string]any{
				"operation":      "create_fork_pr",
				"owner":          "upstream-org",
				"repo":           "upstream-repo",
				"fork_org":       "my-fork-org",
				"fork_repo_name": "renamed-repo",
			},
			want: "Would perform GitHub create_fork_pr on upstream-org/upstream-repo via fork my-fork-org/renamed-repo",
		},
		{
			name:   "create_fork_pr without fork_org falls back to the plain form",
			inputs: map[string]any{"operation": "create_fork_pr", "owner": "upstream-org", "repo": "upstream-repo"},
			want:   "Would perform GitHub create_fork_pr on upstream-org/upstream-repo",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := NewPlugin().DescribeWhatIf(context.Background(), ProviderName, tc.inputs)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestPlugin_DescribeWhatIf_UnknownProvider(t *testing.T) {
	t.Parallel()

	_, err := NewPlugin().DescribeWhatIf(context.Background(), "not-github", map[string]any{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown provider")
}

func TestWithRetryConfig_ClampsValues(t *testing.T) {
	t.Parallel()

	p := newProvider(
		WithRetryConfig(0, -time.Second, -1, -time.Millisecond, 0, -time.Second),
	)
	assert.Equal(t, 1, p.commitMaxAttempts, "commitMaxAttempts should be clamped to 1")
	assert.Equal(t, time.Duration(0), p.commitRetryBackoff, "commitRetryBackoff should be clamped to 0")
	assert.Equal(t, 1, p.waitMaxAttempts, "waitMaxAttempts should be clamped to 1")
	assert.Equal(t, time.Duration(0), p.waitPollInterval, "waitPollInterval should be clamped to 0")
	assert.Equal(t, 1, p.initRepoMaxRetries, "initRepoMaxRetries should be clamped to 1")
	assert.Equal(t, time.Duration(0), p.initRepoRetryBackoff, "initRepoRetryBackoff should be clamped to 0")
}

func TestWithRetryConfig_PositiveValuesUnchanged(t *testing.T) {
	t.Parallel()

	p := newProvider(
		WithRetryConfig(3, 2*time.Second, 10, time.Second, 5, 500*time.Millisecond),
	)
	assert.Equal(t, 3, p.commitMaxAttempts)
	assert.Equal(t, 2*time.Second, p.commitRetryBackoff)
	assert.Equal(t, 10, p.waitMaxAttempts)
	assert.Equal(t, time.Second, p.waitPollInterval)
	assert.Equal(t, 5, p.initRepoMaxRetries)
	assert.Equal(t, 500*time.Millisecond, p.initRepoRetryBackoff)
}

func TestWithForkReadyConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		maxAttempts     int
		backoff         time.Duration
		wantMaxAttempts int
		wantBackoff     time.Duration
	}{
		{
			name:            "zero values are clamped",
			maxAttempts:     0,
			backoff:         -time.Second,
			wantMaxAttempts: 1,
			wantBackoff:     0,
		},
		{
			name:            "negative maxAttempts clamped to 1",
			maxAttempts:     -5,
			backoff:         0,
			wantMaxAttempts: 1,
			wantBackoff:     0,
		},
		{
			name:            "positive values unchanged",
			maxAttempts:     10,
			backoff:         3 * time.Second,
			wantMaxAttempts: 10,
			wantBackoff:     3 * time.Second,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newProvider(WithForkReadyConfig(tc.maxAttempts, tc.backoff))
			assert.Equal(t, tc.wantMaxAttempts, p.forkReadyMaxAttempts)
			assert.Equal(t, tc.wantBackoff, p.forkReadyBackoff)
		})
	}
}

// ─── Read Operation Tests ────────────────────────────────────────────────────

func TestProvider_Execute_GetRepo(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t,
		func(query string, vars map[string]any) {
			assert.Contains(t, query, "repository(owner:")
			assert.Equal(t, "octocat", vars["owner"])
			assert.Equal(t, "hello-world", vars["name"])
		},
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"name":          "hello-world",
					"nameWithOwner": "octocat/hello-world",
					"description":   "My first repository on GitHub!",
					"isPrivate":     false,
					"defaultBranchRef": map[string]any{
						"name": "main",
					},
					"stargazerCount": float64(42),
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "get_repo",
		"owner":     "octocat",
		"repo":      "hello-world",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	require.NotNil(t, output)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, "hello-world", result["name"])
	assert.Equal(t, "main", result["default_branch"])
}

func TestProvider_Execute_GetFile(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t,
		func(query string, vars map[string]any) {
			assert.Contains(t, query, "object(expression:")
			assert.Equal(t, "main:README.md", vars["expression"])
		},
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"object": map[string]any{
						"text":        "# Hello World\nThis is a test.",
						"byteSize":    float64(30),
						"oid":         "abc123",
						"isTruncated": false,
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "get_file",
		"owner":     "octocat",
		"repo":      "hello-world",
		"path":      "README.md",
		"ref":       "main",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, "README.md", result["name"])
	assert.Equal(t, "# Hello World\nThis is a test.", result["content"])
	assert.Equal(t, "abc123", result["sha"])
}

func TestProvider_Execute_GetFile_MissingPath(t *testing.T) {
	p := newProvider()
	_, err := p.execute(context.Background(), map[string]any{
		"operation": "get_file",
		"owner":     "octocat",
		"repo":      "hello-world",
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "'path' is required")
}

func TestProvider_Execute_ListReleases(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t, nil,
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"releases": map[string]any{
						"nodes": []any{
							map[string]any{"tagName": "v1.0.0", "name": "Release 1.0"},
							map[string]any{"tagName": "v0.9.0", "name": "Release 0.9"},
						},
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_releases",
		"owner":     "cli",
		"repo":      "cli",
		"per_page":  float64(10),
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].([]any)
	assert.Len(t, result, 2)
}

func TestProvider_Execute_GetLatestRelease(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t, nil,
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"latestRelease": map[string]any{
						"tagName": "v2.50.0",
						"name":    "Release 2.50.0",
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "get_latest_release",
		"owner":     "cli",
		"repo":      "cli",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, "v2.50.0", result["tagName"])
}

func TestProvider_Execute_ListPullRequests(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t,
		func(query string, _ map[string]any) {
			assert.Contains(t, query, "pullRequests(")
		},
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"pullRequests": map[string]any{
						"nodes": []any{
							map[string]any{"number": float64(1), "title": "Fix bug", "state": "OPEN"},
						},
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_pull_requests",
		"owner":     "golang",
		"repo":      "go",
		"state":     "open",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].([]any)
	assert.Len(t, result, 1)
}

func TestProvider_Execute_GetPullRequest(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t,
		func(query string, vars map[string]any) {
			assert.Contains(t, query, "pullRequest(number:")
			assert.Equal(t, float64(42), vars["number"]) // JSON unmarshal produces float64
		},
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"pullRequest": map[string]any{
						"id":     "PR_123",
						"number": float64(42),
						"title":  "Great PR",
						"state":  "OPEN",
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "get_pull_request",
		"owner":     "golang",
		"repo":      "go",
		"number":    float64(42),
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, float64(42), result["number"])
}

func TestProvider_Execute_GetPullRequest_MissingNumber(t *testing.T) {
	p := newProvider()
	_, err := p.execute(context.Background(), map[string]any{
		"operation": "get_pull_request",
		"owner":     "golang",
		"repo":      "go",
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "'number' is required")
}

func TestProvider_Execute_ListIssues(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t, nil,
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"issues": map[string]any{
						"nodes": []any{
							map[string]any{"number": float64(1), "title": "Bug report", "state": "OPEN"},
							map[string]any{"number": float64(2), "title": "Feature request", "state": "OPEN"},
						},
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_issues",
		"owner":     "test-org",
		"repo":      "test-repo",
		"state":     "open",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].([]any)
	assert.Len(t, result, 2)
}

func TestProvider_Execute_GetIssue(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t, nil,
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"issue": map[string]any{
						"id":     "I_123",
						"number": float64(1),
						"title":  "Bug report",
						"state":  "OPEN",
						"body":   "Description of the bug",
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "get_issue",
		"owner":     "test-org",
		"repo":      "test-repo",
		"number":    float64(1),
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, float64(1), result["number"])
	assert.Equal(t, "Bug report", result["title"])
}

func TestProvider_Execute_ListBranches(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t, nil,
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"refs": map[string]any{
						"nodes": []any{
							map[string]any{"name": "main", "target": map[string]any{"oid": "abc123"}},
							map[string]any{"name": "dev", "target": map[string]any{"oid": "def456"}},
						},
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_branches",
		"owner":     "test-org",
		"repo":      "test-repo",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].([]any)
	assert.Len(t, result, 2)
}

func TestProvider_Execute_GetHeadOID(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t,
		func(_ string, vars map[string]any) {
			assert.Equal(t, "refs/heads/main", vars["qualifiedName"])
		},
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"ref": map[string]any{
						"target": map[string]any{"oid": "abc123def456789012345678901234567890abcd"},
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "get_head_oid",
		"owner":     "test-org",
		"repo":      "test-repo",
		"branch":    "main",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, "abc123def456789012345678901234567890abcd", result["oid"])
	assert.Equal(t, "main", result["branch"])
}

// ─── Write Operation Tests ───────────────────────────────────────────────────

func TestProvider_Execute_CreateIssue(t *testing.T) {
	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req graphqlRequest
		json.Unmarshal(body, &req) //nolint:errcheck,gosec

		var resp map[string]any
		if strings.Contains(req.Query, "repository") && strings.Contains(req.Query, "{ id }") && !strings.Contains(req.Query, "labels") {
			// repo ID query
			resp = map[string]any{"data": map[string]any{"repository": map[string]any{"id": "R_123"}}}
		} else {
			// create issue mutation
			resp = map[string]any{"data": map[string]any{"createIssue": map[string]any{"issue": map[string]any{
				"id":     "I_456",
				"number": float64(10),
				"title":  "Test Issue",
				"url":    "https://github.com/test-org/test-repo/issues/10",
				"state":  "OPEN",
			}}}}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "create_issue",
		"owner":     "test-org",
		"repo":      "test-repo",
		"title":     "Test Issue",
		"body":      "This is a test issue",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
	assert.Equal(t, "create_issue", data["operation"])
	result := data["result"].(map[string]any)
	assert.Equal(t, float64(10), result["number"])
}

func TestProvider_Execute_CreatePullRequest(t *testing.T) {
	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req graphqlRequest
		json.Unmarshal(body, &req) //nolint:errcheck,gosec

		var resp map[string]any
		if strings.Contains(req.Query, "{ id }") && !strings.Contains(req.Query, "pullRequest") {
			resp = map[string]any{"data": map[string]any{"repository": map[string]any{"id": "R_123"}}}
		} else {
			resp = map[string]any{"data": map[string]any{"createPullRequest": map[string]any{"pullRequest": map[string]any{
				"id":          "PR_789",
				"number":      float64(5),
				"title":       "New Feature",
				"url":         "https://github.com/test/test/pull/5",
				"state":       "OPEN",
				"headRefName": "feature",
				"baseRefName": "main",
				"isDraft":     true,
			}}}}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "create_pull_request",
		"owner":     "test",
		"repo":      "test",
		"title":     "New Feature",
		"head":      "feature",
		"base":      "main",
		"draft":     true,
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
	result := data["result"].(map[string]any)
	assert.Equal(t, float64(5), result["number"])
	assert.Equal(t, true, result["isDraft"])
}

func TestProvider_Execute_CreateCommit(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t,
		func(query string, vars map[string]any) {
			assert.Contains(t, query, "createCommitOnBranch")
			input := vars["input"].(map[string]any)
			assert.Equal(t, "abc123def456789012345678901234567890abcd", input["expectedHeadOid"])
			branch := input["branch"].(map[string]any)
			assert.Equal(t, "test-org/test-repo", branch["repositoryNameWithOwner"])
			assert.Equal(t, "feature", branch["branchName"])
		},
		map[string]any{
			"data": map[string]any{
				"createCommitOnBranch": map[string]any{
					"commit": map[string]any{
						"oid":           "new456def",
						"url":           "https://github.com/test-org/test-repo/commit/new456",
						"committedDate": "2026-03-01T00:00:00Z",
						"message":       "feat: add files",
						"signature": map[string]any{
							"isValid": true,
							"signer":  map[string]any{"login": "web-flow"},
						},
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation":         "create_commit",
		"owner":             "test-org",
		"repo":              "test-repo",
		"branch":            "feature",
		"message":           "feat: add files",
		"expected_head_oid": "abc123def456789012345678901234567890abcd",
		"additions": []any{
			map[string]any{"path": "src/main.go", "content": "package main"},
		},
		"api_base": baseURL,
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
	result := data["result"].(map[string]any)
	assert.Equal(t, "new456def", result["oid"])
	sig := result["signature"].(map[string]any)
	assert.Equal(t, true, sig["isValid"])
}

func TestProvider_Execute_CreateCommit_PartialDataReturnsSuccess(t *testing.T) {
	t.Parallel()

	var callCount atomic.Int32
	p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
		callCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
			"data": map[string]any{
				"createCommitOnBranch": map[string]any{
					"commit": map[string]any{
						"oid":     "new456def",
						"url":     "https://github.com/test-org/test-repo/commit/new456def",
						"message": "feat: add files",
						"signature": map[string]any{
							"isValid": true,
							"signer":  nil,
						},
					},
				},
			},
			"errors": []any{
				map[string]any{
					"message": "Resource not accessible by personal access token",
					"type":    "FORBIDDEN",
					"path":    []any{"createCommitOnBranch", "commit", "signature", "signer"},
				},
			},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":         "create_commit",
		"owner":             "test-org",
		"repo":              "test-repo",
		"branch":            "feature",
		"message":           "feat: add files",
		"expected_head_oid": "abc123def456789012345678901234567890abcd",
		"additions": []any{
			map[string]any{"path": "src/main.go", "content": "package main"},
		},
		"api_base": baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, "new456def", result["oid"])
	assert.Equal(t, int32(1), callCount.Load())
}

func TestProvider_Execute_CreateCommit_HTTPErrorDoesNotRetry(t *testing.T) {
	t.Parallel()

	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		callCount.Add(1)
		http.Error(w, "server error", http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)

	p := newProvider()
	p.allowPrivateIPs = true
	p.getClient().RetryableClient().RetryWaitMin = time.Millisecond
	p.getClient().RetryableClient().RetryWaitMax = time.Millisecond

	_, err := p.execute(context.Background(), map[string]any{
		"operation":         "create_commit",
		"owner":             "test-org",
		"repo":              "test-repo",
		"branch":            "feature",
		"message":           "feat: add files",
		"expected_head_oid": "abc123def456789012345678901234567890abcd",
		"additions": []any{
			map[string]any{"path": "src/main.go", "content": "package main"},
		},
		"api_base": server.URL,
	})

	require.Error(t, err)
	assert.Equal(t, int32(1), callCount.Load())
}

func TestProvider_Execute_CreateCommit_DroppedResponseDoesNotRetry(t *testing.T) {
	t.Parallel()

	var callCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		callCount.Add(1)
		hijacker, ok := w.(http.Hijacker)
		require.True(t, ok)
		conn, _, err := hijacker.Hijack()
		require.NoError(t, err)
		require.NoError(t, conn.Close())
	}))
	t.Cleanup(server.Close)

	p := newProvider()
	p.allowPrivateIPs = true
	p.getClient().RetryableClient().RetryWaitMin = time.Millisecond
	p.getClient().RetryableClient().RetryWaitMax = time.Millisecond

	_, err := p.execute(context.Background(), map[string]any{
		"operation":         "create_commit",
		"owner":             "test-org",
		"repo":              "test-repo",
		"branch":            "feature",
		"message":           "feat: add files",
		"expected_head_oid": "abc123def456789012345678901234567890abcd",
		"additions": []any{
			map[string]any{"path": "src/main.go", "content": "package main"},
		},
		"api_base": server.URL,
	})

	require.Error(t, err)
	assert.Equal(t, int32(1), callCount.Load())
}

func TestProvider_Execute_CreateCommit_MissingFields(t *testing.T) {
	p := newProvider()

	tests := []struct {
		name    string
		inputs  map[string]any
		wantErr string
	}{
		{
			name:    "missing branch",
			inputs:  map[string]any{"operation": "create_commit", "owner": "o", "repo": "r", "message": "m", "expected_head_oid": "abc", "additions": []any{map[string]any{"path": "f", "content": "c"}}},
			wantErr: "'branch' is required",
		},
		{
			name:    "missing message",
			inputs:  map[string]any{"operation": "create_commit", "owner": "o", "repo": "r", "branch": "b", "expected_head_oid": "abc", "additions": []any{map[string]any{"path": "f", "content": "c"}}},
			wantErr: "'message' is required",
		},
		{
			name:    "missing expected_head_oid",
			inputs:  map[string]any{"operation": "create_commit", "owner": "o", "repo": "r", "branch": "b", "message": "m", "additions": []any{map[string]any{"path": "f", "content": "c"}}},
			wantErr: "'expected_head_oid' is required",
		},
		{
			name:    "no changes",
			inputs:  map[string]any{"operation": "create_commit", "owner": "o", "repo": "r", "branch": "b", "message": "m", "expected_head_oid": "abc"},
			wantErr: "at least one",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := p.execute(context.Background(), tt.inputs)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestParseFileChanges(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		inputs   map[string]any
		wantAdds int
		wantDels int
		wantErr  string
	}{
		{
			name:     "valid additions and deletions",
			inputs:   map[string]any{"additions": []any{map[string]any{"path": "a.go", "content": "pkg"}}, "deletions": []any{map[string]any{"path": "b.go"}}},
			wantAdds: 1,
			wantDels: 1,
		},
		{
			name:   "empty inputs",
			inputs: map[string]any{},
		},
		{
			name:    "non-map addition entry",
			inputs:  map[string]any{"additions": []any{42}},
			wantErr: "each addition entry must be an object",
		},
		{
			name:    "addition missing path",
			inputs:  map[string]any{"additions": []any{map[string]any{"content": "c"}}},
			wantErr: "each addition must have 'path' and 'content'",
		},
		{
			name:    "addition missing content",
			inputs:  map[string]any{"additions": []any{map[string]any{"path": "f"}}},
			wantErr: "each addition must have 'path' and 'content'",
		},
		{
			name:    "non-map deletion entry",
			inputs:  map[string]any{"deletions": []any{"not-a-map"}},
			wantErr: "each deletion entry must be an object",
		},
		{
			name:    "deletion missing path",
			inputs:  map[string]any{"deletions": []any{map[string]any{"other": "val"}}},
			wantErr: "each deletion must have 'path'",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			adds, dels, err := parseFileChanges(tt.inputs)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Len(t, adds, tt.wantAdds)
			assert.Len(t, dels, tt.wantDels)
		})
	}
}

// ─── Create Commit Retry Tests ───────────────────────────────────────────────

func TestProvider_Execute_CreateCommit_RetryOnForbidden(t *testing.T) {
	t.Parallel()

	var callCount atomic.Int32
	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req graphqlRequest
		json.Unmarshal(body, &req) //nolint:errcheck,gosec

		w.Header().Set("Content-Type", "application/json")

		// Intercept viewerPermission queries
		if strings.Contains(req.Query, "viewerPermission") {
			json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
				"data": map[string]any{
					"repository": map[string]any{"viewerPermission": "ADMIN"},
				},
			})
			return
		}

		// Between FORBIDDEN attempts the provider re-reads HEAD to confirm
		// the previous mutation did not apply before it retries.
		if strings.Contains(req.Query, "ref(qualifiedName:") {
			json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
				"data": map[string]any{
					"repository": map[string]any{
						"ref": map[string]any{
							"target": map[string]any{"oid": "abc123def456789012345678901234567890abcd"},
						},
					},
				},
			})
			return
		}

		n := callCount.Add(1)
		if n < 3 {
			// First two attempts: FORBIDDEN
			json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
				"errors": []any{
					map[string]any{
						"message": "Resource not accessible by personal access token",
						"type":    "FORBIDDEN",
					},
				},
			})
			return
		}
		// Third attempt: success
		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
			"data": map[string]any{
				"createCommitOnBranch": map[string]any{
					"commit": map[string]any{
						"oid":           "new789",
						"url":           "https://github.com/o/r/commit/new789",
						"committedDate": "2026-01-01T00:00:00Z",
						"message":       "test commit",
					},
				},
			},
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":         "create_commit",
		"owner":             "test-org",
		"repo":              "test-repo",
		"branch":            "main",
		"message":           "test commit",
		"expected_head_oid": "abc123def456789012345678901234567890abcd",
		"additions":         []any{map[string]any{"path": "f.go", "content": "pkg"}},
		"api_base":          baseURL,
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
	assert.Equal(t, int32(3), callCount.Load())
}

func TestProvider_Execute_CreateCommit_HeadChangedAfterForbiddenDoesNotRetry(t *testing.T) {
	t.Parallel()

	var mutationCount atomic.Int32
	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req graphqlRequest
		json.Unmarshal(body, &req) //nolint:errcheck,gosec
		w.Header().Set("Content-Type", "application/json")

		if strings.Contains(req.Query, "ref(qualifiedName:") {
			json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
				"data": map[string]any{
					"repository": map[string]any{
						"ref": map[string]any{"target": map[string]any{"oid": "new789"}},
					},
				},
			})
			return
		}

		if mutationCount.Add(1) == 1 {
			json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
				"errors": []any{
					map[string]any{
						"message": "Resource not accessible by personal access token",
						"type":    "FORBIDDEN",
					},
				},
			})
			return
		}

		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
			"errors": []any{
				map[string]any{"message": "Expected branch to point to the old OID", "type": "STALE_DATA"},
			},
		})
	})

	_, err := p.execute(context.Background(), map[string]any{
		"operation":         "create_commit",
		"owner":             "test-org",
		"repo":              "test-repo",
		"branch":            "main",
		"message":           "test commit",
		"expected_head_oid": "abc123def456789012345678901234567890abcd",
		"additions":         []any{map[string]any{"path": "f.go", "content": "pkg"}},
		"api_base":          baseURL,
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "outcome is ambiguous")
	assert.Equal(t, int32(1), mutationCount.Load())
}

func TestProvider_Execute_CreateCommit_NonForbiddenError_NoRetry(t *testing.T) {
	t.Parallel()

	var callCount atomic.Int32
	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req graphqlRequest
		json.Unmarshal(body, &req) //nolint:errcheck,gosec

		w.Header().Set("Content-Type", "application/json")

		if strings.Contains(req.Query, "viewerPermission") {
			json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
				"data": map[string]any{
					"repository": map[string]any{"viewerPermission": "ADMIN"},
				},
			})
			return
		}

		callCount.Add(1)
		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
			"errors": []any{
				map[string]any{
					"message": "Branch not found",
					"type":    "NOT_FOUND",
				},
			},
		})
	})

	_, err := p.execute(context.Background(), map[string]any{
		"operation":         "create_commit",
		"owner":             "test-org",
		"repo":              "test-repo",
		"branch":            "nonexistent",
		"message":           "test",
		"expected_head_oid": "abc123def456789012345678901234567890abcd",
		"additions":         []any{map[string]any{"path": "f.go", "content": "pkg"}},
		"api_base":          baseURL,
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Branch not found")
	assert.Equal(t, int32(1), callCount.Load(), "should not retry on non-FORBIDDEN errors")
}

func TestProvider_Execute_CreateCommit_RetryContextCancelled(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req graphqlRequest
		json.Unmarshal(body, &req) //nolint:errcheck,gosec

		w.Header().Set("Content-Type", "application/json")

		if strings.Contains(req.Query, "viewerPermission") {
			json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
				"data": map[string]any{
					"repository": map[string]any{"viewerPermission": "ADMIN"},
				},
			})
			return
		}

		// Always return FORBIDDEN to trigger retry loop
		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
			"errors": []any{
				map[string]any{
					"message": "Resource not accessible",
					"type":    "FORBIDDEN",
				},
			},
		})
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	_, err := p.execute(ctx, map[string]any{
		"operation":         "create_commit",
		"owner":             "test-org",
		"repo":              "test-repo",
		"branch":            "main",
		"message":           "test",
		"expected_head_oid": "abc123def456789012345678901234567890abcd",
		"additions":         []any{map[string]any{"path": "f.go", "content": "pkg"}},
		"api_base":          baseURL,
	})

	require.Error(t, err)
}

func TestProvider_Execute_CreateBranch(t *testing.T) {
	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req graphqlRequest
		json.Unmarshal(body, &req) //nolint:errcheck,gosec

		var resp map[string]any
		if strings.Contains(req.Query, "{ id }") && !strings.Contains(req.Query, "createRef") {
			resp = map[string]any{"data": map[string]any{"repository": map[string]any{"id": "R_123"}}}
		} else {
			resp = map[string]any{"data": map[string]any{"createRef": map[string]any{"ref": map[string]any{
				"name":   "refs/heads/new-branch",
				"target": map[string]any{"oid": "abc123"},
			}}}}
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp) //nolint:errcheck,gosec
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "create_branch",
		"owner":     "test-org",
		"repo":      "test-repo",
		"branch":    "new-branch",
		"oid":       "abc123def456789012345678901234567890abcd",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestProvider_Execute_CreateRelease(t *testing.T) {
	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		// REST endpoint
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/releases", r.URL.Path)
		assert.Equal(t, "application/vnd.github+json", r.Header.Get("Accept"))

		body, _ := io.ReadAll(r.Body)
		var reqBody map[string]any
		json.Unmarshal(body, &reqBody) //nolint:errcheck,gosec
		assert.Equal(t, "v1.0.0", reqBody["tag_name"])

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{ //nolint:errcheck,gosec
			"id":       float64(1),
			"tag_name": "v1.0.0",
			"name":     "Release 1.0.0",
			"url":      "https://api.github.com/repos/test-org/test-repo/releases/1",
		})
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "create_release",
		"owner":     "test-org",
		"repo":      "test-repo",
		"tag_name":  "v1.0.0",
		"name":      "Release 1.0.0",
		"body":      "First release",
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
	result := data["result"].(map[string]any)
	assert.Equal(t, "v1.0.0", result["tag_name"])
}

func TestProvider_Execute_DeleteRelease(t *testing.T) {
	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, "/repos/test-org/test-repo/releases/42", r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	})

	output, err := p.execute(context.Background(), map[string]any{
		"operation":  "delete_release",
		"owner":      "test-org",
		"repo":       "test-repo",
		"release_id": float64(42),
		"api_base":   baseURL,
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
	result := data["result"].(map[string]any)
	assert.Equal(t, true, result["deleted"])
}

// ─── PR Comments Tests ───────────────────────────────────────────────────────

func TestProvider_Execute_ListPRComments(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t,
		func(query string, vars map[string]any) {
			assert.Contains(t, query, "pullRequest(number:")
			assert.Contains(t, query, "comments(first:")
			assert.Equal(t, float64(5), vars["number"])
		},
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"pullRequest": map[string]any{
						"comments": map[string]any{
							"nodes": []any{
								map[string]any{
									"id":        "IC_001",
									"body":      "Codecov report: patch coverage is 85%",
									"createdAt": "2025-01-01T00:00:00Z",
									"author":    map[string]any{"login": "codecov-bot"},
									"url":       "https://github.com/test-org/test-repo/pull/5#issuecomment-1",
								},
								map[string]any{
									"id":        "IC_002",
									"body":      "LGTM!",
									"createdAt": "2025-01-02T00:00:00Z",
									"author":    map[string]any{"login": "reviewer"},
									"url":       "https://github.com/test-org/test-repo/pull/5#issuecomment-2",
								},
							},
						},
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "list_pr_comments",
		"owner":     "test-org",
		"repo":      "test-repo",
		"number":    float64(5),
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].([]any)
	assert.Len(t, result, 2)
	comment1 := result[0].(map[string]any)
	assert.Equal(t, "IC_001", comment1["id"])
	assert.Contains(t, comment1["body"].(string), "Codecov")
}

func TestExecuteListPRComments_MissingNumber(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.executeListPRComments(t.Context(), nil, "https://api.github.com", "owner", "repo", map[string]any{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "number")
}

// ─── StatusCheckRollup Tests ─────────────────────────────────────────────────

func TestProvider_Execute_GetPullRequest_StatusCheckRollup(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t,
		func(query string, _ map[string]any) {
			assert.Contains(t, query, "statusCheckRollup")
		},
		map[string]any{
			"data": map[string]any{
				"repository": map[string]any{
					"pullRequest": map[string]any{
						"id":             "PR_001",
						"number":         float64(10),
						"title":          "My PR",
						"state":          "OPEN",
						"reviewDecision": "APPROVED",
						"commits":        map[string]any{"totalCount": float64(3)},
						"comments":       map[string]any{"totalCount": float64(1)},
						"reviews":        map[string]any{"totalCount": float64(2)},
						"statusCheckRollup": map[string]any{
							"nodes": []any{
								map[string]any{
									"commit": map[string]any{
										"statusCheckRollup": map[string]any{
											"state": "SUCCESS",
											"contexts": map[string]any{
												"nodes": []any{
													map[string]any{
														"__typename": "CheckRun",
														"name":       "build",
														"status":     "COMPLETED",
														"conclusion": "SUCCESS",
														"detailsUrl": "https://example.com/build",
													},
													map[string]any{
														"__typename": "StatusContext",
														"context":    "ci/circleci",
														"state":      "SUCCESS",
														"targetUrl":  "https://example.com/ci",
													},
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	))

	output, err := p.execute(context.Background(), map[string]any{
		"operation": "get_pull_request",
		"owner":     "test-org",
		"repo":      "test-repo",
		"number":    float64(10),
		"api_base":  baseURL,
	})

	require.NoError(t, err)
	pr := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, "My PR", pr["title"])

	rollup := pr["statusCheckRollup"].(map[string]any)
	assert.Equal(t, "SUCCESS", rollup["state"])
	checks := rollup["checks"].([]any)
	assert.Len(t, checks, 2)
}

// ─── Error Handling Tests ────────────────────────────────────────────────────

func TestProvider_Execute_MissingOperation(t *testing.T) {
	t.Parallel()

	p := newProvider()
	_, err := p.execute(context.Background(), map[string]any{
		"owner": "test",
		"repo":  "test",
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "'operation' is required")
}

func TestProvider_Execute_UnknownOperation(t *testing.T) {
	p := newProvider()
	_, err := p.execute(context.Background(), map[string]any{
		"operation": "delete_everything",
		"owner":     "test",
		"repo":      "test",
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unknown operation")
}

func TestProvider_Execute_GraphQLError(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t, nil,
		map[string]any{
			"errors": []any{
				map[string]any{"message": "Could not resolve to a Repository", "type": "NOT_FOUND"},
			},
		},
	))

	_, err := p.execute(context.Background(), map[string]any{
		"operation": "get_repo",
		"owner":     "nonexistent",
		"repo":      "repo",
		"api_base":  baseURL,
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "Could not resolve to a Repository")
}

func TestProvider_Execute_HTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]any{"message": "Bad credentials"}) //nolint:errcheck,gosec
	}))
	defer server.Close()

	client := httpc.NewClient(&httpc.ClientConfig{EnableCache: false, RetryMax: 0, IPPolicy: httpc.AllowAllPrivateIPs()})
	p := newProvider(WithClient(client))

	_, err := p.execute(context.Background(), map[string]any{
		"operation": "get_repo",
		"owner":     "test",
		"repo":      "test",
		"api_base":  server.URL,
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "Bad credentials")
}

func TestProvider_Execute_MissingOwnerRepo(t *testing.T) {
	t.Parallel()

	p := newProvider()

	tests := []struct {
		name   string
		inputs map[string]any
	}{
		{"missing both", map[string]any{"operation": "get_repo"}},
		{"missing repo", map[string]any{"operation": "create_issue", "owner": "org"}},
		{"missing owner", map[string]any{"operation": "create_release", "repo": "r"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := p.execute(context.Background(), tt.inputs)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "'owner' and 'repo' are required")
		})
	}
}

func TestProvider_Execute_CreateRepo_SkipsOwnerRepoValidation(t *testing.T) {
	t.Parallel()

	// create_repo should NOT fail the owner/repo validation even without owner
	p := newProvider()
	ctx := sdkprovider.WithDryRun(context.Background(), true)
	output, err := p.execute(ctx, map[string]any{
		"operation": "create_repo",
		"repo":      "test-repo",
	})
	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
}

func TestProvider_Execute_ActionErrorReturnsError(t *testing.T) {
	p, baseURL := testProvider(t, graphqlHandler(t, nil,
		map[string]any{
			"errors": []any{
				map[string]any{"message": "Repository not found", "type": "NOT_FOUND"},
			},
		},
	))

	_, err := p.execute(context.Background(), map[string]any{
		"operation": "create_issue",
		"owner":     "nonexistent",
		"repo":      "repo",
		"title":     "Test",
		"api_base":  baseURL,
	})

	// Action operations now return Go errors so the executor can stop downstream actions
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Repository not found")
}

// ─── Dry Run Tests ───────────────────────────────────────────────────────────

func TestProvider_Execute_DryRun_ReadOperation(t *testing.T) {
	p := newProvider()
	ctx := sdkprovider.WithDryRun(context.Background(), true)

	output, err := p.execute(ctx, map[string]any{
		"operation": "get_repo",
		"owner":     "test",
		"repo":      "test",
	})

	require.NoError(t, err)
	result := output.Data.(map[string]any)["result"].(map[string]any)
	assert.Equal(t, true, result["dry_run"])
	assert.Equal(t, "get_repo", result["operation"])
}

func TestProvider_Execute_DryRun_WriteOperation(t *testing.T) {
	p := newProvider()
	ctx := sdkprovider.WithDryRun(context.Background(), true)

	output, err := p.execute(ctx, map[string]any{
		"operation": "create_issue",
		"owner":     "test",
		"repo":      "test",
		"title":     "Test Issue",
	})

	require.NoError(t, err)
	data := output.Data.(map[string]any)
	assert.Equal(t, true, data["success"])
	assert.Equal(t, "create_issue", data["operation"])
}

func TestProvider_Execute_DryRun_EmptyOperation(t *testing.T) {
	t.Parallel()

	p := newProvider()
	ctx := sdkprovider.WithDryRun(context.Background(), true)

	_, err := p.execute(ctx, map[string]any{
		"owner": "test",
		"repo":  "test",
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "'operation' is required")
}

// ─── Helper Tests ────────────────────────────────────────────────────────────

func TestGetIntInput(t *testing.T) {
	tests := []struct {
		name   string
		inputs map[string]any
		key    string
		want   int
		wantOK bool
	}{
		{"float64", map[string]any{"n": float64(42)}, "n", 42, true},
		{"int", map[string]any{"n": 42}, "n", 42, true},
		{"int64", map[string]any{"n": int64(42)}, "n", 42, true},
		{"missing", map[string]any{}, "n", 0, false},
		{"string", map[string]any{"n": "42"}, "n", 0, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := getIntInput(tt.inputs, tt.key)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantOK, ok)
		})
	}
}

func TestMapPRState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		want    []string
		wantErr string
	}{
		{name: "lowercase open", input: "open", want: []string{"OPEN"}},
		{name: "uppercase OPEN", input: "OPEN", want: []string{"OPEN"}},
		{name: "lowercase closed", input: "closed", want: []string{"CLOSED"}},
		{name: "uppercase CLOSED", input: "CLOSED", want: []string{"CLOSED"}},
		{name: "lowercase merged", input: "merged", want: []string{"MERGED"}},
		{name: "uppercase MERGED", input: "MERGED", want: []string{"MERGED"}},
		{name: "lowercase all", input: "all", want: nil},
		{name: "uppercase ALL", input: "ALL", want: nil},
		{name: "empty string defaults to OPEN", input: "", want: []string{"OPEN"}},
		{name: "invalid state", input: "draft", wantErr: "list_pull_requests: invalid 'state'"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := mapPRState(tc.input)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestMapIssueState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		want    []string
		wantErr string
	}{
		{name: "lowercase open", input: "open", want: []string{"OPEN"}},
		{name: "uppercase OPEN", input: "OPEN", want: []string{"OPEN"}},
		{name: "lowercase closed", input: "closed", want: []string{"CLOSED"}},
		{name: "uppercase CLOSED", input: "CLOSED", want: []string{"CLOSED"}},
		{name: "lowercase all", input: "all", want: nil},
		{name: "uppercase ALL", input: "ALL", want: nil},
		{name: "empty string defaults to OPEN", input: "", want: []string{"OPEN"}},
		{name: "lowercase merged rejected", input: "merged", wantErr: "'merged' is only valid for list_pull_requests"},
		{name: "uppercase MERGED rejected", input: "MERGED", wantErr: "'merged' is only valid for list_pull_requests"},
		{name: "unknown state rejected", input: "draft", wantErr: "list_issues: invalid 'state'"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := mapIssueState(tc.input)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGraphqlEndpoint(t *testing.T) {
	assert.Equal(t, "https://api.github.com/graphql", graphqlEndpoint("https://api.github.com"))
	assert.Equal(t, "https://api.github.com/graphql", graphqlEndpoint("https://api.github.com/"))
	assert.Equal(t, "https://ghe.example.com/api/graphql", graphqlEndpoint("https://ghe.example.com/api/v3"))
	assert.Equal(t, "https://ghe.example.com/graphql", graphqlEndpoint("https://ghe.example.com"))
}

func TestPathBasename(t *testing.T) {
	assert.Equal(t, "file.go", pathBasename("src/main/file.go"))
	assert.Equal(t, "README.md", pathBasename("README.md"))
	assert.Equal(t, "file.go", pathBasename("a/b/c/file.go"))
}

func TestGraphQLError(t *testing.T) {
	single := &GraphQLError{Errors: []graphqlError{{Message: "not found", Type: "NOT_FOUND"}}}
	assert.Contains(t, single.Error(), "not found")
	assert.Contains(t, single.Error(), "NOT_FOUND")

	multi := &GraphQLError{Errors: []graphqlError{{Message: "err1"}, {Message: "err2"}}}
	assert.Contains(t, multi.Error(), "err1")
	assert.Contains(t, multi.Error(), "err2")

	empty := &GraphQLError{}
	assert.Equal(t, "unknown GraphQL error", empty.Error())
}

func TestMapIssueStateForMutation(t *testing.T) {
	t.Parallel()

	got, err := mapIssueStateForMutation("open")
	require.NoError(t, err)
	assert.Equal(t, "OPEN", got)

	got, err = mapIssueStateForMutation("OPEN")
	require.NoError(t, err)
	assert.Equal(t, "OPEN", got)

	got, err = mapIssueStateForMutation("closed")
	require.NoError(t, err)
	assert.Equal(t, "CLOSED", got)

	got, err = mapIssueStateForMutation("CLOSED")
	require.NoError(t, err)
	assert.Equal(t, "CLOSED", got)

	_, err = mapIssueStateForMutation("OTHER")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "update_issue: invalid 'state'")

	_, err = mapIssueStateForMutation("merged")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "'merged' is only valid for list_pull_requests")
}

func TestStateSchemaEnumAndOperationGuards(t *testing.T) {
	t.Parallel()

	t.Run("schema accepts symmetric lowercase and uppercase state enums and documents closed vs merged", func(t *testing.T) {
		t.Parallel()

		p := newProvider()
		schema := p.Descriptor().Schema
		sv := sdkprovider.NewSchemaValidator()

		stateProp, ok := schema.Properties["state"]
		require.True(t, ok)
		assert.Nil(t, stateProp.Default, "shared state property must not declare a schema default so update mutations leave omitted state unchanged")
		assert.Contains(t, stateProp.Description, "list_pull_requests")
		assert.Contains(t, stateProp.Description, "closed")
		assert.Contains(t, stateProp.Description, "merged")

		validEnums := []string{"open", "closed", "merged", "all", "OPEN", "CLOSED", "MERGED", "ALL"}
		for _, val := range validEnums {
			err := sv.ValidateInputs(map[string]any{
				"operation": "list_pull_requests",
				"owner":     "octocat",
				"repo":      "hello-world",
				"state":     val,
			}, schema)
			assert.NoError(t, err, "state=%q should pass schema validation", val)
		}

		for _, invalidVal := range []string{"draft", "pending", ""} {
			err := sv.ValidateInputs(map[string]any{
				"operation": "list_pull_requests",
				"owner":     "octocat",
				"repo":      "hello-world",
				"state":     invalidVal,
			}, schema)
			assert.Error(t, err, "state=%q should fail schema validation", invalidVal)
		}
	})

	t.Run("list_pull_requests handles lowercase merged and uppercase ALL identically", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name       string
			state      string
			wantStates any
		}{
			{name: "lowercase merged", state: "merged", wantStates: []any{"MERGED"}},
			{name: "uppercase MERGED", state: "MERGED", wantStates: []any{"MERGED"}},
			{name: "lowercase closed", state: "closed", wantStates: []any{"CLOSED"}},
			{name: "lowercase all", state: "all", wantStates: nil},
			{name: "uppercase ALL", state: "ALL", wantStates: nil},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				p, baseURL := testProvider(t, graphqlHandler(t,
					func(_ string, vars map[string]any) {
						if tc.wantStates == nil {
							_, hasStates := vars["states"]
							assert.False(t, hasStates)
						} else {
							assert.Equal(t, tc.wantStates, vars["states"])
						}
					},
					map[string]any{
						"data": map[string]any{
							"repository": map[string]any{
								"pullRequests": map[string]any{
									"nodes": []any{
										map[string]any{"number": float64(7), "title": "Merged PR", "state": "MERGED"},
									},
								},
							},
						},
					},
				))

				out, err := p.execute(context.Background(), map[string]any{
					"operation": "list_pull_requests",
					"owner":     "octocat",
					"repo":      "hello-world",
					"state":     tc.state,
					"api_base":  baseURL,
				})
				require.NoError(t, err)
				prs := out.Data.(map[string]any)["result"].([]any)
				require.Len(t, prs, 1)
			})
		}
	})

	t.Run("invalid operation-specific state values fail before making network calls", func(t *testing.T) {
		t.Parallel()

		var networkCalls atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			networkCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		})

		cases := []struct {
			name    string
			dryRun  bool
			inputs  map[string]any
			wantErr string
		}{
			{
				name:    "list_issues rejects lowercase merged",
				inputs:  map[string]any{"operation": "list_issues", "owner": "o", "repo": "r", "state": "merged", "milestone": "v1.0"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "list_issues rejects uppercase MERGED",
				inputs:  map[string]any{"operation": "list_issues", "owner": "o", "repo": "r", "state": "MERGED"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "list_issues rejects non-string state",
				inputs:  map[string]any{"operation": "list_issues", "owner": "o", "repo": "r", "state": 42},
				wantErr: "list_issues: 'state' must be a string",
			},
			{
				name:    "list_issues dry-run rejects merged",
				dryRun:  true,
				inputs:  map[string]any{"operation": "list_issues", "owner": "o", "repo": "r", "state": "merged"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "list_pull_requests rejects unknown state",
				inputs:  map[string]any{"operation": "list_pull_requests", "owner": "o", "repo": "r", "state": "draft"},
				wantErr: "list_pull_requests: invalid 'state'",
			},
			{
				name:    "update_issue rejects merged before resolving issue ID",
				inputs:  map[string]any{"operation": "update_issue", "owner": "o", "repo": "r", "number": 1, "state": "merged"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "update_issue rejects MERGED before resolving issue ID",
				inputs:  map[string]any{"operation": "update_issue", "owner": "o", "repo": "r", "number": 1, "state": "MERGED"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "update_issue rejects all before resolving issue ID",
				inputs:  map[string]any{"operation": "update_issue", "owner": "o", "repo": "r", "number": 1, "state": "all"},
				wantErr: "update_issue: invalid 'state'",
			},
			{
				name:    "update_issue rejects invalid state_reason before resolving issue ID",
				inputs:  map[string]any{"operation": "update_issue", "owner": "o", "repo": "r", "number": 1, "state_reason": "bogus"},
				wantErr: "invalid state_reason",
			},
			{
				name:    "update_pull_request rejects merged before resolving PR",
				inputs:  map[string]any{"operation": "update_pull_request", "owner": "o", "repo": "r", "number": 1, "state": "merged"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "update_pull_request rejects MERGED before resolving PR",
				inputs:  map[string]any{"operation": "update_pull_request", "owner": "o", "repo": "r", "number": 1, "state": "MERGED"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "update_pull_request rejects ALL before resolving PR",
				inputs:  map[string]any{"operation": "update_pull_request", "owner": "o", "repo": "r", "number": 1, "state": "ALL"},
				wantErr: "update_pull_request: invalid 'state'",
			},
			{
				name:    "list_milestones rejects merged",
				inputs:  map[string]any{"operation": "list_milestones", "owner": "o", "repo": "r", "state": "merged"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "list_milestones rejects MERGED",
				inputs:  map[string]any{"operation": "list_milestones", "owner": "o", "repo": "r", "state": "MERGED"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "list_milestones rejects unknown state",
				inputs:  map[string]any{"operation": "list_milestones", "owner": "o", "repo": "r", "state": "draft"},
				wantErr: "list_milestones: invalid 'state'",
			},
			{
				name:    "create_milestone rejects merged",
				inputs:  map[string]any{"operation": "create_milestone", "owner": "o", "repo": "r", "title": "v1.0", "state": "merged"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "create_milestone rejects all",
				inputs:  map[string]any{"operation": "create_milestone", "owner": "o", "repo": "r", "title": "v1.0", "state": "all"},
				wantErr: "create_milestone: invalid 'state'",
			},
			{
				name:    "update_milestone rejects MERGED",
				inputs:  map[string]any{"operation": "update_milestone", "owner": "o", "repo": "r", "milestone_number": 1, "state": "MERGED"},
				wantErr: "'merged' is only valid for list_pull_requests",
			},
			{
				name:    "update_milestone rejects ALL",
				inputs:  map[string]any{"operation": "update_milestone", "owner": "o", "repo": "r", "milestone_number": 1, "state": "ALL"},
				wantErr: "update_milestone: invalid 'state'",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				in := make(map[string]any, len(tc.inputs)+1)
				for k, v := range tc.inputs {
					in[k] = v
				}
				in["api_base"] = baseURL
				ctx := context.Background()
				if tc.dryRun {
					ctx = sdkprovider.WithDryRun(ctx, true)
				}
				_, err := p.execute(ctx, in)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			})
		}

		assert.Equal(t, int32(0), networkCalls.Load(), "invalid state inputs must fail before making any network requests")
	})

	t.Run("milestone and update_pull_request normalize valid case-insensitive states", func(t *testing.T) {
		t.Parallel()

		// Verify REST milestone state normalization (OPEN/CLOSED/ALL -> lowercase)
		var milestoneQueryState string
		var milestonePostState string
		var milestonePatchState string
		msProvider, msBaseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet {
				milestoneQueryState = r.URL.Query().Get("state")
				_ = json.NewEncoder(w).Encode([]any{})
				return
			}
			var body map[string]any
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			stateVal, _ := body["state"].(string)
			if r.Method == http.MethodPost {
				milestonePostState = stateVal
				w.WriteHeader(http.StatusCreated)
			} else {
				milestonePatchState = stateVal
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"number": float64(1), "state": stateVal})
		})

		for _, listCase := range []struct {
			in   string
			want string
		}{
			{in: "OPEN", want: "open"},
			{in: "CLOSED", want: "closed"},
			{in: "ALL", want: "all"},
		} {
			_, err := msProvider.execute(context.Background(), map[string]any{
				"operation": "list_milestones",
				"owner":     "o",
				"repo":      "r",
				"state":     listCase.in,
				"api_base":  msBaseURL,
			})
			require.NoError(t, err)
			assert.Equal(t, listCase.want, milestoneQueryState)
		}

		_, err := msProvider.execute(context.Background(), map[string]any{
			"operation": "create_milestone",
			"owner":     "o",
			"repo":      "r",
			"title":     "v1.0",
			"state":     "OPEN",
			"api_base":  msBaseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, "open", milestonePostState)

		_, err = msProvider.execute(context.Background(), map[string]any{
			"operation":        "update_milestone",
			"owner":            "o",
			"repo":             "r",
			"milestone_number": 1,
			"state":            "CLOSED",
			"api_base":         msBaseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, "closed", milestonePatchState)

		// Verify update_pull_request forwards valid OPEN/CLOSED state to UpdatePullRequestInput
		var gotMutState any
		prProvider, prBaseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			var req graphqlRequest
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(req.Query, "updatePullRequest") {
				inMap, _ := req.Variables["input"].(map[string]any)
				gotMutState = inMap["state"]
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"updatePullRequest": map[string]any{
							"pullRequest": map[string]any{
								"id":     "PR_kwDO1",
								"number": float64(5),
								"state":  "CLOSED",
							},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"id":      "PR_kwDO1",
							"number":  float64(5),
							"state":   "OPEN",
							"isDraft": false,
						},
					},
				},
			})
		})

		_, err = prProvider.execute(context.Background(), map[string]any{
			"operation": "update_pull_request",
			"owner":     "o",
			"repo":      "r",
			"number":    5,
			"state":     "closed",
			"api_base":  prBaseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, "CLOSED", gotMutState)
	})

	t.Run("host schema default resolution preserves omitted state across update and list operations", func(t *testing.T) {
		t.Parallel()

		resolveHostDefaults := func(t *testing.T, p *Provider, raw map[string]any) map[string]any {
			t.Helper()
			schema := p.Descriptor().Schema
			resolved := make(map[string]any, len(raw))
			for k, v := range raw {
				resolved[k] = v
			}
			for propName, propSchema := range schema.Properties {
				if _, provided := resolved[propName]; !provided && propSchema != nil && propSchema.Default != nil {
					var defaultVal any
					require.NoError(t, json.Unmarshal(propSchema.Default, &defaultVal))
					resolved[propName] = defaultVal
				}
			}
			require.NoError(t, sdkprovider.NewSchemaValidator().ValidateInputs(resolved, schema))
			return resolved
		}

		// 1. update_pull_request with title/body only on a closed PR omits state in UpdatePullRequestInput.
		var gotPRUpdateInput map[string]any
		prProvider, prBaseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			var req graphqlRequest
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(req.Query, "updatePullRequest") {
				gotPRUpdateInput, _ = req.Variables["input"].(map[string]any)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"updatePullRequest": map[string]any{
							"pullRequest": map[string]any{
								"id":     "PR_kwDO_closed",
								"number": float64(8),
								"title":  "Updated title",
								"body":   "Updated body",
								"state":  "CLOSED",
							},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"pullRequest": map[string]any{
							"id":      "PR_kwDO_closed",
							"number":  float64(8),
							"state":   "CLOSED",
							"isDraft": false,
						},
					},
				},
			})
		})

		prInputs := resolveHostDefaults(t, prProvider, map[string]any{
			"operation": "update_pull_request",
			"owner":     "o",
			"repo":      "r",
			"number":    8,
			"title":     "Updated title",
			"body":      "Updated body",
			"api_base":  prBaseURL,
		})
		_, hasInjectedState := prInputs["state"]
		assert.False(t, hasInjectedState, "host default resolution must not inject state")
		_, err := prProvider.execute(context.Background(), prInputs)
		require.NoError(t, err)
		require.NotNil(t, gotPRUpdateInput)
		_, hasMutState := gotPRUpdateInput["state"]
		assert.False(t, hasMutState, "title/body-only update_pull_request must not send state")

		// 2. update_issue with title only on a closed issue omits state in UpdateIssueInput.
		var gotIssueUpdateInput map[string]any
		issueProvider, issueBaseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			var req graphqlRequest
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(req.Query, "updateIssue") {
				gotIssueUpdateInput, _ = req.Variables["input"].(map[string]any)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"updateIssue": map[string]any{
							"issue": map[string]any{
								"id":     "I_kwDO_closed",
								"number": float64(9),
								"title":  "Updated issue title",
								"state":  "CLOSED",
							},
						},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"repository": map[string]any{
						"issue": map[string]any{"id": "I_kwDO_closed"},
					},
				},
			})
		})

		issueInputs := resolveHostDefaults(t, issueProvider, map[string]any{
			"operation": "update_issue",
			"owner":     "o",
			"repo":      "r",
			"number":    9,
			"title":     "Updated issue title",
			"api_base":  issueBaseURL,
		})
		_, err = issueProvider.execute(context.Background(), issueInputs)
		require.NoError(t, err)
		require.NotNil(t, gotIssueUpdateInput)
		_, hasIssueMutState := gotIssueUpdateInput["state"]
		assert.False(t, hasIssueMutState, "title-only update_issue must not send state")

		// 3. update_milestone with title only omits state in PATCH body, while list operations default omitted state to open.
		var gotMilestonePatch map[string]any
		var gotMilestoneListState string
		var gotPRListStates any
		var gotIssueListStates any
		listProvider, listBaseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.Method {
			case http.MethodPatch:
				_ = json.NewDecoder(r.Body).Decode(&gotMilestonePatch)
				_ = json.NewEncoder(w).Encode(map[string]any{"number": float64(3), "state": "closed"})
			case http.MethodGet:
				gotMilestoneListState = r.URL.Query().Get("state")
				_ = json.NewEncoder(w).Encode([]any{})
			default:
				var req graphqlRequest
				_ = json.NewDecoder(r.Body).Decode(&req)
				if strings.Contains(req.Query, "pullRequests(") {
					gotPRListStates = req.Variables["states"]
					_ = json.NewEncoder(w).Encode(map[string]any{
						"data": map[string]any{
							"repository": map[string]any{"pullRequests": map[string]any{"nodes": []any{}}},
						},
					})
					return
				}
				gotIssueListStates = req.Variables["states"]
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{
						"repository": map[string]any{"issues": map[string]any{"nodes": []any{}}},
					},
				})
			}
		})

		msPatchInputs := resolveHostDefaults(t, listProvider, map[string]any{
			"operation":        "update_milestone",
			"owner":            "o",
			"repo":             "r",
			"milestone_number": 3,
			"title":            "Updated milestone",
			"api_base":         listBaseURL,
		})
		_, err = listProvider.execute(context.Background(), msPatchInputs)
		require.NoError(t, err)
		_, hasMSState := gotMilestonePatch["state"]
		assert.False(t, hasMSState, "title-only update_milestone must not send state")

		for _, op := range []string{"list_pull_requests", "list_issues", "list_milestones"} {
			listInputs := resolveHostDefaults(t, listProvider, map[string]any{
				"operation": op,
				"owner":     "o",
				"repo":      "r",
				"api_base":  listBaseURL,
			})
			_, err = listProvider.execute(context.Background(), listInputs)
			require.NoError(t, err)
		}
		assert.Equal(t, []any{"OPEN"}, gotPRListStates)
		assert.Equal(t, []any{"OPEN"}, gotIssueListStates)
		assert.Equal(t, "open", gotMilestoneListState)
	})
}

func TestGetStringInputWithAliases(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		inputs   map[string]any
		key      string
		aliases  []string
		expected string
	}{
		{
			name:     "primary key found",
			inputs:   map[string]any{"commit_sha": "abc123"},
			key:      "commit_sha",
			aliases:  []string{"sha"},
			expected: "abc123",
		},
		{
			name:     "alias found",
			inputs:   map[string]any{"sha": "def456"},
			key:      "commit_sha",
			aliases:  []string{"sha"},
			expected: "def456",
		},
		{
			name:     "primary takes precedence over alias",
			inputs:   map[string]any{"commit_sha": "primary", "sha": "alias"},
			key:      "commit_sha",
			aliases:  []string{"sha"},
			expected: "primary",
		},
		{
			name:     "no match returns empty",
			inputs:   map[string]any{"other": "value"},
			key:      "commit_sha",
			aliases:  []string{"sha"},
			expected: "",
		},
		{
			name:     "no aliases",
			inputs:   map[string]any{"ref": "main"},
			key:      "ref",
			expected: "main",
		},
		{
			name:     "second alias matches",
			inputs:   map[string]any{"s": "short"},
			key:      "commit_sha",
			aliases:  []string{"sha", "s"},
			expected: "short",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result := getStringInputWithAliases(tt.inputs, tt.key, tt.aliases...)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestRequiredInputError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		operation  string
		field      string
		inputs     map[string]any
		hint       string
		wantField  string
		wantOp     string
		wantInputs bool
		wantHint   string
	}{
		{
			name:      "basic error with no extra inputs",
			operation: "list_commit_pulls",
			field:     "commit_sha",
			inputs:    map[string]any{"operation": "list_commit_pulls", "owner": "o", "repo": "r"},
			wantField: "commit_sha",
			wantOp:    "list_commit_pulls",
		},
		{
			name:       "error shows user inputs excluding common keys",
			operation:  "list_commit_pulls",
			field:      "commit_sha",
			inputs:     map[string]any{"operation": "list_commit_pulls", "owner": "o", "repo": "r", "sha": "abc"},
			wantField:  "commit_sha",
			wantOp:     "list_commit_pulls",
			wantInputs: true,
		},
		{
			name:      "error with hint",
			operation: "create_commit",
			field:     "expected_head_oid",
			inputs:    map[string]any{"operation": "create_commit", "owner": "o", "repo": "r"},
			hint:      "use get_head_oid to fetch it",
			wantField: "expected_head_oid",
			wantOp:    "create_commit",
			wantHint:  "use get_head_oid to fetch it",
		},
		{
			name:       "error with extra inputs and hint",
			operation:  "create_branch",
			field:      "oid",
			inputs:     map[string]any{"operation": "create_branch", "owner": "o", "repo": "r", "branch": "main"},
			hint:       "commit SHA to point the branch at",
			wantField:  "oid",
			wantOp:     "create_branch",
			wantInputs: true,
			wantHint:   "commit SHA to point the branch at",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := requiredInputError(tt.operation, tt.field, tt.inputs, tt.hint)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantField)
			assert.Contains(t, err.Error(), tt.wantOp)
			if tt.wantInputs {
				assert.Contains(t, err.Error(), "received inputs:")
			}
			if tt.wantHint != "" {
				assert.Contains(t, err.Error(), tt.wantHint)
			}
		})
	}
}

func BenchmarkRequiredInputError(b *testing.B) {
	inputs := map[string]any{
		"operation": "list_commit_pulls",
		"owner":     "org",
		"repo":      "repo",
		"sha":       "abc123",
		"per_page":  30,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = requiredInputError("list_commit_pulls", "commit_sha", inputs, "")
	}
}

// ─── WriteOperations Tests ──────────────────────────────────────────

func TestProvider_WriteOperations(t *testing.T) {
	t.Parallel()

	p := newProvider()
	ops := p.Descriptor().WriteOperations

	assert.NotEmpty(t, ops, "should have write operations")
	assert.Contains(t, ops, "create_label")
	assert.Contains(t, ops, "fork_repo")
	assert.Contains(t, ops, "merge_pull_request")
	assert.Contains(t, ops, "set_custom_properties")
	assert.NotContains(t, ops, "list_labels")
	assert.NotContains(t, ops, "get_repo")
	assert.NotContains(t, ops, "api_call")
}

func TestProvider_WriteOperations_CoverAllOperations(t *testing.T) {
	t.Parallel()

	p := newProvider()
	ops := p.Descriptor().WriteOperations
	writeSet := make(map[string]bool, len(ops))
	for _, op := range ops {
		writeSet[op] = true
	}

	// Every operation must be either in readOperations or writeOps (except api_call)
	for _, op := range allOperations {
		if op == "api_call" {
			continue // intentionally unclassified
		}
		isRead := readOperations[op]
		isWrite := writeSet[op]
		assert.True(t, isRead || isWrite,
			"operation %q is not classified as read or write — add it to readOperations or Descriptor.WriteOperations", op)
		assert.False(t, isRead && isWrite,
			"operation %q is classified as both read and write", op)
	}
}

// ─── ConfigureProvider Tests ─────────────────────────────────────────────────

func TestConfigureProvider_UnknownProvider(t *testing.T) {
	t.Parallel()

	p := NewPlugin()
	err := p.ConfigureProvider(context.Background(), "unknown", sdkplugin.ProviderConfig{})
	assert.ErrorContains(t, err, "unknown provider")
}

func TestConfigureProvider_NoSettings(t *testing.T) {
	t.Parallel()

	p := NewPlugin()
	err := p.ConfigureProvider(context.Background(), ProviderName, sdkplugin.ProviderConfig{})
	require.NoError(t, err)
	assert.False(t, p.provider.allowPrivateIPs)
}

func TestConfigureProvider_AllowPrivateIPs(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(map[string]any{"allowPrivateIPs": true})
	require.NoError(t, err)
	cfg := sdkplugin.ProviderConfig{
		Settings: map[string]json.RawMessage{
			"httpClient": raw,
		},
	}

	p := NewPlugin()
	err = p.ConfigureProvider(context.Background(), ProviderName, cfg)
	require.NoError(t, err)
	assert.True(t, p.provider.allowPrivateIPs)
}

func TestConfigureProvider_DisallowPrivateIPs(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(map[string]any{"allowPrivateIPs": false})
	require.NoError(t, err)
	cfg := sdkplugin.ProviderConfig{
		Settings: map[string]json.RawMessage{
			"httpClient": raw,
		},
	}

	p := NewPlugin()
	p.provider.allowPrivateIPs = true // pre-set to true; config should override
	err = p.ConfigureProvider(context.Background(), ProviderName, cfg)
	require.NoError(t, err)
	assert.False(t, p.provider.allowPrivateIPs)
}

func TestConfigureProvider_MalformedHttpClientSettings(t *testing.T) {
	t.Parallel()

	cfg := sdkplugin.ProviderConfig{
		Settings: map[string]json.RawMessage{
			"httpClient": json.RawMessage(`not-valid-json`),
		},
	}

	p := NewPlugin()
	err := p.ConfigureProvider(context.Background(), ProviderName, cfg)
	assert.ErrorContains(t, err, "unmarshal httpClient settings")
}

func TestConfigureProvider_ResetsAllowPrivateIPsOnSubsequentCall(t *testing.T) {
	t.Parallel()

	// First call enables allowPrivateIPs.
	raw, err := json.Marshal(map[string]any{"allowPrivateIPs": true})
	require.NoError(t, err)
	p := NewPlugin()
	err = p.ConfigureProvider(context.Background(), ProviderName, sdkplugin.ProviderConfig{
		Settings: map[string]json.RawMessage{"httpClient": raw},
	})
	require.NoError(t, err)
	assert.True(t, p.provider.allowPrivateIPs)

	// Second call omits the httpClient block entirely; allowPrivateIPs should revert to false.
	err = p.ConfigureProvider(context.Background(), ProviderName, sdkplugin.ProviderConfig{})
	require.NoError(t, err)
	assert.False(t, p.provider.allowPrivateIPs)
}

func TestConfigureProvider_InvalidatesCachedClient(t *testing.T) {
	t.Parallel()

	p := NewPlugin()
	// Simulate a previously cached client.
	p.provider.client = httpc.NewClient(&httpc.ClientConfig{})

	err := p.ConfigureProvider(context.Background(), ProviderName, sdkplugin.ProviderConfig{})
	require.NoError(t, err)
	assert.Nil(t, p.provider.client, "ConfigureProvider should clear the cached client")
}
