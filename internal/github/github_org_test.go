// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	expectedOrgReadOps = []string{
		"list_org_rulesets",
		"get_org_ruleset",
		"list_org_variables",
		"list_org_secrets",
		"list_org_custom_properties",
	}
	expectedOrgWriteOps = []string{
		"create_org_ruleset",
		"update_org_ruleset",
		"delete_org_ruleset",
		"create_or_update_org_ruleset",
		"create_or_update_org_variable",
		"delete_org_variable",
		"create_or_update_org_custom_property",
		"delete_org_custom_property",
	}
)

func allExpectedOrgOps() []string {
	out := make([]string, 0, len(expectedOrgReadOps)+len(expectedOrgWriteOps))
	out = append(out, expectedOrgReadOps...)
	out = append(out, expectedOrgWriteOps...)
	return out
}

func TestOrgOperations_RegistrationAndScope(t *testing.T) {
	t.Parallel()

	p := newProvider()
	writeSet := make(map[string]bool, len(p.Descriptor().WriteOperations))
	for _, op := range p.Descriptor().WriteOperations {
		writeSet[op] = true
	}

	for _, op := range expectedOrgReadOps {
		assert.True(t, orgScopedOperations[op], "%s must be in orgScopedOperations", op)
		assert.Contains(t, allOperations, op)
		assert.True(t, readOperations[op], "%s must be in readOperations", op)
		assert.False(t, writeSet[op], "%s must not be in WriteOperations", op)
	}

	for _, op := range expectedOrgWriteOps {
		assert.True(t, orgScopedOperations[op], "%s must be in orgScopedOperations", op)
		assert.Contains(t, allOperations, op)
		assert.False(t, readOperations[op], "%s must not be in readOperations", op)
		assert.True(t, writeSet[op], "%s must be in WriteOperations", op)
	}

	t.Run("missing or invalid owner fails without network calls while empty repo succeeds in scope", func(t *testing.T) {
		t.Parallel()

		var networkCalls atomic.Int32
		tp, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			networkCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		})

		for _, op := range allExpectedOrgOps() {
			assert.NoError(t, validateOperationScope(op, "my-org", ""))
			assert.NoError(t, validateOperationScope(op, "my-org", "   "))

			for _, badOwner := range []string{"", "   ", "\t"} {
				_, err := tp.execute(context.Background(), map[string]any{
					"operation": op,
					"owner":     badOwner,
					"api_base":  baseURL,
				})
				require.Error(t, err)
				assert.Contains(t, err.Error(), "'owner' is required for "+op+" operation")
			}

			for _, dotOwner := range []string{".", ".."} {
				_, err := tp.execute(context.Background(), map[string]any{
					"operation":          op,
					"owner":              dotOwner,
					"ruleset_id":         1,
					"ruleset_name":       "org-policy",
					"include_refs":       []any{"refs/heads/main"},
					"variable_name":      "VAR",
					"variable_value":     "val",
					"property_name":      "prop",
					"value_type":         "string",
					"api_base":           baseURL,
					"per_page":           10,
					"target":             "branch",
					"enforcement":        "active",
					"required":           false,
					"values_editable_by": "org_actors",
				})
				require.Error(t, err)
				assert.Contains(t, err.Error(), "dot segments are not allowed")
			}
		}

		assert.Zero(t, networkCalls.Load())
	})
}

func TestOrgOperations_DryRunAndDescribeWhatIf(t *testing.T) {
	t.Parallel()

	var networkCalls atomic.Int32
	p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
		networkCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	t.Cleanup(func() {
		assert.Zero(t, networkCalls.Load())
	})
	plug := NewPlugin()
	dryCtx := sdkprovider.WithDryRun(context.Background(), true)

	const secretToken = "ghp_super_secret_do_not_leak"

	for _, op := range allExpectedOrgOps() {
		t.Run(op, func(t *testing.T) {
			t.Parallel()

			out, err := p.execute(dryCtx, map[string]any{
				"operation": op,
				"owner":     "my-org",
				"api_base":  baseURL,
			})
			require.NoError(t, err)
			data, ok := out.Data.(map[string]any)
			require.True(t, ok)

			if readOperations[op] {
				res, ok := data["result"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, true, res["dry_run"])
				assert.Equal(t, op, res["operation"])
			} else {
				assert.Equal(t, true, data["success"])
				assert.Equal(t, op, data["operation"])
			}

			whatIf, err := plug.DescribeWhatIf(context.Background(), ProviderName, map[string]any{
				"operation": op,
				"owner":     "my-org",
				"repo":      "ignored-repo",
				"token":     secretToken,
			})
			require.NoError(t, err)
			assert.Equal(t, "Would perform GitHub "+op+" on my-org", whatIf)
			assert.NotContains(t, whatIf, "/")
			assert.NotContains(t, whatIf, secretToken)
		})
	}
}

