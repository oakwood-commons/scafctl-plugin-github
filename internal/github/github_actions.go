// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/oakwood-commons/httpc"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
)

var (
	validOrgEnabledRepositories  = []string{"all", "none", "selected"}
	validAllowedActions          = []string{"all", "local_only", "selected"}
	validWorkflowPermissionsRole = []string{"read", "write"}
)

// ─── Dispatch Workflow ───────────────────────────────────────────────────────

func (p *Provider) executeDispatchWorkflow(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	workflowID := getStringInput(inputs, "workflow_id")
	if workflowID == "" {
		return nil, requiredInputError("dispatch_workflow", "workflow_id", inputs, "workflow filename (e.g. ci.yml) or numeric ID")
	}

	ref := getStringInput(inputs, "ref")
	if ref == "" {
		return nil, requiredInputError("dispatch_workflow", "ref", inputs, "branch or tag to run the workflow on")
	}

	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("dispatch_workflow", owner, repo)
	if err != nil {
		return nil, err
	}
	escapedWorkflowID, err := escapeWorkflowSegment("dispatch_workflow", workflowID)
	if err != nil {
		return nil, err
	}

	reqBody := map[string]any{
		"ref": ref,
	}
	if workflowInputs := getMapInput(inputs, "workflow_inputs"); len(workflowInputs) > 0 {
		reqBody["inputs"] = workflowInputs
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/actions/workflows/%s/dispatches", apiBase, escapedOwner, escapedRepo, escapedWorkflowID)
	_, err = p.doRESTRequest(ctx, client, http.MethodPost, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("dispatching workflow: %w", err)
	}
	// dispatch_workflow returns 204 No Content on success.
	return actionOutput("dispatch_workflow", map[string]any{"dispatched": true}), nil
}

// ─── List Workflow Runs ──────────────────────────────────────────────────────

func (p *Provider) executeListWorkflowRuns(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("list_workflow_runs", owner, repo)
	if err != nil {
		return nil, err
	}
	perPage, err := getValidatedPerPage("list_workflow_runs", inputs)
	if err != nil {
		return nil, err
	}
	restURL := fmt.Sprintf("%s/repos/%s/%s/actions/runs?per_page=%d", apiBase, escapedOwner, escapedRepo, perPage)

	if status := getStringInput(inputs, "workflow_status"); status != "" {
		restURL += "&status=" + url.QueryEscape(status)
	}
	if branch := getStringInput(inputs, "branch"); branch != "" {
		restURL += "&branch=" + url.QueryEscape(branch)
	}

	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing workflow runs: %w", err)
	}
	return readOutput(result), nil
}

// ─── Cancel Workflow Run ─────────────────────────────────────────────────────

func (p *Provider) executeCancelWorkflowRun(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	runID, ok := getIntInput(inputs, "run_id")
	if !ok || runID == 0 {
		return nil, requiredInputError("cancel_workflow_run", "run_id", inputs, "")
	}
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("cancel_workflow_run", owner, repo)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/actions/runs/%d/cancel", apiBase, escapedOwner, escapedRepo, runID)
	_, err = p.doRESTRequest(ctx, client, http.MethodPost, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("cancelling workflow run: %w", err)
	}
	return actionOutput("cancel_workflow_run", map[string]any{"cancelled": true}), nil
}

// ─── Rerun Workflow ──────────────────────────────────────────────────────────

func (p *Provider) executeRerunWorkflow(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	runID, ok := getIntInput(inputs, "run_id")
	if !ok || runID == 0 {
		return nil, requiredInputError("rerun_workflow", "run_id", inputs, "")
	}
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("rerun_workflow", owner, repo)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/actions/runs/%d/rerun", apiBase, escapedOwner, escapedRepo, runID)
	_, err = p.doRESTRequest(ctx, client, http.MethodPost, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("rerunning workflow: %w", err)
	}
	return actionOutput("rerun_workflow", map[string]any{"rerun": true}), nil
}

// ─── List Repository Variables ───────────────────────────────────────────────

