// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"

	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamsOperations_RegistrationAndScope(t *testing.T) {
	t.Parallel()

	p := newProvider()
	writeOps := p.Descriptor().WriteOperations
	schema := p.Descriptor().Schema
	validator := sdkprovider.NewSchemaValidator()

	expectedRead := []string{"list_org_teams", "get_org_team", "list_repo_teams"}
	expectedWrite := []string{"add_or_update_repo_team", "remove_repo_team"}
	expectedOrgScoped := []string{"list_org_teams", "get_org_team"}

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
	assert.False(t, orgScopedOperations["list_repo_teams"])
	assert.False(t, orgScopedOperations["add_or_update_repo_team"])
	assert.False(t, orgScopedOperations["remove_repo_team"])

	require.NoError(t, validator.ValidateInputs(map[string]any{
		"operation":  "add_or_update_repo_team",
		"owner":      "my-org",
		"repo":       "my-repo",
		"team_org":   "parent-org",
		"team_slug":  "platform-team",
		"permission": "maintain",
	}, schema))
}

func TestTeamsOperations_HappyPaths(t *testing.T) {
	t.Parallel()

	t.Run("list_org_teams omits repo and returns team id and slug", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/orgs/my-org/teams", r.URL.EscapedPath())
			assert.Equal(t, "50", r.URL.Query().Get("per_page"))

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": float64(101), "slug": "platform-team", "name": "Platform Team"},
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "list_org_teams",
			"owner":     "my-org",
			"per_page":  50,
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		teams := out.Data.(map[string]any)["result"].([]any)
		require.Len(t, teams, 1)
		first := teams[0].(map[string]any)
		assert.Equal(t, float64(101), first["id"])
		assert.Equal(t, "platform-team", first["slug"])
	})

	t.Run("get_org_team omits repo and fetches team by slug", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/orgs/my-org/teams/platform-team", r.URL.EscapedPath())

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":   float64(202),
				"slug": "platform-team",
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "get_org_team",
			"owner":     "my-org",
			"team_slug": "platform-team",
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		team := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, float64(202), team["id"])
		assert.Equal(t, "platform-team", team["slug"])
	})

	t.Run("list_repo_teams fetches repo teams with default per_page", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/repos/my-org/my-repo/teams", r.URL.EscapedPath())
			assert.Equal(t, "30", r.URL.Query().Get("per_page"))

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": float64(303), "slug": "security", "permission": "maintain"},
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "list_repo_teams",
			"owner":     "my-org",
			"repo":      "my-repo",
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		teams := out.Data.(map[string]any)["result"].([]any)
		require.Len(t, teams, 1)
	})

	t.Run("add_or_update_repo_team defaults team_org to owner and permission to push", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPut, r.Method)
			assert.Equal(t, "/orgs/my-org/teams/platform-team/repos/my-org/my-repo", r.URL.EscapedPath())

			var body map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, "push", body["permission"])
			w.WriteHeader(http.StatusNoContent)
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "add_or_update_repo_team",
			"owner":     "my-org",
			"repo":      "my-repo",
			"team_slug": "platform-team",
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		data := out.Data.(map[string]any)
		assert.Equal(t, true, data["success"])
		assert.Equal(t, "add_or_update_repo_team", data["operation"])
		res := data["result"].(map[string]any)
		assert.Equal(t, "my-org", res["team_org"])
		assert.Equal(t, "platform-team", res["team_slug"])
		assert.Equal(t, "push", res["permission"])
	})

	t.Run("add_or_update_repo_team supports explicit team_org and all valid permissions", func(t *testing.T) {
		t.Parallel()

		for _, perm := range validTeamPermissions {
			t.Run(perm, func(t *testing.T) {
				t.Parallel()

				p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, http.MethodPut, r.Method)
					assert.Equal(t, "/orgs/parent-org/teams/core-team/repos/child-org/app-repo", r.URL.EscapedPath())

					var body map[string]any
					require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					assert.Equal(t, perm, body["permission"])
					w.WriteHeader(http.StatusNoContent)
				})

				out, err := p.execute(context.Background(), map[string]any{
					"operation":  "add_or_update_repo_team",
					"owner":      "child-org",
					"repo":       "app-repo",
					"team_org":   "parent-org",
					"team_slug":  "core-team",
					"permission": perm,
					"api_base":   baseURL,
				})
				require.NoError(t, err)
				assert.Equal(t, true, out.Data.(map[string]any)["success"])
			})
		}
	})

	t.Run("remove_repo_team supports default and explicit team_org", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name     string
			inputs   map[string]any
			wantPath string
		}{
			{
				name: "defaults team_org to owner",
				inputs: map[string]any{
					"operation": "remove_repo_team",
					"owner":     "my-org",
					"repo":      "my-repo",
					"team_slug": "old-team",
				},
				wantPath: "/orgs/my-org/teams/old-team/repos/my-org/my-repo",
			},
			{
				name: "uses explicit team_org",
				inputs: map[string]any{
					"operation": "remove_repo_team",
					"owner":     "target-org",
					"repo":      "my-repo",
					"team_org":  "source-org",
					"team_slug": "old-team",
				},
				wantPath: "/orgs/source-org/teams/old-team/repos/target-org/my-repo",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, http.MethodDelete, r.Method)
					assert.Equal(t, tc.wantPath, r.URL.EscapedPath())
					w.WriteHeader(http.StatusNoContent)
				})

				in := make(map[string]any, len(tc.inputs)+1)
				for k, v := range tc.inputs {
					in[k] = v
				}
				in["api_base"] = baseURL

				out, err := p.execute(context.Background(), in)
				require.NoError(t, err)
				assert.Equal(t, true, out.Data.(map[string]any)["success"])
			})
		}
	})
}