func TestOrgOperations_SchemaAndHostDefaults(t *testing.T) {
	t.Parallel()

	p := newProvider()
	desc := p.Descriptor()
	require.NoError(t, sdkprovider.ValidateDescriptor(desc))
	validator := sdkprovider.NewSchemaValidator()

	for _, prop := range []string{"variable_visibility", "values_editable_by", "required"} {
		require.Contains(t, desc.Schema.Properties, prop)
		assert.Nil(t, desc.Schema.Properties[prop].Default, "property %s must not declare a schema default", prop)
	}

	validCases := []struct {
		name   string
		inputs map[string]any
	}{
		{
			name:   "list_org_rulesets",
			inputs: map[string]any{"operation": "list_org_rulesets", "owner": "my-org", "per_page": 50},
		},
		{
			name:   "get_org_ruleset",
			inputs: map[string]any{"operation": "get_org_ruleset", "owner": "my-org", "ruleset_id": 12},
		},
		{
			name: "create_org_ruleset",
			inputs: map[string]any{
				"operation":    "create_org_ruleset",
				"owner":        "my-org",
				"ruleset_name": "org-protection",
				"target":       "branch",
				"enforcement":  "active",
				"conditions": map[string]any{
					"repository_name": map[string]any{"include": []any{"~ALL"}, "exclude": []any{}},
					"ref_name":        map[string]any{"include": []any{"~DEFAULT_BRANCH"}, "exclude": []any{}},
				},
			},
		},
		{
			name:   "update_org_ruleset",
			inputs: map[string]any{"operation": "update_org_ruleset", "owner": "my-org", "ruleset_id": 12, "enforcement": "evaluate"},
		},
		{
			name:   "delete_org_ruleset",
			inputs: map[string]any{"operation": "delete_org_ruleset", "owner": "my-org", "ruleset_id": 12},
		},
		{
			name: "create_or_update_org_ruleset",
			inputs: map[string]any{
				"operation":    "create_or_update_org_ruleset",
				"owner":        "my-org",
				"ruleset_name": "org-protection",
			},
		},
		{
			name:   "list_org_variables",
			inputs: map[string]any{"operation": "list_org_variables", "owner": "my-org", "per_page": 25},
		},
		{
			name: "create_or_update_org_variable",
			inputs: map[string]any{
				"operation":               "create_or_update_org_variable",
				"owner":                   "my-org",
				"variable_name":           "DEPLOY_ENV",
				"variable_value":          "prod",
				"variable_visibility":     "selected",
				"selected_repository_ids": []any{101, 202},
			},
		},
		{
			name:   "delete_org_variable",
			inputs: map[string]any{"operation": "delete_org_variable", "owner": "my-org", "variable_name": "DEPLOY_ENV"},
		},
		{
			name:   "list_org_secrets",
			inputs: map[string]any{"operation": "list_org_secrets", "owner": "my-org", "per_page": 50},
		},
		{
			name:   "list_org_custom_properties",
			inputs: map[string]any{"operation": "list_org_custom_properties", "owner": "my-org"},
		},
		{
			name: "create_or_update_org_custom_property string",
			inputs: map[string]any{
				"operation":          "create_or_update_org_custom_property",
				"owner":              "my-org",
				"property_name":      "cost_center",
				"value_type":         "string",
				"required":           true,
				"default_value":      "eng-core",
				"description":        "Cost center code",
				"values_editable_by": "org_actors",
			},
		},
		{
			name: "create_or_update_org_custom_property url",
			inputs: map[string]any{
				"operation":     "create_or_update_org_custom_property",
				"owner":         "my-org",
				"property_name": "runbook",
				"value_type":    "url",
				"default_value": "https://example.com/runbook",
			},
		},
		{
			name: "create_or_update_org_custom_property multi_select",
			inputs: map[string]any{
				"operation":          "create_or_update_org_custom_property",
				"owner":              "my-org",
				"property_name":      "regions",
				"value_type":         "multi_select",
				"allowed_values":     []any{"us-east", "eu-west", "ap-south"},
				"default_value":      []any{"us-east", "eu-west"},
				"values_editable_by": "org_and_repo_actors",
			},
		},
		{
			name: "create_or_update_org_custom_property clear default_value with null",
			inputs: map[string]any{
				"operation":     "create_or_update_org_custom_property",
				"owner":         "my-org",
				"property_name": "cost_center",
				"value_type":    "string",
				"default_value": nil,
			},
		},
		{
			name:   "delete_org_custom_property",
			inputs: map[string]any{"operation": "delete_org_custom_property", "owner": "my-org", "property_name": "cost_center"},
		},
	}

	for _, tc := range validCases {
		t.Run("valid_"+tc.name, func(t *testing.T) {
			t.Parallel()
			assert.NoError(t, validator.ValidateInputs(tc.inputs, desc.Schema))
		})
	}

	invalidCases := []struct {
		name   string
		inputs map[string]any
	}{
		{
			name:   "invalid variable_visibility enum",
			inputs: map[string]any{"operation": "create_or_update_org_variable", "owner": "my-org", "variable_visibility": "public"},
		},
		{
			name:   "empty selected_repository_ids",
			inputs: map[string]any{"operation": "create_or_update_org_variable", "owner": "my-org", "selected_repository_ids": []any{}},
		},
		{
			name:   "non-positive selected_repository_ids element",
			inputs: map[string]any{"operation": "create_or_update_org_variable", "owner": "my-org", "selected_repository_ids": []any{0}},
		},
		{
			name:   "invalid value_type enum",
			inputs: map[string]any{"operation": "create_or_update_org_custom_property", "owner": "my-org", "value_type": "integer"},
		},
		{
			name:   "invalid values_editable_by enum",
			inputs: map[string]any{"operation": "create_or_update_org_custom_property", "owner": "my-org", "values_editable_by": "everyone"},
		},
		{
			name:   "default_value wrong type",
			inputs: map[string]any{"operation": "create_or_update_org_custom_property", "owner": "my-org", "default_value": 42},
		},
		{
			name:   "default_value empty string",
			inputs: map[string]any{"operation": "create_or_update_org_custom_property", "owner": "my-org", "default_value": ""},
		},
		{
			name:   "default_value empty array",
			inputs: map[string]any{"operation": "create_or_update_org_custom_property", "owner": "my-org", "default_value": []any{}},
		},
		{
			name:   "empty allowed_values",
			inputs: map[string]any{"operation": "create_or_update_org_custom_property", "owner": "my-org", "allowed_values": []any{}},
		},
		{
			name:   "empty property_name",
			inputs: map[string]any{"operation": "delete_org_custom_property", "owner": "my-org", "property_name": ""},
		},
	}

	for _, tc := range invalidCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Error(t, validator.ValidateInputs(tc.inputs, desc.Schema))
		})
	}

	t.Run("host default resolution omits variable_visibility on PATCH update", func(t *testing.T) {
		t.Parallel()

		var capturedBody map[string]any
		tp, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPatch, r.Method)
			require.NoError(t, json.NewDecoder(r.Body).Decode(&capturedBody))
			w.WriteHeader(http.StatusNoContent)
		})

		resolved := map[string]any{
			"operation":      "create_or_update_org_variable",
			"owner":          "my-org",
			"variable_name":  "DEPLOY_ENV",
			"variable_value": "prod",
			"api_base":       baseURL,
		}
		for propName, propSchema := range desc.Schema.Properties {
			if _, provided := resolved[propName]; !provided && propSchema != nil && propSchema.Default != nil {
				var defaultVal any
				require.NoError(t, json.Unmarshal(propSchema.Default, &defaultVal))
				resolved[propName] = defaultVal
			}
		}
		require.NoError(t, validator.ValidateInputs(resolved, desc.Schema))

		_, err := tp.execute(context.Background(), resolved)
		require.NoError(t, err)
		assert.NotContains(t, capturedBody, "visibility")
		assert.NotContains(t, capturedBody, "selected_repository_ids")
	})
}