func (p *Provider) executeListRepoVariables(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("list_repo_variables", owner, repo)
	if err != nil {
		return nil, err
	}
	perPage, err := getValidatedPerPage("list_repo_variables", inputs)
	if err != nil {
		return nil, err
	}
	restURL := fmt.Sprintf("%s/repos/%s/%s/actions/variables?per_page=%d", apiBase, escapedOwner, escapedRepo, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing repo variables: %w", err)
	}
	return readOutput(result), nil
}

// ─── Create or Update Repository Variable ────────────────────────────────────

func (p *Provider) executeCreateOrUpdateVariable(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	varName, err := extractRequiredStringExact(inputs, "create_or_update_variable", "variable_name", "")
	if err != nil {
		return nil, err
	}
	varValue := getStringInput(inputs, "variable_value")
	if varValue == "" {
		return nil, requiredInputError("create_or_update_variable", "variable_value", inputs, "")
	}

	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("create_or_update_variable", owner, repo)
	if err != nil {
		return nil, err
	}
	escapedVar, err := escapeIdentifierSegment("create_or_update_variable", "variable_name", varName)
	if err != nil {
		return nil, err
	}

	reqBody := map[string]any{
		"name":  varName,
		"value": varValue,
	}

	// Try to update first (PATCH). If the variable doesn't exist (404), create it (POST).
	updateURL := fmt.Sprintf("%s/repos/%s/%s/actions/variables/%s", apiBase, escapedOwner, escapedRepo, escapedVar)
	_, err = p.doRESTRequest(ctx, client, http.MethodPatch, updateURL, reqBody)
	if err != nil {
		var re *restError
		if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound {
			return nil, fmt.Errorf("updating variable: %w", err)
		}
		// Variable not found -- create it.
		createURL := fmt.Sprintf("%s/repos/%s/%s/actions/variables", apiBase, escapedOwner, escapedRepo)
		result, createErr := p.doRESTRequest(ctx, client, http.MethodPost, createURL, reqBody)
		if createErr != nil {
			return nil, fmt.Errorf("creating variable: %w", createErr)
		}
		return actionOutput("create_or_update_variable", result), nil
	}
	return actionOutput("create_or_update_variable", map[string]any{"updated": true}), nil
}

// ─── Delete Repository Variable ──────────────────────────────────────────────

func (p *Provider) executeDeleteVariable(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	varName := getStringInput(inputs, "variable_name")
	if varName == "" {
		return nil, requiredInputError("delete_variable", "variable_name", inputs, "")
	}
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("delete_variable", owner, repo)
	if err != nil {
		return nil, err
	}
	escapedVar, err := escapeIdentifierSegment("delete_variable", "variable_name", varName)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/actions/variables/%s", apiBase, escapedOwner, escapedRepo, escapedVar)
	result, err := p.doRESTRequest(ctx, client, http.MethodDelete, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("deleting variable: %w", err)
	}
	return actionOutput("delete_variable", result), nil
}

// ─── Repository & Organization Actions Permissions ───────────────────────────

func (p *Provider) executeGetRepoActionsPermissions(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) (*sdkprovider.Output, error) {
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("get_repo_actions_permissions", owner, repo)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/actions/permissions", apiBase, escapedOwner, escapedRepo)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("getting repository Actions permissions: %w", err)
	}
	return readOutput(result), nil
}

func (p *Provider) executeSetRepoActionsPermissions(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	enabled, hasEnabled, err := extractOptionalBool(inputs, "set_repo_actions_permissions", "actions_enabled")
	if err != nil {
		return nil, err
	}
	if !hasEnabled {
		return nil, requiredInputError("set_repo_actions_permissions", "actions_enabled", inputs, "")
	}

	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("set_repo_actions_permissions", owner, repo)
	if err != nil {
		return nil, err
	}

	permURL := fmt.Sprintf("%s/repos/%s/%s/actions/permissions", apiBase, escapedOwner, escapedRepo)
	reqBody := map[string]any{
		"enabled": enabled,
	}
	return p.applyActionsPermissions(ctx, client, "set_repo_actions_permissions", permURL, reqBody, inputs)
}

