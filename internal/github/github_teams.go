// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/oakwood-commons/httpc"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
)

var validTeamPermissions = []string{"pull", "triage", "push", "maintain", "admin"}

// escapeIdentifierSegment validates a single-token GitHub path segment
// (such as owner, repo, team_org, team_slug, variable_name, or workflow_id),
// rejecting empty values, dot segments, slashes, backslashes, whitespace, and
// control characters before URL-escaping.
func escapeIdentifierSegment(operation, field, value string) (string, error) {
	if value == "" {
		return escapePathSegment(operation, field, "")
	}
	if value == "." || value == ".." {
		return escapePathSegment(operation, field, value)
	}
	for _, r := range value {
		if r == '/' || r == '\\' || unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", fmt.Errorf("%s: invalid '%s' %q: slashes, whitespace, and control characters are not allowed", operation, field, value)
		}
	}
	return escapePathSegment(operation, field, value)
}

// escapeIdentifierOwnerRepo validates and escapes owner and repo as single-token
// GitHub path segments.
func escapeIdentifierOwnerRepo(operation, owner, repo string) (string, string, error) {
	escapedOwner, err := escapeIdentifierSegment(operation, "owner", owner)
	if err != nil {
		return "", "", err
	}
	escapedRepo, err := escapeIdentifierSegment(operation, "repo", repo)
	if err != nil {
		return "", "", err
	}
	return escapedOwner, escapedRepo, nil
}

// escapeEnvironmentSegment validates and URL-escapes a GitHub deployment
// environment name for use as a single REST path segment. Environment names may
// contain '/' (encoded as %2F) and internal spaces, while empty values,
// leading/trailing whitespace, backslashes, control characters, and "."/".."
// path traversal segments fail closed.
func escapeEnvironmentSegment(operation, envName string) (string, error) {
	for _, r := range envName {
		if r == '\\' || unicode.IsControl(r) {
			return "", fmt.Errorf("%s: invalid 'environment_name' %q: backslashes and control characters are not allowed", operation, envName)
		}
	}
	if strings.TrimSpace(envName) == "" {
		return escapePathSegment(operation, "environment_name", "")
	}
	if strings.TrimSpace(envName) != envName {
		return "", fmt.Errorf("%s: invalid 'environment_name' %q: leading or trailing whitespace is not allowed", operation, envName)
	}
	for seg := range strings.SplitSeq(envName, "/") {
		if seg == "." || seg == ".." {
			return "", fmt.Errorf("%s: invalid 'environment_name' %q: dot segments are not allowed", operation, envName)
		}
	}
	return escapePathSegment(operation, "environment_name", envName)
}

// escapeWorkflowSegment validates and URL-escapes a workflow filename or
// numeric ID for use as a single REST path segment. Ordinary spaces inside a
// filename are preserved and escaped, while empty values, leading/trailing
// whitespace, path separators, dot segments, control characters, and non-space
// whitespace fail closed.
func escapeWorkflowSegment(operation, workflowID string) (string, error) {
	for _, r := range workflowID {
		if r == '/' || r == '\\' || unicode.IsControl(r) || (unicode.IsSpace(r) && r != ' ') {
			return "", fmt.Errorf("%s: invalid 'workflow_id' %q: slashes, control characters, and non-space whitespace are not allowed", operation, workflowID)
		}
	}
	if strings.TrimSpace(workflowID) == "" {
		return escapePathSegment(operation, "workflow_id", "")
	}
	if strings.TrimSpace(workflowID) != workflowID {
		return "", fmt.Errorf("%s: invalid 'workflow_id' %q: leading or trailing whitespace is not allowed", operation, workflowID)
	}
	return escapePathSegment(operation, "workflow_id", workflowID)
}

// getValidatedPerPage validates an explicit per_page input is in [1, 100] and
// returns the effective page size (default 30).
func getValidatedPerPage(operation string, inputs map[string]any) (int, error) {
	if raw, exists := inputs["per_page"]; exists && raw != nil {
		pp, ok := getIntInput(inputs, "per_page")
		if !ok || pp < 1 || pp > 100 {
			return 0, fmt.Errorf("%s: 'per_page' must be between 1 and 100", operation)
		}
		return pp, nil
	}
	return getPerPage(inputs), nil
}

// resolveTeamOrgAndSlug extracts and escapes team_org (defaulting to owner when
// omitted or nil, failing closed on invalid explicit values) and team_slug.
func resolveTeamOrgAndSlug(operation, owner string, inputs map[string]any) (teamOrg, escapedTeamOrg, teamSlug, escapedSlug string, err error) {
	teamSlug, err = extractRequiredStringExact(inputs, operation, "team_slug", "")
	if err != nil {
		return "", "", "", "", err
	}
	escapedSlug, err = escapeIdentifierSegment(operation, "team_slug", teamSlug)
	if err != nil {
		return "", "", "", "", err
	}

	if rawTeamOrg, exists := inputs["team_org"]; exists && rawTeamOrg != nil {
		s, ok := rawTeamOrg.(string)
		if !ok {
			return "", "", "", "", fmt.Errorf("%s: 'team_org' must be a string, got %T", operation, rawTeamOrg)
		}
		teamOrg = s
		if strings.TrimSpace(s) == "" {
			return "", "", "", "", escapePathSegmentErr(operation, "team_org")
		}
		escapedTeamOrg, err = escapeIdentifierSegment(operation, "team_org", teamOrg)
		if err != nil {
			return "", "", "", "", err
		}
	} else {
		teamOrg = owner
		escapedTeamOrg, err = escapeIdentifierSegment(operation, "team_org", teamOrg)
		if err != nil {
			return "", "", "", "", err
		}
	}

	return teamOrg, escapedTeamOrg, teamSlug, escapedSlug, nil
}