// ─── Organization Ruleset Tests ──────────────────────────────────────────────

func TestProvider_Execute_OrgRulesets(t *testing.T) {
	t.Parallel()

	t.Run("list_org_rulesets", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/orgs/my%20org/rulesets", r.URL.EscapedPath())
			assert.Equal(t, "50", r.URL.Query().Get("per_page"))
			assert.Empty(t, r.URL.Query().Get("includes_parents"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]any{
				map[string]any{"id": float64(10), "name": "org-branch-policy", "source_type": "Organization"},
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "list_org_rulesets",
			"owner":     "My Org",
			"per_page":  50,
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		items := out.Data.(map[string]any)["result"].([]any)
		require.Len(t, items, 1)
		assert.Equal(t, "org-branch-policy", items[0].(map[string]any)["name"])
	})

	t.Run("get_org_ruleset", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/orgs/my-org/rulesets/10", r.URL.EscapedPath())
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": float64(10), "name": "org-branch-policy"})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":  "get_org_ruleset",
			"owner":      "my-org",
			"ruleset_id": 10,
			"api_base":   baseURL,
		})
		require.NoError(t, err)
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, float64(10), res["id"])
	})

	t.Run("create_org_ruleset with org conditions, bypass_actors, and rules", func(t *testing.T) {
		t.Parallel()

		var capturedBody map[string]any
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/orgs/my-org/rulesets", r.URL.EscapedPath())
			require.NoError(t, json.NewDecoder(r.Body).Decode(&capturedBody))
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": float64(77), "name": "org-policy"})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":    "create_org_ruleset",
			"owner":        "my-org",
			"ruleset_name": "org-policy",
			"target":       "branch",
			"enforcement":  "active",
			"conditions": map[string]any{
				"repository_name": map[string]any{
					"include":   []any{"service-*"},
					"exclude":   []any{"service-sandbox"},
					"protected": true,
				},
				"repository_property": map[string]any{
					"include": []any{
						map[string]any{"name": "tier", "property_values": []any{"critical"}, "source": "custom"},
					},
					"exclude": []any{},
				},
				"ref_name": map[string]any{
					"include": []any{"~DEFAULT_BRANCH"},
					"exclude": []any{},
				},
			},
			"bypass_actors": []any{
				map[string]any{"actor_id": nil, "actor_type": "OrganizationAdmin", "bypass_mode": "always"},
			},
			"requires_commit_signatures": true,
			"rules": []any{
				map[string]any{"type": "deletion"},
			},
			"api_base": baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, true, out.Data.(map[string]any)["success"])
		cond := capturedBody["conditions"].(map[string]any)
		assert.Contains(t, cond, "repository_name")
		assert.Contains(t, cond, "repository_property")
		assert.Contains(t, cond, "ref_name")
		actors := capturedBody["bypass_actors"].([]any)
		require.Len(t, actors, 1)
		assert.Equal(t, "OrganizationAdmin", actors[0].(map[string]any)["actor_type"])
	})

	t.Run("update_org_ruleset convenience-rule merge", func(t *testing.T) {
		t.Parallel()

		var putBody map[string]any
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/orgs/my-org/rulesets/10", r.URL.EscapedPath())
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id": float64(10),
					"rules": []any{
						map[string]any{"type": "non_fast_forward"},
						map[string]any{"type": "deletion"},
					},
				})
				return
			}
			assert.Equal(t, http.MethodPut, r.Method)
			require.NoError(t, json.NewDecoder(r.Body).Decode(&putBody))
			_ = json.NewEncoder(w).Encode(map[string]any{"id": float64(10)})
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation":                  "update_org_ruleset",
			"owner":                      "my-org",
			"ruleset_id":                 10,
			"requires_commit_signatures": true,
			"api_base":                   baseURL,
		})
		require.NoError(t, err)
		rules := putBody["rules"].([]any)
		require.Len(t, rules, 3)
	})

	t.Run("delete_org_ruleset", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodDelete, r.Method)
			assert.Equal(t, "/orgs/my-org/rulesets/10", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNoContent)
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":  "delete_org_ruleset",
			"owner":      "my-org",
			"ruleset_id": 10,
			"api_base":   baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, true, out.Data.(map[string]any)["success"])
	})

	t.Run("create_or_update_org_ruleset by ruleset_id", func(t *testing.T) {
		t.Parallel()

		var requests []string
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method+" "+r.URL.EscapedPath())
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": float64(5), "enforcement": "evaluate"})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":   "create_or_update_org_ruleset",
			"owner":       "my-org",
			"ruleset_id":  5,
			"enforcement": "evaluate",
			"api_base":    baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"PUT /orgs/my-org/rulesets/5"}, requests)
		assert.Equal(t, float64(5), out.Data.(map[string]any)["result"].(map[string]any)["id"])
	})

	t.Run("create_or_update_org_ruleset matches Organization source_type and skips Enterprise", func(t *testing.T) {
		t.Parallel()

		var requests []string
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method+" "+r.URL.RequestURI())
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode([]any{
					map[string]any{"id": float64(1), "name": "org-policy", "source_type": "Enterprise"},
					map[string]any{"id": float64(2), "name": "org-policy", "source_type": "Organization"},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": float64(2), "name": "org-policy"})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":    "create_or_update_org_ruleset",
			"owner":        "my-org",
			"ruleset_name": "org-policy",
			"enforcement":  "active",
			"api_base":     baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{
			"GET /orgs/my-org/rulesets?per_page=100",
			"PUT /orgs/my-org/rulesets/2",
		}, requests)
		assert.Equal(t, float64(2), out.Data.(map[string]any)["result"].(map[string]any)["id"])
	})

	t.Run("create_or_update_org_ruleset creates via POST when absent", func(t *testing.T) {
		t.Parallel()

		var requests []string
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			requests = append(requests, r.Method+" "+r.URL.EscapedPath())
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode([]any{})
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": float64(88), "name": "org-push-policy"})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":    "create_or_update_org_ruleset",
			"owner":        "my-org",
			"ruleset_name": "org-push-policy",
			"target":       "push",
			"rules": []any{
				map[string]any{"type": "max_file_size", "parameters": map[string]any{"max_file_size": 10}},
			},
			"api_base": baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{
			"GET /orgs/my-org/rulesets",
			"POST /orgs/my-org/rulesets",
		}, requests)
		assert.Equal(t, float64(88), out.Data.(map[string]any)["result"].(map[string]any)["id"])
	})

	t.Run("org ruleset validation and HTTP errors", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Forbidden"})
		})

		for _, op := range []string{"list_org_rulesets", "get_org_ruleset", "update_org_ruleset", "delete_org_ruleset", "create_or_update_org_ruleset"} {
			_, err := p.execute(context.Background(), map[string]any{
				"operation":    op,
				"owner":        "my-org",
				"ruleset_id":   10,
				"ruleset_name": "p",
				"api_base":     baseURL,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), op)
		}

		_, err := p.execute(context.Background(), map[string]any{
			"operation":    "create_org_ruleset",
			"owner":        "my-org",
			"ruleset_name": "p",
			"include_refs": []any{"refs/heads/main"},
			"api_base":     baseURL,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "create_org_ruleset")

		_, err = p.execute(context.Background(), map[string]any{
			"operation": "get_org_ruleset",
			"owner":     "my-org",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ruleset_id")

		_, err = p.execute(context.Background(), map[string]any{
			"operation": "create_or_update_org_ruleset",
			"owner":     "my-org",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ruleset_name")

		for _, idOp := range []string{"get_org_ruleset", "update_org_ruleset", "delete_org_ruleset", "create_or_update_org_ruleset"} {
			_, err = p.execute(context.Background(), map[string]any{
				"operation":  idOp,
				"owner":      "my-org",
				"ruleset_id": 0,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "'ruleset_id' must be an integer >= 1")
		}

		_, err = p.execute(context.Background(), map[string]any{
			"operation": "create_org_ruleset",
			"owner":     "my-org",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ruleset_name")

		_, err = p.execute(context.Background(), map[string]any{
			"operation":    "create_org_ruleset",
			"owner":        "my-org",
			"ruleset_name": "missing-refs",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "include_refs")

		pEmptyList, baseEmptyList := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]any{})
		})
		_, err = pEmptyList.execute(context.Background(), map[string]any{
			"operation":    "create_or_update_org_ruleset",
			"owner":        "my-org",
			"ruleset_name": "missing-refs",
			"api_base":     baseEmptyList,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "include_refs")
	})

	t.Run("concurrent org ruleset convenience updates serialize across case/whitespace variants", func(t *testing.T) {
		t.Parallel()

		var stateMu sync.Mutex
		storedRules := []any{}
		var activeUpdates atomic.Int32
		var overlapDetected atomic.Bool
		firstGetStarted := make(chan struct{})
		releaseFirstGet := make(chan struct{})
		var getCount atomic.Int32

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.True(t, strings.HasPrefix(r.URL.EscapedPath(), "/orgs/my%20org/rulesets"))
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodGet && strings.Contains(r.URL.RawQuery, "per_page=") {
				_ = json.NewEncoder(w).Encode([]any{
					map[string]any{"id": float64(42), "name": "org-protection", "source_type": "Organization"},
				})
				return
			}
			if r.Method == http.MethodGet {
				n := getCount.Add(1)
				if activeUpdates.Add(1) > 1 {
					overlapDetected.Store(true)
				}
				if n == 1 {
					close(firstGetStarted)
					<-releaseFirstGet
				}
				stateMu.Lock()
				rulesCopy := slices.Clone(storedRules)
				stateMu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":    float64(42),
					"rules": rulesCopy,
				})
				return
			}
			assert.Equal(t, http.MethodPut, r.Method)
			var putBody map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&putBody))
			stateMu.Lock()
			if rawRules, ok := putBody["rules"].([]any); ok {
				storedRules = rawRules
			}
			stateMu.Unlock()
			activeUpdates.Add(-1)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": float64(42)})
		})

		errCh := make(chan error, 2)
		go func() {
			_, err := p.execute(context.Background(), map[string]any{
				"operation":                  "update_org_ruleset",
				"owner":                      " My Org ",
				"ruleset_id":                 42,
				"requires_commit_signatures": true,
				"api_base":                   baseURL,
			})
			errCh <- err
		}()

		<-firstGetStarted
		go func() {
			_, err := p.execute(context.Background(), map[string]any{
				"operation":               "create_or_update_org_ruleset",
				"owner":                   "my org",
				"ruleset_name":            "org-protection",
				"required_linear_history": true,
				"api_base":                baseURL,
			})
			errCh <- err
		}()

		// Give the second goroutine a brief moment to contend on the lock before releasing the first GET.
		time.Sleep(10 * time.Millisecond)
		close(releaseFirstGet)

		require.NoError(t, <-errCh)
		require.NoError(t, <-errCh)
		assert.False(t, overlapDetected.Load())

		stateMu.Lock()
		finalRules := slices.Clone(storedRules)
		stateMu.Unlock()
		finalTypes := make([]string, 0, len(finalRules))
		for _, item := range finalRules {
			finalTypes = append(finalTypes, item.(map[string]any)["type"].(string))
		}
		assert.ElementsMatch(t, []string{"required_signatures", "required_linear_history"}, finalTypes)
	})
}