func (p *Provider) executeGetOrgActionsPermissions(ctx context.Context, client *httpc.Client, apiBase, owner string) (*sdkprovider.Output, error) {
	escapedOrg, err := escapeIdentifierSegment("get_org_actions_permissions", "owner", owner)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/orgs/%s/actions/permissions", apiBase, escapedOrg)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("getting organization Actions permissions: %w", err)
	}
	return readOutput(result), nil
}

func (p *Provider) executeSetOrgActionsPermissions(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "set_org_actions_permissions"

	enabledRepos, hasEnabledRepos, err := extractOptionalEnumString(inputs, op, "enabled_repositories", validOrgEnabledRepositories)
	if err != nil {
		return nil, err
	}
	actionsEnabled, hasActionsEnabled, err := extractOptionalBool(inputs, op, "actions_enabled")
	if err != nil {
		return nil, err
	}

	var effectiveEnabledRepos string
	switch {
	case hasEnabledRepos && hasActionsEnabled:
		mapped := "none"
		if actionsEnabled {
			mapped = "all"
		}
		if enabledRepos != mapped {
			return nil, fmt.Errorf("%s: conflicting inputs: actions_enabled=%t maps to enabled_repositories=%q, got enabled_repositories=%q", op, actionsEnabled, mapped, enabledRepos)
		}
		effectiveEnabledRepos = enabledRepos
	case hasEnabledRepos:
		effectiveEnabledRepos = enabledRepos
	case hasActionsEnabled:
		if actionsEnabled {
			effectiveEnabledRepos = "all"
		} else {
			effectiveEnabledRepos = "none"
		}
	default:
		return nil, requiredInputError(op, "enabled_repositories", inputs, "or set 'actions_enabled' (true maps to 'all', false maps to 'none')")
	}

	escapedOrg, err := escapeIdentifierSegment(op, "owner", owner)
	if err != nil {
		return nil, err
	}

	permURL := fmt.Sprintf("%s/orgs/%s/actions/permissions", apiBase, escapedOrg)
	reqBody := map[string]any{
		"enabled_repositories": effectiveEnabledRepos,
	}
	return p.applyActionsPermissions(ctx, client, op, permURL, reqBody, inputs)
}

func (p *Provider) applyActionsPermissions(ctx context.Context, client *httpc.Client, operation, permURL string, reqBody, inputs map[string]any) (*sdkprovider.Output, error) {
	allowedActions, hasAllowedActions, err := extractOptionalEnumString(inputs, operation, "allowed_actions", validAllowedActions)
	if err != nil {
		return nil, err
	}
	if hasAllowedActions {
		reqBody["allowed_actions"] = allowedActions
	}

	shaPinning, hasSHAPinning, err := extractOptionalBool(inputs, operation, "sha_pinning_required")
	if err != nil {
		return nil, err
	}
	if hasSHAPinning {
		reqBody["sha_pinning_required"] = shaPinning
	}

	ghOwned, hasGHOwned, err := extractOptionalBool(inputs, operation, "github_owned_allowed")
	if err != nil {
		return nil, err
	}
	verified, hasVerified, err := extractOptionalBool(inputs, operation, "verified_allowed")
	if err != nil {
		return nil, err
	}
	patterns, hasPatterns, err := extractOptionalStringSliceAllowEmpty(inputs, operation, "patterns_allowed")
	if err != nil {
		return nil, err
	}

	hasSelectedInputs := hasGHOwned || hasVerified || hasPatterns
	if hasSelectedInputs && allowedActions != "selected" {
		return nil, fmt.Errorf("%s: 'github_owned_allowed', 'verified_allowed', and 'patterns_allowed' are only valid when allowed_actions is \"selected\"", operation)
	}

	if _, err := p.doRESTRequest(ctx, client, http.MethodPut, permURL, reqBody); err != nil {
		return nil, fmt.Errorf("setting Actions permissions: %w", err)
	}

	out := map[string]any{
		"updated": true,
	}
	if hasSelectedInputs {
		selectedBody := map[string]any{}
		if hasGHOwned {
			selectedBody["github_owned_allowed"] = ghOwned
		}
		if hasVerified {
			selectedBody["verified_allowed"] = verified
		}
		if hasPatterns {
			selectedBody["patterns_allowed"] = patterns
		}
		selectedURL := permURL + "/selected-actions"
		if _, err := p.doRESTRequest(ctx, client, http.MethodPut, selectedURL, selectedBody); err != nil {
			return nil, fmt.Errorf("%s: actions/permissions was updated before actions/permissions/selected-actions failed: %w", operation, err)
		}
		out["selected_actions_updated"] = true
	}

	return actionOutput(operation, out), nil
}