// extractRequiredStringExact validates that a required input is present, non-nil,
// a string, and non-empty without trimming leading/trailing whitespace.
func extractRequiredStringExact(inputs map[string]any, operation, key, hint string) (string, error) {
	raw, exists := inputs[key]
	if !exists || raw == nil {
		return "", requiredInputError(operation, key, inputs, hint)
	}
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s: '%s' must be a string, got %T", operation, key, raw)
	}
	if s == "" {
		return "", requiredInputError(operation, key, inputs, hint)
	}
	return s, nil
}

func escapePathSegmentErr(operation, field string) error {
	_, err := escapePathSegment(operation, field, "")
	return err
}

// ─── List Organization Teams ─────────────────────────────────────────────────

func (p *Provider) executeListOrgTeams(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	escapedOrg, err := escapeIdentifierSegment("list_org_teams", "owner", owner)
	if err != nil {
		return nil, err
	}
	perPage, err := getValidatedPerPage("list_org_teams", inputs)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/orgs/%s/teams?per_page=%d", apiBase, escapedOrg, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing organization teams: %w", err)
	}
	return readOutput(result), nil
}

// ─── Get Organization Team ───────────────────────────────────────────────────

func (p *Provider) executeGetOrgTeam(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	teamSlug, err := extractRequiredStringExact(inputs, "get_org_team", "team_slug", "")
	if err != nil {
		return nil, err
	}
	escapedOrg, err := escapeIdentifierSegment("get_org_team", "owner", owner)
	if err != nil {
		return nil, err
	}
	escapedSlug, err := escapeIdentifierSegment("get_org_team", "team_slug", teamSlug)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/orgs/%s/teams/%s", apiBase, escapedOrg, escapedSlug)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("getting organization team: %w", err)
	}
	return readOutput(result), nil
}

// ─── List Repository Teams ───────────────────────────────────────────────────

func (p *Provider) executeListRepoTeams(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("list_repo_teams", owner, repo)
	if err != nil {
		return nil, err
	}
	perPage, err := getValidatedPerPage("list_repo_teams", inputs)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/teams?per_page=%d", apiBase, escapedOwner, escapedRepo, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing repository teams: %w", err)
	}
	return readOutput(result), nil
}

// ─── Add or Update Repository Team ───────────────────────────────────────────

func (p *Provider) executeAddOrUpdateRepoTeam(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("add_or_update_repo_team", owner, repo)
	if err != nil {
		return nil, err
	}
	teamOrg, escapedTeamOrg, teamSlug, escapedSlug, err := resolveTeamOrgAndSlug("add_or_update_repo_team", owner, inputs)
	if err != nil {
		return nil, err
	}

	permission := "push"
	if rawPerm, exists := inputs["permission"]; exists && rawPerm != nil {
		s, ok := rawPerm.(string)
		if !ok {
			return nil, fmt.Errorf("add_or_update_repo_team: 'permission' must be a string, got %T", rawPerm)
		}
		trimmed := strings.TrimSpace(s)
		if !slices.Contains(validTeamPermissions, trimmed) {
			return nil, fmt.Errorf("add_or_update_repo_team: invalid 'permission' %q: must be one of pull, triage, push, maintain, admin", s)
		}
		permission = trimmed
	}

	reqBody := map[string]any{
		"permission": permission,
	}
	restURL := fmt.Sprintf("%s/orgs/%s/teams/%s/repos/%s/%s", apiBase, escapedTeamOrg, escapedSlug, escapedOwner, escapedRepo)
	result, err := p.doRESTRequest(ctx, client, http.MethodPut, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("adding/updating repository team: %w", err)
	}
	if resultMap, ok := result.(map[string]any); ok && len(resultMap) == 0 {
		result = map[string]any{
			"team_org":   teamOrg,
			"team_slug":  teamSlug,
			"permission": permission,
		}
	}
	return actionOutput("add_or_update_repo_team", result), nil
}

// ─── Remove Repository Team ──────────────────────────────────────────────────

func (p *Provider) executeRemoveRepoTeam(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	escapedOwner, escapedRepo, err := escapeIdentifierOwnerRepo("remove_repo_team", owner, repo)
	if err != nil {
		return nil, err
	}
	_, escapedTeamOrg, _, escapedSlug, err := resolveTeamOrgAndSlug("remove_repo_team", owner, inputs)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/orgs/%s/teams/%s/repos/%s/%s", apiBase, escapedTeamOrg, escapedSlug, escapedOwner, escapedRepo)
	result, err := p.doRESTRequest(ctx, client, http.MethodDelete, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("removing repository team: %w", err)
	}
	return actionOutput("remove_repo_team", result), nil
}