// ─── Organization Actions Variable Tests ─────────────────────────────────────

func TestProvider_Execute_OrgVariables(t *testing.T) {
	t.Parallel()

	t.Run("list_org_variables", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/orgs/my%20org/actions/variables", r.URL.EscapedPath())
			assert.Equal(t, "40", r.URL.Query().Get("per_page"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count": float64(1),
				"variables":   []any{map[string]any{"name": "REGION", "value": "us-east-1", "visibility": "private"}},
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "list_org_variables",
			"owner":     "my org",
			"per_page":  40,
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, float64(1), res["total_count"])
	})

	t.Run("list_org_variables HTTP error", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Forbidden"})
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation": "list_org_variables",
			"owner":     "my-org",
			"api_base":  baseURL,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "list_org_variables")
	})

	t.Run("create_or_update_org_variable PATCH omits visibility when unset", func(t *testing.T) {
		t.Parallel()

		var patchBody map[string]any
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPatch, r.Method)
			assert.Equal(t, "/orgs/my-org/actions/variables/MY%20VAR", r.URL.EscapedPath())
			require.NoError(t, json.NewDecoder(r.Body).Decode(&patchBody))
			w.WriteHeader(http.StatusNoContent)
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":      "create_or_update_org_variable",
			"owner":          "my-org",
			"variable_name":  " MY VAR ",
			"variable_value": "  keep-spaces  ",
			"api_base":       baseURL,
		})
		require.NoError(t, err)
		data := out.Data.(map[string]any)
		assert.Equal(t, true, data["success"])
		assert.Equal(t, map[string]any{"updated": true}, data["result"])
		assert.Equal(t, "MY VAR", patchBody["name"])
		assert.Equal(t, "  keep-spaces  ", patchBody["value"])
		assert.NotContains(t, patchBody, "visibility")
		assert.NotContains(t, patchBody, "selected_repository_ids")
	})

	t.Run("create_or_update_org_variable PATCH with explicit visibility and selected_repository_ids", func(t *testing.T) {
		t.Parallel()

		for _, repoIDsCase := range []struct {
			name string
			ids  any
		}{
			{name: "[]any", ids: []any{float64(11), 22}},
			{name: "[]int", ids: []int{11, 22}},
			{name: "[]int64", ids: []int64{11, 22}},
			{name: "[]float64", ids: []float64{11, 22}},
		} {
			t.Run(repoIDsCase.name, func(t *testing.T) {
				t.Parallel()

				var patchBody map[string]any
				p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, http.MethodPatch, r.Method)
					require.NoError(t, json.NewDecoder(r.Body).Decode(&patchBody))
					w.WriteHeader(http.StatusNoContent)
				})

				_, err := p.execute(context.Background(), map[string]any{
					"operation":               "create_or_update_org_variable",
					"owner":                   "my-org",
					"variable_name":           "DEPLOY_ENV",
					"variable_value":          "prod",
					"variable_visibility":     " SELECTED ",
					"selected_repository_ids": repoIDsCase.ids,
					"api_base":                baseURL,
				})
				require.NoError(t, err)
				assert.Equal(t, "selected", patchBody["visibility"])
				assert.Equal(t, []any{float64(11), float64(22)}, patchBody["selected_repository_ids"])
			})
		}
	})

	t.Run("create_or_update_org_variable 404 fallback to POST with default private and empty 201 body", func(t *testing.T) {
		t.Parallel()

		var postBody map[string]any
		var methods []string
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			methods = append(methods, r.Method+" "+r.URL.EscapedPath())
			if r.Method == http.MethodPatch {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "Not Found"})
				return
			}
			assert.Equal(t, http.MethodPost, r.Method)
			require.NoError(t, json.NewDecoder(r.Body).Decode(&postBody))
			w.WriteHeader(http.StatusCreated)
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":      "create_or_update_org_variable",
			"owner":          "my-org",
			"variable_name":  "DEPLOY_ENV",
			"variable_value": "staging",
			"api_base":       baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, []string{
			"PATCH /orgs/my-org/actions/variables/DEPLOY_ENV",
			"POST /orgs/my-org/actions/variables",
		}, methods)
		assert.Equal(t, "private", postBody["visibility"])
		assert.NotContains(t, postBody, "selected_repository_ids")
		assert.Equal(t, map[string]any{"created": true}, out.Data.(map[string]any)["result"])
	})

	t.Run("create_or_update_org_variable 404 fallback to POST with JSON 201 body and explicit selected", func(t *testing.T) {
		t.Parallel()

		var postBody map[string]any
		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodPatch {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "Not Found"})
				return
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&postBody))
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "DEPLOY_ENV", "visibility": "selected"})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":               "create_or_update_org_variable",
			"owner":                   "my-org",
			"variable_name":           "DEPLOY_ENV",
			"variable_value":          "staging",
			"variable_visibility":     "selected",
			"selected_repository_ids": []any{42},
			"api_base":                baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, "selected", postBody["visibility"])
		assert.Equal(t, []any{float64(42)}, postBody["selected_repository_ids"])
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, "selected", res["visibility"])
	})

	t.Run("create_or_update_org_variable non-404 does not fallback and POST error propagates", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32
		pForbidden, baseForbidden := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Forbidden"})
		})
		_, err := pForbidden.execute(context.Background(), map[string]any{
			"operation":      "create_or_update_org_variable",
			"owner":          "my-org",
			"variable_name":  "VAR",
			"variable_value": "val",
			"api_base":       baseForbidden,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "updating variable")
		assert.Equal(t, int32(1), calls.Load())

		pPostErr, basePostErr := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.Method == http.MethodPatch {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "Not Found"})
				return
			}
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Validation Failed"})
		})
		_, err = pPostErr.execute(context.Background(), map[string]any{
			"operation":      "create_or_update_org_variable",
			"owner":          "my-org",
			"variable_name":  "VAR",
			"variable_value": "val",
			"api_base":       basePostErr,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "creating variable")
	})

	t.Run("create_or_update_org_variable validation rejects bad inputs without network calls", func(t *testing.T) {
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
				name:    "missing variable_name",
				inputs:  map[string]any{"variable_value": "val"},
				wantErr: "'variable_name' is required",
			},
			{
				name:    "non-string variable_name",
				inputs:  map[string]any{"variable_name": 123, "variable_value": "val"},
				wantErr: "'variable_name' must be a string",
			},
			{
				name:    "dot segment variable_name",
				inputs:  map[string]any{"variable_name": "..", "variable_value": "val"},
				wantErr: "dot segments are not allowed",
			},
			{
				name:    "missing variable_value",
				inputs:  map[string]any{"variable_name": "VAR"},
				wantErr: "'variable_value' is required",
			},
			{
				name:    "non-string variable_value",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": 123},
				wantErr: "'variable_value' must be a string",
			},
			{
				name:    "empty variable_value",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": ""},
				wantErr: "'variable_value' is required",
			},
			{
				name:    "non-string variable_visibility",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": 123},
				wantErr: "'variable_visibility' must be a string",
			},
			{
				name:    "invalid variable_visibility",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "public"},
				wantErr: "invalid 'variable_visibility'",
			},
			{
				name:    "selected visibility missing selected_repository_ids",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "selected"},
				wantErr: "'selected_repository_ids' is required",
			},
			{
				name:    "selected_repository_ids without variable_visibility",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "selected_repository_ids": []any{1}},
				wantErr: "requires 'variable_visibility' to be \"selected\"",
			},
			{
				name:    "selected_repository_ids rejected when visibility is all",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "all", "selected_repository_ids": []any{1}},
				wantErr: "cannot be set when 'variable_visibility' is \"all\"",
			},
			{
				name:    "selected_repository_ids rejected when visibility is private",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "private", "selected_repository_ids": []any{1}},
				wantErr: "cannot be set when 'variable_visibility' is \"private\"",
			},
			{
				name:    "empty selected_repository_ids []any",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "selected", "selected_repository_ids": []any{}},
				wantErr: "must be a non-empty array of integers >= 1",
			},
			{
				name:    "empty selected_repository_ids []int",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "selected", "selected_repository_ids": []int{}},
				wantErr: "must be a non-empty array of integers >= 1",
			},
			{
				name:    "empty selected_repository_ids []int64",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "selected", "selected_repository_ids": []int64{}},
				wantErr: "must be a non-empty array of integers >= 1",
			},
			{
				name:    "empty selected_repository_ids []float64",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "selected", "selected_repository_ids": []float64{}},
				wantErr: "must be a non-empty array of integers >= 1",
			},
			{
				name:    "non-positive selected_repository_ids element []any",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "selected", "selected_repository_ids": []any{0}},
				wantErr: "selected_repository_ids[0] must be an integer >= 1",
			},
			{
				name:    "non-positive selected_repository_ids element []int",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "selected", "selected_repository_ids": []int{-1}},
				wantErr: "selected_repository_ids[0] must be an integer >= 1",
			},
			{
				name:    "non-positive selected_repository_ids element []int64",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "selected", "selected_repository_ids": []int64{0}},
				wantErr: "selected_repository_ids[0] must be an integer >= 1",
			},
			{
				name:    "fractional selected_repository_ids element []float64",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "selected", "selected_repository_ids": []float64{1.5}},
				wantErr: "selected_repository_ids[0] must be an integer >= 1",
			},
			{
				name:    "non-array selected_repository_ids",
				inputs:  map[string]any{"variable_name": "VAR", "variable_value": "val", "variable_visibility": "selected", "selected_repository_ids": "123"},
				wantErr: "'selected_repository_ids' must be an array of integers",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				in := map[string]any{
					"operation": "create_or_update_org_variable",
					"owner":     "my-org",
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

	t.Run("delete_org_variable", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodDelete, r.Method)
			assert.Equal(t, "/orgs/my-org/actions/variables/OLD%20VAR", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNoContent)
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":     "delete_org_variable",
			"owner":         "my-org",
			"variable_name": "OLD VAR",
			"api_base":      baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, true, out.Data.(map[string]any)["success"])

		_, err = p.execute(context.Background(), map[string]any{
			"operation": "delete_org_variable",
			"owner":     "my-org",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "'variable_name' is required")
	})

	t.Run("delete_org_variable HTTP error", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Not Found"})
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation":     "delete_org_variable",
			"owner":         "my-org",
			"variable_name": "MISSING",
			"api_base":      baseURL,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "delete_org_variable")
	})
}