// ─── Repository & Organization Default Workflow Permissions ──────────────────

func (p *Provider) executeGetRepoWorkflowPermissions(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) (*sdkprovider.Output, error) {
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("get_repo_workflow_permissions", owner, repo)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/actions/permissions/workflow", apiBase, escapedOwner, escapedRepo)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("getting repository workflow permissions: %w", err)
	}
	return readOutput(result), nil
}

func (p *Provider) executeSetRepoWorkflowPermissions(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "set_repo_workflow_permissions"

	reqBody, err := buildWorkflowPermissionsBody(op, inputs)
	if err != nil {
		return nil, err
	}
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo(op, owner, repo)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/actions/permissions/workflow", apiBase, escapedOwner, escapedRepo)
	if _, err := p.doRESTRequest(ctx, client, http.MethodPut, restURL, reqBody); err != nil {
		return nil, fmt.Errorf("setting repository workflow permissions: %w", err)
	}
	return actionOutput(op, map[string]any{"updated": true}), nil
}

func (p *Provider) executeGetOrgWorkflowPermissions(ctx context.Context, client *httpc.Client, apiBase, owner string) (*sdkprovider.Output, error) {
	escapedOrg, err := escapeIdentifierSegment("get_org_workflow_permissions", "owner", owner)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/orgs/%s/actions/permissions/workflow", apiBase, escapedOrg)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("getting organization workflow permissions: %w", err)
	}
	return readOutput(result), nil
}

func (p *Provider) executeSetOrgWorkflowPermissions(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "set_org_workflow_permissions"

	reqBody, err := buildWorkflowPermissionsBody(op, inputs)
	if err != nil {
		return nil, err
	}
	escapedOrg, err := escapeIdentifierSegment(op, "owner", owner)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/orgs/%s/actions/permissions/workflow", apiBase, escapedOrg)
	if _, err := p.doRESTRequest(ctx, client, http.MethodPut, restURL, reqBody); err != nil {
		return nil, fmt.Errorf("setting organization workflow permissions: %w", err)
	}
	return actionOutput(op, map[string]any{"updated": true}), nil
}

func buildWorkflowPermissionsBody(operation string, inputs map[string]any) (map[string]any, error) {
	reqBody := map[string]any{}

	defaultPerms, hasDefaultPerms, err := extractOptionalEnumString(inputs, operation, "default_workflow_permissions", validWorkflowPermissionsRole)
	if err != nil {
		return nil, err
	}
	if hasDefaultPerms {
		reqBody["default_workflow_permissions"] = defaultPerms
	}

	canApprove, hasCanApprove, err := extractOptionalBool(inputs, operation, "can_approve_pull_request_reviews")
	if err != nil {
		return nil, err
	}
	if hasCanApprove {
		reqBody["can_approve_pull_request_reviews"] = canApprove
	}

	if len(reqBody) == 0 {
		return nil, fmt.Errorf("%s: at least one of 'default_workflow_permissions' or 'can_approve_pull_request_reviews' is required", operation)
	}
	return reqBody, nil
}

// ─── List Environments ───────────────────────────────────────────────────────

func (p *Provider) executeListEnvironments(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("list_environments", owner, repo)
	if err != nil {
		return nil, err
	}
	perPage, err := getValidatedPerPage("list_environments", inputs)
	if err != nil {
		return nil, err
	}
	restURL := fmt.Sprintf("%s/repos/%s/%s/environments?per_page=%d", apiBase, escapedOwner, escapedRepo, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing environments: %w", err)
	}
	return readOutput(result), nil
}

// ─── Create or Update Environment ────────────────────────────────────────────