func TestTeamsOperations_ValidationAndErrorPaths(t *testing.T) {
	t.Parallel()

	t.Run("validation and path-escaping failures make zero network calls", func(t *testing.T) {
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
				name:    "list_org_teams missing owner",
				inputs:  map[string]any{"operation": "list_org_teams"},
				wantErr: "'owner' is required for list_org_teams",
			},
			{
				name:    "list_org_teams dot-segment owner",
				inputs:  map[string]any{"operation": "list_org_teams", "owner": ".."},
				wantErr: "dot segments are not allowed",
			},
			{
				name:    "list_org_teams slash in owner",
				inputs:  map[string]any{"operation": "list_org_teams", "owner": "my/org"},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
			{
				name:    "list_org_teams internal whitespace in owner",
				inputs:  map[string]any{"operation": "list_org_teams", "owner": "my org"},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
			{
				name:    "list_org_teams trailing newline in owner",
				inputs:  map[string]any{"operation": "list_org_teams", "owner": "my-org\n"},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
			{
				name:    "list_org_teams backslash in owner",
				inputs:  map[string]any{"operation": "list_org_teams", "owner": `my\org`},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
			{
				name:    "get_org_team nul byte in team_slug",
				inputs:  map[string]any{"operation": "get_org_team", "owner": "my-org", "team_slug": "core\x00team"},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
			{
				name:    "list_org_teams per_page above 100",
				inputs:  map[string]any{"operation": "list_org_teams", "owner": "my-org", "per_page": 101},
				wantErr: "'per_page' must be between 1 and 100",
			},
			{
				name:    "get_org_team missing team_slug",
				inputs:  map[string]any{"operation": "get_org_team", "owner": "my-org"},
				wantErr: "'team_slug' is required for get_org_team",
			},
			{
				name:    "get_org_team non-string team_slug",
				inputs:  map[string]any{"operation": "get_org_team", "owner": "my-org", "team_slug": 42},
				wantErr: "'team_slug' must be a string",
			},
			{
				name:    "get_org_team slash in team_slug",
				inputs:  map[string]any{"operation": "get_org_team", "owner": "my-org", "team_slug": "a/b"},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
			{
				name:    "get_org_team dot-segment team_slug",
				inputs:  map[string]any{"operation": "get_org_team", "owner": "my-org", "team_slug": ".."},
				wantErr: "dot segments are not allowed",
			},
			{
				name:    "list_repo_teams missing repo",
				inputs:  map[string]any{"operation": "list_repo_teams", "owner": "my-org"},
				wantErr: "'owner' and 'repo' are required for list_repo_teams",
			},
			{
				name:    "list_repo_teams slash in repo",
				inputs:  map[string]any{"operation": "list_repo_teams", "owner": "my-org", "repo": "a/b"},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
			{
				name:    "list_repo_teams per_page above 100",
				inputs:  map[string]any{"operation": "list_repo_teams", "owner": "my-org", "repo": "my-repo", "per_page": 200},
				wantErr: "'per_page' must be between 1 and 100",
			},
			{
				name:    "add_or_update_repo_team missing team_slug",
				inputs:  map[string]any{"operation": "add_or_update_repo_team", "owner": "my-org", "repo": "my-repo"},
				wantErr: "'team_slug' is required for add_or_update_repo_team",
			},
			{
				name:    "add_or_update_repo_team invalid permission",
				inputs:  map[string]any{"operation": "add_or_update_repo_team", "owner": "my-org", "repo": "my-repo", "team_slug": "core", "permission": "owner"},
				wantErr: "invalid 'permission'",
			},
			{
				name:    "add_or_update_repo_team non-string permission",
				inputs:  map[string]any{"operation": "add_or_update_repo_team", "owner": "my-org", "repo": "my-repo", "team_slug": "core", "permission": 123},
				wantErr: "'permission' must be a string",
			},
			{
				name:    "add_or_update_repo_team explicit empty team_org fails closed",
				inputs:  map[string]any{"operation": "add_or_update_repo_team", "owner": "my-org", "repo": "my-repo", "team_slug": "core", "team_org": "   "},
				wantErr: "'team_org' cannot be empty",
			},
			{
				name:    "add_or_update_repo_team non-string team_org",
				inputs:  map[string]any{"operation": "add_or_update_repo_team", "owner": "my-org", "repo": "my-repo", "team_slug": "core", "team_org": 99},
				wantErr: "'team_org' must be a string",
			},
			{
				name:    "add_or_update_repo_team slash in team_org",
				inputs:  map[string]any{"operation": "add_or_update_repo_team", "owner": "my-org", "repo": "my-repo", "team_slug": "core", "team_org": "a/b"},
				wantErr: "slashes, whitespace, and control characters are not allowed",
			},
			{
				name:    "remove_repo_team missing team_slug",
				inputs:  map[string]any{"operation": "remove_repo_team", "owner": "my-org", "repo": "my-repo"},
				wantErr: "'team_slug' is required for remove_repo_team",
			},
			{
				name:    "remove_repo_team dot-segment team_org",
				inputs:  map[string]any{"operation": "remove_repo_team", "owner": "my-org", "repo": "my-repo", "team_slug": "core", "team_org": ".."},
				wantErr: "dot segments are not allowed",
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

		assert.Zero(t, calls.Load(), "validation errors must fail before any network request")
	})

	t.Run("upstream REST errors are wrapped with context", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name    string
			inputs  map[string]any
			status  int
			wantErr string
		}{
			{
				name:    "list_org_teams",
				inputs:  map[string]any{"operation": "list_org_teams", "owner": "my-org"},
				status:  http.StatusForbidden,
				wantErr: "listing organization teams",
			},
			{
				name:    "get_org_team",
				inputs:  map[string]any{"operation": "get_org_team", "owner": "my-org", "team_slug": "missing"},
				status:  http.StatusNotFound,
				wantErr: "getting organization team",
			},
			{
				name:    "list_repo_teams",
				inputs:  map[string]any{"operation": "list_repo_teams", "owner": "my-org", "repo": "my-repo"},
				status:  http.StatusNotFound,
				wantErr: "listing repository teams",
			},
			{
				name:    "add_or_update_repo_team",
				inputs:  map[string]any{"operation": "add_or_update_repo_team", "owner": "my-org", "repo": "my-repo", "team_slug": "core"},
				status:  http.StatusForbidden,
				wantErr: "adding/updating repository team",
			},
			{
				name:    "remove_repo_team",
				inputs:  map[string]any{"operation": "remove_repo_team", "owner": "my-org", "repo": "my-repo", "team_slug": "core"},
				status:  http.StatusNotFound,
				wantErr: "removing repository team",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(`{"message":"error"}`))
				})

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
	})
}

func TestTeamsOperations_DryRunAndDescribeWhatIf(t *testing.T) {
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
			name:      "list_org_teams omits repo and trailing slash",
			inputs:    map[string]any{"operation": "list_org_teams", "owner": "my-org", "token": "secret-tok"},
			isRead:    true,
			wantWhat:  "Would perform GitHub list_org_teams on my-org",
			secretVal: "secret-tok",
		},
		{
			name:     "get_org_team ignores stray repo in DescribeWhatIf",
			inputs:   map[string]any{"operation": "get_org_team", "owner": "my-org", "repo": "ignored", "team_slug": "platform"},
			isRead:   true,
			wantWhat: "Would perform GitHub get_org_team on my-org",
		},
		{
			name:     "list_repo_teams formats owner/repo",
			inputs:   map[string]any{"operation": "list_repo_teams", "owner": "my-org", "repo": "my-repo"},
			isRead:   true,
			wantWhat: "Would perform GitHub list_repo_teams on my-org/my-repo",
		},
		{
			name:     "add_or_update_repo_team formats owner/repo",
			inputs:   map[string]any{"operation": "add_or_update_repo_team", "owner": "my-org", "repo": "my-repo", "team_slug": "platform"},
			isRead:   false,
			wantWhat: "Would perform GitHub add_or_update_repo_team on my-org/my-repo",
		},
		{
			name:     "remove_repo_team formats owner/repo",
			inputs:   map[string]any{"operation": "remove_repo_team", "owner": "my-org", "repo": "my-repo", "team_slug": "platform"},
			isRead:   false,
			wantWhat: "Would perform GitHub remove_repo_team on my-org/my-repo",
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
			assert.False(t, slices.Contains([]rune(whatIf), 0))
			if tc.secretVal != "" {
				assert.NotContains(t, whatIf, tc.secretVal)
			}
		})
	}
}

func BenchmarkTeamsValidation(b *testing.B) {
	p := newProvider()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, _ = p.executeGetOrgTeam(context.Background(), nil, "https://api.github.com", "my-org", map[string]any{})
		_, _ = p.executeAddOrUpdateRepoTeam(context.Background(), nil, "https://api.github.com", "my-org", "my-repo", map[string]any{})
		_, _ = escapeIdentifierSegment("get_org_team", "team_slug", "platform-engineers")
	}
}