// ─── Organization Actions Secrets Metadata Tests ─────────────────────────────

func TestProvider_Execute_ListOrgSecrets(t *testing.T) {
	t.Parallel()

	t.Run("returns metadata only and strips unexpected secret fields", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/orgs/my%20org/actions/secrets", r.URL.EscapedPath())
			assert.Equal(t, "50", r.URL.Query().Get("per_page"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count": float64(1),
				"secrets": []any{
					map[string]any{
						"name":            "DEPLOY_KEY",
						"visibility":      "selected",
						"created_at":      "2026-01-01T00:00:00Z",
						"value":           "should-be-stripped",
						"encrypted_value": "should-also-be-stripped",
					},
				},
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "list_org_secrets",
			"owner":     "my org",
			"per_page":  50,
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		res := out.Data.(map[string]any)["result"].(map[string]any)
		assert.Equal(t, float64(1), res["total_count"])
		secrets := res["secrets"].([]any)
		require.Len(t, secrets, 1)
		secret := secrets[0].(map[string]any)
		assert.Equal(t, "DEPLOY_KEY", secret["name"])
		assert.Equal(t, "selected", secret["visibility"])
		assert.NotContains(t, secret, "value")
		assert.NotContains(t, secret, "encrypted_value")
	})

	t.Run("HTTP error propagates", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Forbidden"})
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation": "list_org_secrets",
			"owner":     "my-org",
			"api_base":  baseURL,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "list_org_secrets")
	})
}