const (
	maxEnvironmentReviewers = 6
	// maxEnvironmentWaitTimer is GitHub's upper bound for deployment environment wait_timer (30 days in minutes).
	maxEnvironmentWaitTimer = 43200
)

func (p *Provider) executeCreateOrUpdateEnvironment(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "create_or_update_environment"

	envName, err := extractRequiredStringExact(inputs, op, "environment_name", "")
	if err != nil {
		return nil, err
	}
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo(op, owner, repo)
	if err != nil {
		return nil, err
	}
	escapedEnv, err := escapeEnvironmentSegment(op, envName)
	if err != nil {
		return nil, err
	}

	reqBody := map[string]any{}
	if rawReviewers, hasReviewers := inputs["reviewers"]; hasReviewers && rawReviewers != nil {
		switch typed := rawReviewers.(type) {
		case []any:
			if len(typed) > maxEnvironmentReviewers {
				return nil, fmt.Errorf("%s: at most %d reviewers are supported, got %d", op, maxEnvironmentReviewers, len(typed))
			}
			for i, item := range typed {
				m, isMap := item.(map[string]any)
				if !isMap || m == nil {
					return nil, fmt.Errorf("%s: reviewers[%d] must be a non-null object, got %T", op, i, item)
				}
			}
			if len(typed) > 0 {
				reqBody["reviewers"] = typed
			}
		case []map[string]any:
			if len(typed) > maxEnvironmentReviewers {
				return nil, fmt.Errorf("%s: at most %d reviewers are supported, got %d", op, maxEnvironmentReviewers, len(typed))
			}
			for i, m := range typed {
				if m == nil {
					return nil, fmt.Errorf("%s: reviewers[%d] must be a non-null object", op, i)
				}
			}
			if len(typed) > 0 {
				reqBody["reviewers"] = typed
			}
		default:
			return nil, fmt.Errorf("%s: 'reviewers' must be an array of objects, got %T", op, rawReviewers)
		}
	}
	if rawWaitTimer, hasWaitTimer := inputs["wait_timer"]; hasWaitTimer && rawWaitTimer != nil {
		waitTimer, ok := getIntInput(inputs, "wait_timer")
		if !ok || waitTimer < 0 || waitTimer > maxEnvironmentWaitTimer {
			return nil, fmt.Errorf("%s: 'wait_timer' must be an integer between 0 and %d", op, maxEnvironmentWaitTimer)
		}
		reqBody["wait_timer"] = waitTimer
	}

	preventSelfReview, hasPreventSelfReview, err := extractOptionalBool(inputs, op, "prevent_self_review")
	if err != nil {
		return nil, err
	}
	if hasPreventSelfReview {
		reqBody["prevent_self_review"] = preventSelfReview
	}

	if rawPolicy, hasPolicy := inputs["deployment_branch_policy"]; hasPolicy {
		if rawPolicy == nil {
			reqBody["deployment_branch_policy"] = nil
		} else {
			policyMap, isMap := rawPolicy.(map[string]any)
			if !isMap {
				return nil, fmt.Errorf("%s: 'deployment_branch_policy' must be an object or null, got %T", op, rawPolicy)
			}
			if policyMap == nil {
				reqBody["deployment_branch_policy"] = nil
			} else {
				for k := range policyMap {
					if k != "protected_branches" && k != "custom_branch_policies" {
						return nil, fmt.Errorf("%s: unknown field %q in 'deployment_branch_policy'", op, k)
					}
				}
				protectedBranches, hasProtected, err := extractOptionalBool(policyMap, op, "protected_branches")
				if err != nil {
					return nil, fmt.Errorf("%s: 'deployment_branch_policy.%s': %w", op, "protected_branches", err)
				}
				if !hasProtected {
					return nil, fmt.Errorf("%s: 'deployment_branch_policy.protected_branches' is required", op)
				}
				customPolicies, hasCustom, err := extractOptionalBool(policyMap, op, "custom_branch_policies")
				if err != nil {
					return nil, fmt.Errorf("%s: 'deployment_branch_policy.%s': %w", op, "custom_branch_policies", err)
				}
				if !hasCustom {
					return nil, fmt.Errorf("%s: 'deployment_branch_policy.custom_branch_policies' is required", op)
				}
				if protectedBranches == customPolicies {
					return nil, fmt.Errorf("%s: 'deployment_branch_policy.protected_branches' and 'deployment_branch_policy.custom_branch_policies' cannot both be %t", op, protectedBranches)
				}
				reqBody["deployment_branch_policy"] = map[string]any{
					"protected_branches":     protectedBranches,
					"custom_branch_policies": customPolicies,
				}
			}
		}
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/environments/%s", apiBase, escapedOwner, escapedRepo, escapedEnv)
	result, err := p.doRESTRequest(ctx, client, http.MethodPut, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("creating/updating environment: %w", err)
	}
	return actionOutput(op, result), nil
}

// ─── Delete Environment ──────────────────────────────────────────────────────

func (p *Provider) executeDeleteEnvironment(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	envName, err := extractRequiredStringExact(inputs, "delete_environment", "environment_name", "")
	if err != nil {
		return nil, err
	}
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("delete_environment", owner, repo)
	if err != nil {
		return nil, err
	}
	escapedEnv, err := escapeEnvironmentSegment("delete_environment", envName)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/environments/%s", apiBase, escapedOwner, escapedRepo, escapedEnv)
	result, err := p.doRESTRequest(ctx, client, http.MethodDelete, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("deleting environment: %w", err)
	}
	return actionOutput("delete_environment", result), nil
}

// ─── Environment Variables ───────────────────────────────────────────────────

func (p *Provider) executeListEnvironmentVariables(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "list_environment_variables"

	envName, err := extractRequiredStringExact(inputs, op, "environment_name", "")
	if err != nil {
		return nil, err
	}
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo(op, owner, repo)
	if err != nil {
		return nil, err
	}
	escapedEnv, err := escapeEnvironmentSegment(op, envName)
	if err != nil {
		return nil, err
	}
	perPage, err := getValidatedPerPage(op, inputs)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/environments/%s/variables?per_page=%d", apiBase, escapedOwner, escapedRepo, escapedEnv, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing environment variables: %w", err)
	}
	return readOutput(result), nil
}

func (p *Provider) executeCreateOrUpdateEnvironmentVariable(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "create_or_update_environment_variable"

	envName, err := extractRequiredStringExact(inputs, op, "environment_name", "")
	if err != nil {
		return nil, err
	}
	varName, err := extractRequiredStringExact(inputs, op, "variable_name", "")
	if err != nil {
		return nil, err
	}
	rawVal, hasVal := inputs["variable_value"]
	if !hasVal || rawVal == nil {
		return nil, requiredInputError(op, "variable_value", inputs, "")
	}
	varValue, ok := rawVal.(string)
	if !ok {
		return nil, fmt.Errorf("%s: 'variable_value' must be a string, got %T", op, rawVal)
	}
	if varValue == "" {
		return nil, requiredInputError(op, "variable_value", inputs, "")
	}

	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo(op, owner, repo)
	if err != nil {
		return nil, err
	}
	escapedEnv, err := escapeEnvironmentSegment(op, envName)
	if err != nil {
		return nil, err
	}
	escapedVar, err := escapeIdentifierSegment(op, "variable_name", varName)
	if err != nil {
		return nil, err
	}

	reqBody := map[string]any{
		"name":  varName,
		"value": varValue,
	}

	updateURL := fmt.Sprintf("%s/repos/%s/%s/environments/%s/variables/%s", apiBase, escapedOwner, escapedRepo, escapedEnv, escapedVar)
	_, err = p.doRESTRequest(ctx, client, http.MethodPatch, updateURL, reqBody)
	if err != nil {
		var re *restError
		if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound {
			return nil, fmt.Errorf("updating environment variable: %w", err)
		}
		createURL := fmt.Sprintf("%s/repos/%s/%s/environments/%s/variables", apiBase, escapedOwner, escapedRepo, escapedEnv)
		result, createErr := p.doRESTRequest(ctx, client, http.MethodPost, createURL, reqBody)
		if createErr != nil {
			return nil, fmt.Errorf("creating environment variable: %w", createErr)
		}
		return actionOutput(op, result), nil
	}
	return actionOutput(op, map[string]any{"updated": true}), nil
}