// ─── Organization Custom Properties Tests ────────────────────────────────────

func TestProvider_Execute_OrgCustomProperties(t *testing.T) {
	t.Parallel()

	t.Run("list_org_custom_properties hits unpaginated schema endpoint", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/orgs/my%20org/properties/schema", r.URL.EscapedPath())
			assert.Empty(t, r.URL.RawQuery)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]any{
				map[string]any{"property_name": "tier", "value_type": "single_select"},
			})
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation": "list_org_custom_properties",
			"owner":     "my org",
			"api_base":  baseURL,
		})
		require.NoError(t, err)
		items := out.Data.(map[string]any)["result"].([]any)
		require.Len(t, items, 1)
		assert.Equal(t, "tier", items[0].(map[string]any)["property_name"])
	})

	t.Run("list_org_custom_properties HTTP error", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Forbidden"})
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation": "list_org_custom_properties",
			"owner":     "my-org",
			"api_base":  baseURL,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "list_org_custom_properties")
	})

	t.Run("create_or_update_org_custom_property across all five value_type variants", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name     string
			inputs   map[string]any
			wantBody map[string]any
		}{
			{
				name: "string with description and required",
				inputs: map[string]any{
					"property_name":      "cost center",
					"value_type":         "string",
					"required":           true,
					"default_value":      "eng-core",
					"description":        "Billing code",
					"values_editable_by": "org_actors",
				},
				wantBody: map[string]any{
					"value_type":         "string",
					"required":           true,
					"default_value":      "eng-core",
					"description":        "Billing code",
					"values_editable_by": "org_actors",
				},
			},
			{
				name: "string clearing description and default_value",
				inputs: map[string]any{
					"property_name": "cost_center",
					"value_type":    "string",
					"description":   "",
					"default_value": nil,
				},
				wantBody: map[string]any{
					"value_type":    "string",
					"description":   "",
					"default_value": nil,
				},
			},
			{
				name: "url",
				inputs: map[string]any{
					"property_name": "runbook_url",
					"value_type":    " URL ",
					"default_value": "https://example.com/runbook",
				},
				wantBody: map[string]any{
					"value_type":    "url",
					"default_value": "https://example.com/runbook",
				},
			},
			{
				name: "true_false",
				inputs: map[string]any{
					"property_name": "sox_in_scope",
					"value_type":    "true_false",
					"required":      false,
					"default_value": "false",
				},
				wantBody: map[string]any{
					"value_type":    "true_false",
					"required":      false,
					"default_value": "false",
				},
			},
			{
				name: "single_select",
				inputs: map[string]any{
					"property_name":      "tier",
					"value_type":         "single_select",
					"allowed_values":     []any{"critical", "standard"},
					"default_value":      " standard ",
					"values_editable_by": "ORG_AND_REPO_ACTORS",
				},
				wantBody: map[string]any{
					"value_type":         "single_select",
					"allowed_values":     []any{"critical", "standard"},
					"default_value":      "standard",
					"values_editable_by": "org_and_repo_actors",
				},
			},
			{
				name: "multi_select",
				inputs: map[string]any{
					"property_name":  "regions",
					"value_type":     "multi_select",
					"allowed_values": []any{"us-east", "eu-west", "ap-south"},
					"default_value":  []any{"us-east", "eu-west"},
				},
				wantBody: map[string]any{
					"value_type":     "multi_select",
					"allowed_values": []any{"us-east", "eu-west", "ap-south"},
					"default_value":  []any{"us-east", "eu-west"},
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				var capturedPath string
				var capturedBody map[string]any
				p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, http.MethodPut, r.Method)
					capturedPath = r.URL.EscapedPath()
					require.NoError(t, json.NewDecoder(r.Body).Decode(&capturedBody))
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"property_name": tc.inputs["property_name"]})
				})

				in := map[string]any{
					"operation": "create_or_update_org_custom_property",
					"owner":     "my-org",
					"api_base":  baseURL,
				}
				for k, v := range tc.inputs {
					in[k] = v
				}
				out, err := p.execute(context.Background(), in)
				require.NoError(t, err)
				assert.Equal(t, true, out.Data.(map[string]any)["success"])
				assert.NotContains(t, capturedBody, "property_name")
				assert.Equal(t, tc.wantBody, capturedBody)
				for key := range tc.wantBody {
					assert.Contains(t, capturedBody, key)
				}
				assert.True(t, strings.HasPrefix(capturedPath, "/orgs/my-org/properties/schema/"))
				if tc.inputs["property_name"] == "cost center" {
					assert.Equal(t, "/orgs/my-org/properties/schema/cost%20center", capturedPath)
				}
			})
		}
	})

	t.Run("create_or_update_org_custom_property validation errors fail without network calls", func(t *testing.T) {
		t.Parallel()

		var calls atomic.Int32
		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		})

		tooManyAllowed := make([]any, maxOrgCustomPropertyAllowedValues+1)
		for i := range tooManyAllowed {
			tooManyAllowed[i] = "val"
		}

		cases := []struct {
			name    string
			inputs  map[string]any
			wantErr string
		}{
			{
				name:    "missing property_name",
				inputs:  map[string]any{"value_type": "string"},
				wantErr: "'property_name' is required",
			},
			{
				name:    "dot segment property_name",
				inputs:  map[string]any{"property_name": ".", "value_type": "string"},
				wantErr: "dot segments are not allowed",
			},
			{
				name:    "missing value_type",
				inputs:  map[string]any{"property_name": "p"},
				wantErr: "'value_type' is required",
			},
			{
				name:    "non-string value_type",
				inputs:  map[string]any{"property_name": "p", "value_type": 1},
				wantErr: "'value_type' must be a string",
			},
			{
				name:    "empty value_type",
				inputs:  map[string]any{"property_name": "p", "value_type": "   "},
				wantErr: "'value_type' is required",
			},
			{
				name:    "invalid value_type",
				inputs:  map[string]any{"property_name": "p", "value_type": "number"},
				wantErr: "invalid 'value_type'",
			},
			{
				name:    "non-bool required",
				inputs:  map[string]any{"property_name": "p", "value_type": "string", "required": "yes"},
				wantErr: "'required' must be a boolean",
			},
			{
				name:    "non-string description",
				inputs:  map[string]any{"property_name": "p", "value_type": "string", "description": 1},
				wantErr: "'description' must be a string",
			},
			{
				name:    "single_select missing allowed_values",
				inputs:  map[string]any{"property_name": "p", "value_type": "single_select"},
				wantErr: "'allowed_values' is required",
			},
			{
				name:    "multi_select missing allowed_values",
				inputs:  map[string]any{"property_name": "p", "value_type": "multi_select"},
				wantErr: "'allowed_values' is required",
			},
			{
				name:    "empty allowed_values",
				inputs:  map[string]any{"property_name": "p", "value_type": "single_select", "allowed_values": []any{}},
				wantErr: "'allowed_values' must be a non-empty array of strings",
			},
			{
				name:    "too many allowed_values",
				inputs:  map[string]any{"property_name": "p", "value_type": "single_select", "allowed_values": tooManyAllowed},
				wantErr: "must have at most 200 items",
			},
			{
				name:    "allowed_values rejected on string",
				inputs:  map[string]any{"property_name": "p", "value_type": "string", "allowed_values": []any{"a"}},
				wantErr: "'allowed_values' is only allowed when 'value_type' is single_select or multi_select",
			},
			{
				name:    "multi_select default_value must be string slice",
				inputs:  map[string]any{"property_name": "p", "value_type": "multi_select", "allowed_values": []any{"a"}, "default_value": "a"},
				wantErr: "'default_value' must be an array of strings",
			},
			{
				name:    "multi_select default_value cannot be empty slice",
				inputs:  map[string]any{"property_name": "p", "value_type": "multi_select", "allowed_values": []any{"a"}, "default_value": []any{}},
				wantErr: "'default_value' must be a non-empty array of strings",
			},
			{
				name:    "multi_select default_value not in allowed_values",
				inputs:  map[string]any{"property_name": "p", "value_type": "multi_select", "allowed_values": []any{"a"}, "default_value": []any{"b"}},
				wantErr: "must be one of 'allowed_values'",
			},
			{
				name:    "string default_value rejects slice",
				inputs:  map[string]any{"property_name": "p", "value_type": "string", "default_value": []any{"a"}},
				wantErr: "'default_value' must be a string",
			},
			{
				name:    "string default_value cannot be blank",
				inputs:  map[string]any{"property_name": "p", "value_type": "string", "default_value": "   "},
				wantErr: "'default_value' must be a non-empty string",
			},
			{
				name:    "true_false default_value must be true or false",
				inputs:  map[string]any{"property_name": "p", "value_type": "true_false", "default_value": "yes"},
				wantErr: "must be \"true\" or \"false\"",
			},
			{
				name:    "single_select default_value must be in allowed_values",
				inputs:  map[string]any{"property_name": "p", "value_type": "single_select", "allowed_values": []any{"a"}, "default_value": "b"},
				wantErr: "must be one of 'allowed_values'",
			},
			{
				name:    "non-string values_editable_by",
				inputs:  map[string]any{"property_name": "p", "value_type": "string", "values_editable_by": 1},
				wantErr: "'values_editable_by' must be a string",
			},
			{
				name:    "invalid values_editable_by",
				inputs:  map[string]any{"property_name": "p", "value_type": "string", "values_editable_by": "admins"},
				wantErr: "invalid 'values_editable_by'",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				in := map[string]any{
					"operation": "create_or_update_org_custom_property",
					"owner":     "my-org",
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

	t.Run("create_or_update_org_custom_property HTTP error", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Invalid schema"})
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation":     "create_or_update_org_custom_property",
			"owner":         "my-org",
			"property_name": "tier",
			"value_type":    "string",
			"api_base":      baseURL,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "create_or_update_org_custom_property")
	})

	t.Run("delete_org_custom_property", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodDelete, r.Method)
			assert.Equal(t, "/orgs/my-org/properties/schema/tier%20name", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNoContent)
		})

		out, err := p.execute(context.Background(), map[string]any{
			"operation":     "delete_org_custom_property",
			"owner":         "my-org",
			"property_name": "tier name",
			"api_base":      baseURL,
		})
		require.NoError(t, err)
		assert.Equal(t, true, out.Data.(map[string]any)["success"])

		_, err = p.execute(context.Background(), map[string]any{
			"operation": "delete_org_custom_property",
			"owner":     "my-org",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "'property_name' is required")
	})

	t.Run("delete_org_custom_property HTTP error", func(t *testing.T) {
		t.Parallel()

		p, baseURL := testProvider(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "Not Found"})
		})

		_, err := p.execute(context.Background(), map[string]any{
			"operation":     "delete_org_custom_property",
			"owner":         "my-org",
			"property_name": "missing",
			"api_base":      baseURL,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "delete_org_custom_property")
	})
}

func TestDoRESTRequestWithHeaders_EmptyBodyHandling(t *testing.T) {
	t.Parallel()

	p, baseURL := testProvider(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusCreated)
	})

	res, _, err := p.doRESTRequestWithHeaders(context.Background(), p.getClient(), http.MethodPost, baseURL+"/orgs/my-org/actions/variables", map[string]any{"name": "X"})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{}, res)

	_, _, err = p.doRESTRequestWithHeaders(context.Background(), p.getClient(), http.MethodGet, baseURL+"/orgs/my-org/actions/variables", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parsing REST response JSON")
}