func (p *Provider) executeDeleteEnvironmentVariable(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "delete_environment_variable"

	envName, err := extractRequiredStringExact(inputs, op, "environment_name", "")
	if err != nil {
		return nil, err
	}
	varName, err := extractRequiredStringExact(inputs, op, "variable_name", "")
	if err != nil {
		return nil, err
	}
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo(op, owner, repo)
	if err != nil {
		return nil, err
	}
	escapedEnv, err := escapeEnvironmentSegment(op, envName)
	if err != nil {
		return nil, err
	}
	escapedVar, err := escapeIdentifierSegment(op, "variable_name", varName)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/environments/%s/variables/%s", apiBase, escapedOwner, escapedRepo, escapedEnv, escapedVar)
	result, err := p.doRESTRequest(ctx, client, http.MethodDelete, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("deleting environment variable: %w", err)
	}
	return actionOutput(op, result), nil
}

// ─── Secret Metadata Listing (Read-Only) ─────────────────────────────────────

func (p *Provider) executeListRepoSecrets(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "list_repo_secrets"

	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo(op, owner, repo)
	if err != nil {
		return nil, err
	}
	perPage, err := getValidatedPerPage(op, inputs)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/actions/secrets?per_page=%d", apiBase, escapedOwner, escapedRepo, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing repository secrets: %w", err)
	}
	return readOutput(result), nil
}

func (p *Provider) executeListEnvironmentSecrets(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "list_environment_secrets"

	envName, err := extractRequiredStringExact(inputs, op, "environment_name", "")
	if err != nil {
		return nil, err
	}
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo(op, owner, repo)
	if err != nil {
		return nil, err
	}
	escapedEnv, err := escapeEnvironmentSegment(op, envName)
	if err != nil {
		return nil, err
	}
	perPage, err := getValidatedPerPage(op, inputs)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/environments/%s/secrets?per_page=%d", apiBase, escapedOwner, escapedRepo, escapedEnv, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing environment secrets: %w", err)
	}
	return readOutput(result), nil
}

// ─── Actions Input Helpers ───────────────────────────────────────────────────

func extractOptionalEnumString(inputs map[string]any, operation, key string, allowed []string) (string, bool, error) {
	raw, exists := inputs[key]
	if !exists || raw == nil {
		return "", false, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", false, fmt.Errorf("%s: '%s' must be a string, got %T", operation, key, raw)
	}
	trimmed := strings.TrimSpace(s)
	if !slices.Contains(allowed, trimmed) {
		return "", false, fmt.Errorf("%s: invalid '%s' %q: must be one of %s", operation, key, s, strings.Join(allowed, ", "))
	}
	return trimmed, true, nil
}

func extractOptionalStringSliceAllowEmpty(inputs map[string]any, operation, key string) ([]string, bool, error) {
	raw, exists := inputs[key]
	if !exists || raw == nil {
		return nil, false, nil
	}
	switch typed := raw.(type) {
	case []string:
		out := make([]string, 0, len(typed))
		for i, s := range typed {
			trimmed := strings.TrimSpace(s)
			if trimmed == "" {
				return nil, false, fmt.Errorf("%s: %s[%d] must be a non-empty string", operation, key, i)
			}
			out = append(out, trimmed)
		}
		return out, true, nil
	case []any:
		out := make([]string, 0, len(typed))
		for i, item := range typed {
			s, ok := item.(string)
			if !ok {
				return nil, false, fmt.Errorf("%s: %s[%d] must be a string, got %T", operation, key, i, item)
			}
			trimmed := strings.TrimSpace(s)
			if trimmed == "" {
				return nil, false, fmt.Errorf("%s: %s[%d] must be a non-empty string", operation, key, i)
			}
			out = append(out, trimmed)
		}
		return out, true, nil
	default:
		return nil, false, fmt.Errorf("%s: '%s' must be an array of strings, got %T", operation, key, raw)
	}
}
