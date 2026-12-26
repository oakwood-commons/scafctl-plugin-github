// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/oakwood-commons/httpc"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
	sdkhelper "github.com/oakwood-commons/scafctl-plugin-sdk/provider/schemahelper"
)

// Repository management operations use the GraphQL API where mutations are
// available (create_repo) and the REST API for repository rulesets and
// security features (no GraphQL mutations).

// ─── Create Repository (GraphQL) ─────────────────────────────────────────────

func (p *Provider) executeCreateRepo(ctx context.Context, client *httpc.Client, apiBase string, inputs map[string]any) (*sdkprovider.Output, error) {
	name := getStringInput(inputs, "repo")
	if name == "" {
		return nil, requiredInputError("create_repo", "repo", inputs, "")
	}

	owner := getStringInput(inputs, "owner")
	autoInit, _ := getBoolInput(inputs, "auto_init")

	// Try GraphQL first (lower permission requirement for most accounts).
	// Enterprise Managed Users (EMU) cannot use GraphQL mutations, so fall
	// back to REST if we get a FORBIDDEN error.
	output, err := p.executeCreateRepoGraphQL(ctx, client, apiBase, inputs, name)
	if err != nil && isGraphQLForbidden(err) {
		output, err = p.executeCreateRepoREST(ctx, client, apiBase, inputs, name, autoInit)
		if err != nil {
			return nil, err
		}
		// Derive the canonical owner from the REST response — /user/repos
		// creates the repo under the authenticated user, which may differ
		// from the caller-provided owner.
		restOwner := extractRESTOwner(output)
		if restOwner == "" {
			restOwner = owner
		}
		// Wait for GraphQL write access before returning — downstream
		// operations (create_commit) need it.
		if waitErr := p.waitForWriteAccess(ctx, client, apiBase, restOwner, name); waitErr != nil {
			return nil, waitErr
		}
		return output, nil
	}
	if err != nil {
		return nil, err
	}

	// Extract the resolved nameWithOwner from the GraphQL response — this
	// is the canonical "owner/repo" regardless of what the caller passed.
	nwo := extractNameWithOwner(output)
	if nwo == "" {
		return nil, fmt.Errorf("GraphQL createRepository response missing nameWithOwner")
	}
	resolvedOwner, _, _ := strings.Cut(nwo, "/")

	// GraphQL createRepository doesn't support auto_init, so create an
	// initial README via the Contents API to establish the default branch.
	if autoInit {
		if initErr := p.initRepoWithReadme(ctx, client, apiBase, nwo); initErr != nil {
			return nil, fmt.Errorf("initializing repository with README: %w", initErr)
		}
	}

	// Wait for GraphQL write access before returning — downstream
	// operations (create_commit) need it.
	if waitErr := p.waitForWriteAccess(ctx, client, apiBase, resolvedOwner, name); waitErr != nil {
		return nil, waitErr
	}

	return output, nil
}

// extractRESTOwner extracts the repository owner from a REST API create_repo
// response by parsing the "full_name" field ("owner/repo").
func extractRESTOwner(output *sdkprovider.Output) string {
	if output == nil {
		return ""
	}
	dataMap, ok := output.Data.(map[string]any)
	if !ok {
		return ""
	}
	resultData, ok := dataMap["result"].(map[string]any)
	if !ok {
		return ""
	}
	fullName, _ := resultData["full_name"].(string)
	if owner, _, ok := strings.Cut(fullName, "/"); ok {
		return owner
	}
	return ""
}

// extractNameWithOwner extracts the "owner/repo" string from a create_repo output.
func extractNameWithOwner(output *sdkprovider.Output) string {
	if output == nil {
		return ""
	}
	dataMap, ok := output.Data.(map[string]any)
	if !ok {
		return ""
	}
	resultData, ok := dataMap["result"].(map[string]any)
	if !ok {
		return ""
	}
	v, _ := resultData["nameWithOwner"].(string)
	return v
}

// isGraphQLForbidden checks whether an error is a GraphQL FORBIDDEN error
// (e.g., Enterprise Managed User restrictions).
func isGraphQLForbidden(err error) bool {
	var gqlErr *GraphQLError
	if errors.As(err, &gqlErr) {
		for _, e := range gqlErr.Errors {
			if e.Type == "FORBIDDEN" {
				return true
			}
		}
	}
	return false
}

// waitForWriteAccess polls the repository's viewerPermission via GraphQL until
// the authenticated user has WRITE, MAINTAIN, or ADMIN access. This handles the
// eventual consistency window after repo creation (especially for EMU/org repos)
// where GraphQL read access propagates before write access.
func (p *Provider) waitForWriteAccess(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) error {
	lgr := logr.FromContextOrDiscard(ctx)

	query := `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    viewerPermission
  }
}`
	vars := map[string]any{"owner": owner, "name": repo}

	for attempt := range p.waitMaxAttempts {
		if attempt > 0 {
			timer := time.NewTimer(p.waitPollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}

		data, err := graphqlDo(ctx, client, apiBase, query, vars)
		if err != nil {
			lgr.V(1).Info("waitForWriteAccess: GraphQL query failed", "attempt", attempt+1, "error", err)
			continue
		}

		permNode, _ := extractNode(data, "repository.viewerPermission")
		perm, _ := permNode.(string)
		lgr.V(1).Info("waitForWriteAccess: checked permission", "attempt", attempt+1, "viewerPermission", perm)
		if perm == "ADMIN" || perm == "WRITE" || perm == "MAINTAIN" {
			return nil
		}
	}
	return fmt.Errorf("timed out waiting for write access to %s/%s via GraphQL after %d attempts", owner, repo, p.waitMaxAttempts)
}

// executeCreateRepoGraphQL creates a repository using the GraphQL createRepository mutation.
func (p *Provider) executeCreateRepoGraphQL(ctx context.Context, client *httpc.Client, apiBase string, inputs map[string]any, name string) (*sdkprovider.Output, error) {
	mutInput := map[string]any{
		"name":       name,
		"visibility": "PRIVATE",
	}

	if desc := getStringInput(inputs, "description"); desc != "" {
		mutInput["description"] = desc
	}

	switch strings.ToLower(getStringInput(inputs, "visibility")) {
	case "public":
		mutInput["visibility"] = "PUBLIC"
	case "internal":
		mutInput["visibility"] = "INTERNAL"
	}

	// If owner is specified, resolve its node ID and set ownerId on the mutation input.
	// The repositoryOwner GraphQL field resolves both users and organizations.
	owner := getStringInput(inputs, "owner")
	if owner != "" {
		orgID, err := p.resolveOwnerID(ctx, client, apiBase, owner)
		if err != nil {
			return nil, fmt.Errorf("resolving owner ID for %q: %w", owner, err)
		}
		mutInput["ownerId"] = orgID
	}

	mutation := `mutation($input: CreateRepositoryInput!) {
  createRepository(input: $input) {
    repository {
      id
      name
      nameWithOwner
      url
      isPrivate
      defaultBranchRef { name }
      createdAt
    }
  }
}`

	data, err := graphqlDo(ctx, client, apiBase, mutation, map[string]any{"input": mutInput})
	if err != nil {
		return nil, err
	}

	repoNode, err := extractNodeMap(data, "createRepository.repository")
	if err != nil {
		return nil, err
	}

	return actionOutput("create_repo", repoNode), nil
}

// wrapAutoInitError attaches remediation guidance when GitHub rejects an
// unsigned initial commit with HTTP 409 or 422 while auto_init is enabled.
func wrapAutoInitError(err error) error {
	var restErr *restError
	if errors.As(err, &restErr) && (restErr.StatusCode == http.StatusConflict || restErr.StatusCode == http.StatusUnprocessableEntity) {
		return fmt.Errorf("%w (when auto_init is true in organizations requiring signed commits or enforcing branch rulesets, personal and OAuth tokens create unsigned initial commits that GitHub rejects; authenticate with a GitHub App installation token, configure a ruleset bypass actor for initial creation, or set auto_init: false)", err)
	}
	return err
}

// escapePathSegment validates that a single REST path segment is non-empty and
// not a dot-segment ("." or ".."), returning its URL-escaped form.
func escapePathSegment(operation, field, value string) (string, error) {
	if value == "" {
		return "", fmt.Errorf("%s: '%s' cannot be empty", operation, field)
	}
	if value == "." || value == ".." {
		return "", fmt.Errorf("%s: invalid '%s' %q: dot segments are not allowed", operation, field, value)
	}
	return url.PathEscape(value), nil
}

// extractOptionalBool validates that an optional input, if present and non-nil,
// is a boolean.
func extractOptionalBool(inputs map[string]any, operation, key string) (bool, bool, error) {
	raw, exists := inputs[key]
	if !exists || raw == nil {
		return false, false, nil
	}
	v, ok := raw.(bool)
	if !ok {
		return false, false, fmt.Errorf("%s: '%s' must be a boolean, got %T", operation, key, raw)
	}
	return v, true, nil
}

// extractOptionalString validates that an optional input, if present and non-nil,
// is a string and returns it without modifying whitespace.
func extractOptionalString(inputs map[string]any, operation, key string) (string, error) {
	raw, exists := inputs[key]
	if !exists || raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("%s: '%s' must be a string, got %T", operation, key, raw)
	}
	return s, nil
}

// initRepoWithReadme creates an initial README.md via the Contents API to
// establish the default branch on an empty repository. This only requires
// `repo` scope, unlike POST /orgs/{org}/repos which requires org admin.
// nameWithOwner is the full "owner/repo" path (e.g. "oakwood-commons/my-repo").
func (p *Provider) initRepoWithReadme(ctx context.Context, client *httpc.Client, apiBase, nameWithOwner string) error {
	owner, repoName, hasSlash := strings.Cut(nameWithOwner, "/")
	if !hasSlash || owner == "" || repoName == "" {
		return fmt.Errorf("initializing repository with README: invalid owner/repo %q", nameWithOwner)
	}
	escapedOwner, err := escapePathSegment("create_repo", "owner", owner)
	if err != nil {
		return err
	}
	escapedRepo, err := escapePathSegment("create_repo", "repo", repoName)
	if err != nil {
		return err
	}
	restURL := fmt.Sprintf("%s/repos/%s/%s/contents/README.md", apiBase, escapedOwner, escapedRepo)

	content := base64.StdEncoding.EncodeToString([]byte("# " + repoName + "\n"))
	reqBody := map[string]any{
		"message": "Initial commit",
		"content": content,
	}

	// The repository was just created — the REST API may not see it
	// immediately due to eventual consistency. Retry on 404 only.
	var lastErr error
	for attempt := range p.initRepoMaxRetries {
		if attempt > 0 {
			timer := time.NewTimer(time.Duration(attempt) * p.initRepoRetryBackoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		_, lastErr = p.doRESTRequest(ctx, client, http.MethodPut, restURL, reqBody)
		if lastErr == nil {
			return nil
		}
		// Only retry on 404 (eventual consistency); fail immediately on other errors
		var restErr *restError
		if !errors.As(lastErr, &restErr) || restErr.StatusCode != http.StatusNotFound {
			return wrapAutoInitError(lastErr)
		}
	}
	return wrapAutoInitError(lastErr)
}

// executeCreateRepoREST creates a repository using the REST API.
// Used as fallback when GraphQL is forbidden (e.g., Enterprise Managed Users).
// Tries the org endpoint first; falls back to POST /user/repos on 404 (when
// the owner is a user account, not an organization).
func (p *Provider) executeCreateRepoREST(ctx context.Context, client *httpc.Client, apiBase string, inputs map[string]any, name string, autoInit bool) (*sdkprovider.Output, error) {
	owner := getStringInput(inputs, "owner")
	if owner == "" {
		return nil, requiredInputError("create_repo", "owner", inputs, "GraphQL createRepository was forbidden, falling back to REST")
	}

	reqBody := map[string]any{
		"name":      name,
		"auto_init": autoInit,
	}

	if desc := getStringInput(inputs, "description"); desc != "" {
		reqBody["description"] = desc
	}

	visibility := strings.ToLower(getStringInput(inputs, "visibility"))
	if visibility == "" {
		visibility = "private"
	}
	reqBody["visibility"] = visibility

	escapedOwner, err := escapePathSegment("create_repo", "owner", owner)
	if err != nil {
		return nil, err
	}

	// Try org endpoint first.
	orgURL := fmt.Sprintf("%s/orgs/%s/repos", apiBase, escapedOwner)
	result, err := p.doRESTRequest(ctx, client, http.MethodPost, orgURL, reqBody)
	if err != nil {
		// If 404, the owner is a user account — fall back to /user/repos.
		var restErr *restError
		if errors.As(err, &restErr) && restErr.StatusCode == http.StatusNotFound {
			userURL := fmt.Sprintf("%s/user/repos", apiBase)
			result, err = p.doRESTRequest(ctx, client, http.MethodPost, userURL, reqBody)
			if err != nil {
				if autoInit {
					return nil, wrapAutoInitError(err)
				}
				return nil, err
			}
		} else {
			if autoInit {
				return nil, wrapAutoInitError(err)
			}
			return nil, err
		}
	}

	return actionOutput("create_repo", result), nil
}

// resolveOwnerID fetches the GraphQL node ID for a user or organization by login.
func (p *Provider) resolveOwnerID(ctx context.Context, client *httpc.Client, apiBase, login string) (string, error) {
	query := `query($login: String!) {
  repositoryOwner(login: $login) { id }
}`
	data, err := graphqlDo(ctx, client, apiBase, query, map[string]any{"login": login})
	if err != nil {
		return "", err
	}
	ownerNode, err := extractNodeMap(data, "repositoryOwner")
	if err != nil {
		return "", fmt.Errorf("owner %q not found: %w", login, err)
	}
	id, ok := ownerNode["id"].(string)
	if !ok {
		return "", fmt.Errorf("owner ID not found for %q", login)
	}
	return id, nil
}

// ─── Rulesets (REST) ─────────────────────────────────────────────────────────
//
// Rulesets replace legacy branch protection rules and tag protection.
// They support branch, tag, and push targets with flexible rule composition,
// bypass actors, and condition maps. The REST API is used because the GraphQL
// mutations for rulesets use nested union input types that do not map cleanly
// to a flat input schema.

const (
	// maxApprovingReviewCount is GitHub's upper bound for pull_request ruleset approvals.
	maxApprovingReviewCount = 10
	// rulesetLookupPerPage is the page size used when resolving ruleset_name to an ID.
	rulesetLookupPerPage = 100
	// maxRulesetLookupPages bounds pagination when searching rulesets by name.
	maxRulesetLookupPages = 10
)

func rulesetIDSchema() *jsonschema.Schema {
	return sdkhelper.IntProp(
		"Ruleset ID (required for get_ruleset, update_ruleset, and delete_ruleset; optional for create_or_update_ruleset)",
		sdkhelper.WithMinimum(1),
	)
}

func rulesetConditionsSchema() *jsonschema.Schema {
	return sdkhelper.ObjectProp(
		"Full GitHub ruleset conditions object (for example ref_name, repository_name, or repository_property). Overrides or supplements include_refs and exclude_refs.",
		nil,
		nil,
	)
}

func rulesetBypassActorsSchema() *jsonschema.Schema {
	actorIDMin := 1.0
	return sdkhelper.ArrayProp("Bypass actors permitted to bypass ruleset checks",
		sdkhelper.WithItems(sdkhelper.ObjectProp(
			"Bypass actor entry",
			[]string{"actor_type"},
			map[string]*jsonschema.Schema{
				"actor_id": {
					Description: "Numeric ID of the bypass actor (omitted or null for OrganizationAdmin, DeployKey, or EnterpriseOwner)",
					Types:       []string{"integer", "null"},
					Minimum:     &actorIDMin,
				},
				"actor_type": sdkhelper.StringProp("Type of actor permitted to bypass the ruleset",
					sdkhelper.WithEnum("Integration", "OrganizationAdmin", "RepositoryRole", "Team", "User", "DeployKey", "EnterpriseOwner", "EnterpriseRole"),
				),
				"bypass_mode": sdkhelper.StringProp("When the actor can bypass the ruleset",
					sdkhelper.WithEnum("always", "pull_request", "exempt"),
				),
			},
		)),
		sdkhelper.WithMaxItems(100),
	)
}

func rulesetRulesSchema() *jsonschema.Schema {
	return sdkhelper.ArrayProp("Raw GitHub ruleset rule entries combined with convenience rule fields",
		sdkhelper.WithItems(sdkhelper.ObjectProp(
			"Ruleset rule entry",
			[]string{"type"},
			map[string]*jsonschema.Schema{
				"type": sdkhelper.StringProp(
					"GitHub ruleset rule type (for example pull_request, required_status_checks, required_signatures, copilot_code_review, max_file_size)",
					sdkhelper.WithMinLength(1),
				),
				"parameters": sdkhelper.ObjectProp("Rule-specific parameters object", nil, nil),
			},
		)),
		sdkhelper.WithMaxItems(100),
	)
}

func repoRulesetsURL(operation, apiBase, owner, repo string) (string, error) {
	escapedOwner, err := escapePathSegment(operation, "owner", strings.ToLower(owner))
	if err != nil {
		return "", err
	}
	escapedRepo, err := escapePathSegment(operation, "repo", strings.ToLower(repo))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/repos/%s/%s/rulesets", apiBase, escapedOwner, escapedRepo), nil
}

func (p *Provider) executeListRulesets(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := repoRulesetsURL("list_rulesets", apiBase, owner, repo)
	if err != nil {
		return nil, err
	}
	return p.executeScopedListRulesets(ctx, client, "list_rulesets", baseURL, inputs)
}

func (p *Provider) executeGetRuleset(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := repoRulesetsURL("get_ruleset", apiBase, owner, repo)
	if err != nil {
		return nil, err
	}
	return p.executeScopedGetRuleset(ctx, client, "get_ruleset", baseURL, inputs)
}

func (p *Provider) executeCreateRuleset(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := repoRulesetsURL("create_ruleset", apiBase, owner, repo)
	if err != nil {
		return nil, err
	}
	return p.executeScopedCreateRuleset(ctx, client, "create_ruleset", baseURL, inputs)
}

func (p *Provider) executeUpdateRuleset(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := repoRulesetsURL("update_ruleset", apiBase, owner, repo)
	if err != nil {
		return nil, err
	}
	return p.executeScopedUpdateRuleset(ctx, client, "update_ruleset", baseURL, inputs)
}

func (p *Provider) executeDeleteRuleset(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := repoRulesetsURL("delete_ruleset", apiBase, owner, repo)
	if err != nil {
		return nil, err
	}
	return p.executeScopedDeleteRuleset(ctx, client, "delete_ruleset", baseURL, inputs)
}

func (p *Provider) executeCreateOrUpdateRuleset(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := repoRulesetsURL("create_or_update_ruleset", apiBase, owner, repo)
	if err != nil {
		return nil, err
	}
	return p.executeScopedCreateOrUpdateRuleset(ctx, client, "create_or_update_ruleset", baseURL, "Repository", inputs)
}

func (p *Provider) executeScopedListRulesets(ctx context.Context, client *httpc.Client, operation, rulesetsBaseURL string, inputs map[string]any) (*sdkprovider.Output, error) {
	perPage := getPerPage(inputs)
	restURL := fmt.Sprintf("%s?per_page=%d", rulesetsBaseURL, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	return readOutput(result), nil
}

func (p *Provider) executeScopedGetRuleset(ctx context.Context, client *httpc.Client, operation, rulesetsBaseURL string, inputs map[string]any) (*sdkprovider.Output, error) {
	rulesetID, err := requirePositiveIntInput(inputs, operation, "ruleset_id")
	if err != nil {
		return nil, err
	}
	restURL := fmt.Sprintf("%s/%d", rulesetsBaseURL, rulesetID)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	return readOutput(result), nil
}

func (p *Provider) executeScopedCreateRuleset(ctx context.Context, client *httpc.Client, operation, rulesetsBaseURL string, inputs map[string]any) (*sdkprovider.Output, error) {
	reqBody, err := buildRulesetPayload(operation, inputs, true)
	if err != nil {
		return nil, err
	}
	result, err := p.doRESTRequest(ctx, client, http.MethodPost, rulesetsBaseURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	return actionOutput(operation, result), nil
}

func (p *Provider) executeScopedUpdateRuleset(ctx context.Context, client *httpc.Client, operation, rulesetsBaseURL string, inputs map[string]any) (*sdkprovider.Output, error) {
	rulesetID, err := requirePositiveIntInput(inputs, operation, "ruleset_id")
	if err != nil {
		return nil, err
	}
	return p.putScopedRulesetUpdate(ctx, client, operation, rulesetsBaseURL, rulesetID, inputs)
}

func (p *Provider) executeScopedDeleteRuleset(ctx context.Context, client *httpc.Client, operation, rulesetsBaseURL string, inputs map[string]any) (*sdkprovider.Output, error) {
	rulesetID, err := requirePositiveIntInput(inputs, operation, "ruleset_id")
	if err != nil {
		return nil, err
	}
	restURL := fmt.Sprintf("%s/%d", rulesetsBaseURL, rulesetID)
	result, err := p.doRESTRequest(ctx, client, http.MethodDelete, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	return actionOutput(operation, result), nil
}

func (p *Provider) acquireRulesetLock(ctx context.Context, key string) (func(), error) {
	val, _ := p.rulesetLocks.LoadOrStore(key, make(chan struct{}, 1))
	sem := val.(chan struct{})
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *Provider) executeScopedCreateOrUpdateRuleset(ctx context.Context, client *httpc.Client, operation, rulesetsBaseURL, expectedSourceType string, inputs map[string]any) (*sdkprovider.Output, error) {
	if rawID, hasID := inputs["ruleset_id"]; hasID && rawID != nil {
		rulesetID, err := requirePositiveIntInput(inputs, operation, "ruleset_id")
		if err != nil {
			return nil, err
		}
		return p.putScopedRulesetUpdate(ctx, client, operation, rulesetsBaseURL, rulesetID, inputs)
	}

	rulesetName, err := extractOptionalTrimmedString(inputs, operation, "ruleset_name")
	if err != nil {
		return nil, err
	}
	if rulesetName == "" {
		return nil, requiredInputError(operation, "ruleset_name", inputs, "provide 'ruleset_name' or 'ruleset_id'")
	}

	// Validate update-shape fields before issuing any network lookup.
	if _, err := buildRulesetPayload(operation, inputs, false); err != nil {
		return nil, err
	}

	unlockName, err := p.acquireRulesetLock(ctx, strings.ToLower(rulesetsBaseURL)+"#name/"+rulesetName)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	existingID, err := p.findRulesetIDByName(ctx, client, rulesetsBaseURL, rulesetName, expectedSourceType)
	if err != nil {
		unlockName()
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	if existingID > 0 {
		// Release the name lock before acquiring the ID lock so callers using
		// ruleset_id directly and callers resolving by name always share one lock.
		unlockName()
		return p.putScopedRulesetUpdate(ctx, client, operation, rulesetsBaseURL, existingID, inputs)
	}
	defer unlockName()

	reqBody, err := buildRulesetPayload(operation, inputs, true)
	if err != nil {
		return nil, err
	}
	result, err := p.doRESTRequest(ctx, client, http.MethodPost, rulesetsBaseURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	return actionOutput(operation, result), nil
}

func (p *Provider) putScopedRulesetUpdate(ctx context.Context, client *httpc.Client, operation, rulesetsBaseURL string, rulesetID int, inputs map[string]any) (*sdkprovider.Output, error) {
	reqBody, err := buildRulesetPayload(operation, inputs, false)
	if err != nil {
		return nil, err
	}

	unlock, err := p.acquireRulesetLock(ctx, fmt.Sprintf("%s/%d", strings.ToLower(rulesetsBaseURL), rulesetID))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	defer unlock()

	restURL := fmt.Sprintf("%s/%d", rulesetsBaseURL, rulesetID)
	rawRulesVal, hasRawRules := inputs["rules"]
	if (!hasRawRules || rawRulesVal == nil) && hasConvenienceRuleInputs(inputs) {
		existingObj, getErr := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
		if getErr != nil {
			return nil, fmt.Errorf("%s: fetching existing ruleset: %w", operation, getErr)
		}
		existingMap, ok := existingObj.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: unexpected ruleset response type %T", operation, existingObj)
		}
		existingRules, parseErr := extractExistingRulesetRules(existingMap)
		if parseErr != nil {
			return nil, fmt.Errorf("%s: %w", operation, parseErr)
		}
		reqBody["rules"] = patchRulesetConvenienceRules(existingRules, inputs)
	}
	result, err := p.doRESTRequest(ctx, client, http.MethodPut, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", operation, err)
	}
	return actionOutput(operation, result), nil
}

func extractExistingRulesetRules(rulesetObj map[string]any) ([]map[string]any, error) {
	rawRules, exists := rulesetObj["rules"]
	if !exists || rawRules == nil {
		return nil, nil
	}
	items, ok := rawRules.([]any)
	if !ok {
		return nil, fmt.Errorf("unexpected existing rules type %T", rawRules)
	}
	rules := make([]map[string]any, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok || m == nil {
			continue
		}
		rules = append(rules, m)
	}
	return rules, nil
}

func patchRulesetConvenienceRules(existingRules []map[string]any, inputs map[string]any) []map[string]any {
	removeTypes := map[string]bool{}
	desiredRules := map[string]map[string]any{}

	for _, r := range buildRulesetRules(inputs) {
		if rt, ok := r["type"].(string); ok {
			desiredRules[rt] = r
		}
	}

	if raw, ok := inputs["required_status_checks_contexts"]; ok && raw != nil {
		if _, set := desiredRules["required_status_checks"]; !set {
			removeTypes["required_status_checks"] = true
		}
	}
	zeroApprovalsRequested := false
	if raw, ok := inputs["required_approving_review_count"]; ok && raw != nil {
		if _, set := desiredRules["pull_request"]; !set {
			zeroApprovalsRequested = true
		}
	}
	if v, ok := getBoolInput(inputs, "requires_commit_signatures"); ok && !v {
		removeTypes["required_signatures"] = true
	}
	if v, ok := getBoolInput(inputs, "required_linear_history"); ok && !v {
		removeTypes["required_linear_history"] = true
	}
	if v, ok := getBoolInput(inputs, "allow_force_pushes"); ok && v {
		removeTypes["non_fast_forward"] = true
	}
	if v, ok := getBoolInput(inputs, "allow_deletions"); ok && v {
		removeTypes["deletion"] = true
	}

	merged := make([]map[string]any, 0, len(existingRules)+len(desiredRules))
	seen := make(map[string]bool, len(desiredRules))
	for _, existing := range existingRules {
		rt, _ := existing["type"].(string)
		if removeTypes[rt] {
			continue
		}
		if rt == "pull_request" && zeroApprovalsRequested {
			seen[rt] = true
			merged = append(merged, mergePullRequestRule(existing, map[string]any{
				"type": "pull_request",
				"parameters": map[string]any{
					"required_approving_review_count": 0,
				},
			}))
			continue
		}
		if replacement, replace := desiredRules[rt]; replace {
			seen[rt] = true
			switch rt {
			case "pull_request":
				merged = append(merged, mergePullRequestRule(existing, replacement))
			case "required_status_checks":
				merged = append(merged, mergeRequiredStatusChecksRule(existing, replacement))
			default:
				merged = append(merged, replacement)
			}
			continue
		}
		merged = append(merged, existing)
	}

	for _, rt := range []string{
		"required_status_checks",
		"pull_request",
		"required_signatures",
		"required_linear_history",
		"non_fast_forward",
		"deletion",
	} {
		if !seen[rt] {
			if r, ok := desiredRules[rt]; ok {
				merged = append(merged, r)
			}
		}
	}
	return merged
}

func mergePullRequestRule(existing, replacement map[string]any) map[string]any {
	existingParams, ok := existing["parameters"].(map[string]any)
	if !ok {
		return replacement
	}
	replacementParams, ok := replacement["parameters"].(map[string]any)
	if !ok {
		return replacement
	}
	paramsCopy := make(map[string]any, len(existingParams)+1)
	for k, v := range existingParams {
		paramsCopy[k] = v
	}
	if count, hasCount := replacementParams["required_approving_review_count"]; hasCount {
		paramsCopy["required_approving_review_count"] = count
	}
	return map[string]any{
		"type":       "pull_request",
		"parameters": paramsCopy,
	}
}

func mergeRequiredStatusChecksRule(existing, replacement map[string]any) map[string]any {
	existingParams, ok := existing["parameters"].(map[string]any)
	if !ok {
		return replacement
	}
	replacementParams, ok := replacement["parameters"].(map[string]any)
	if !ok {
		return replacement
	}

	// Index existing check entries by context so integration_id and other
	// per-check metadata are preserved for retained contexts.
	existingChecksByContext := map[string][]map[string]any{}
	if rawChecks, ok := existingParams["required_status_checks"].([]any); ok {
		for _, item := range rawChecks {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if ctxName, _ := m["context"].(string); ctxName != "" {
				checkCopy := make(map[string]any, len(m))
				for k, v := range m {
					checkCopy[k] = v
				}
				existingChecksByContext[ctxName] = append(existingChecksByContext[ctxName], checkCopy)
			}
		}
	}

	paramsCopy := make(map[string]any, len(existingParams)+1)
	for k, v := range existingParams {
		paramsCopy[k] = v
	}

	if newChecks, ok := replacementParams["required_status_checks"].([]map[string]any); ok {
		mergedChecks := make([]map[string]any, 0, len(newChecks))
		seenContexts := make(map[string]bool, len(newChecks))
		for _, nc := range newChecks {
			ctxName, _ := nc["context"].(string)
			if seenContexts[ctxName] {
				continue
			}
			seenContexts[ctxName] = true
			if prevList, found := existingChecksByContext[ctxName]; found {
				mergedChecks = append(mergedChecks, prevList...)
				continue
			}
			mergedChecks = append(mergedChecks, nc)
		}
		paramsCopy["required_status_checks"] = mergedChecks
	}

	return map[string]any{
		"type":       "required_status_checks",
		"parameters": paramsCopy,
	}
}

func (p *Provider) findRulesetIDByName(ctx context.Context, client *httpc.Client, rulesetsBaseURL, rulesetName, expectedSourceType string) (int, error) {
	for page := 1; page <= maxRulesetLookupPages; page++ {
		listURL := fmt.Sprintf("%s?per_page=%d", rulesetsBaseURL, rulesetLookupPerPage)
		if expectedSourceType == "Repository" {
			listURL += "&includes_parents=false"
		}
		if page > 1 {
			listURL += fmt.Sprintf("&page=%d", page)
		}
		result, err := p.doRESTRequest(ctx, client, http.MethodGet, listURL, nil)
		if err != nil {
			return 0, fmt.Errorf("listing rulesets: %w", err)
		}
		items, ok := result.([]any)
		if !ok {
			return 0, fmt.Errorf("unexpected rulesets list response type %T", result)
		}
		for _, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, _ := m["name"].(string)
			if name != rulesetName {
				continue
			}
			if sourceType, _ := m["source_type"].(string); expectedSourceType != "" && sourceType != "" && !strings.EqualFold(sourceType, expectedSourceType) {
				continue
			}
			if id, ok := getIntInput(m, "id"); ok && id >= 1 {
				return id, nil
			}
		}
		if len(items) < rulesetLookupPerPage {
			return 0, nil
		}
		if page == maxRulesetLookupPages {
			return 0, fmt.Errorf("ruleset lookup exceeded %d pages without finding %q", maxRulesetLookupPages, rulesetName)
		}
	}
	return 0, nil
}

func buildRulesetPayload(operation string, inputs map[string]any, isCreate bool) (map[string]any, error) {
	rulesetName, err := extractOptionalTrimmedString(inputs, operation, "ruleset_name")
	if err != nil {
		return nil, err
	}
	if isCreate && rulesetName == "" {
		return nil, requiredInputError(operation, "ruleset_name", inputs, "")
	}

	target, err := extractOptionalTrimmedString(inputs, operation, "target")
	if err != nil {
		return nil, err
	}
	target = strings.ToLower(target)
	if target != "" && target != "branch" && target != "tag" && target != "push" {
		return nil, fmt.Errorf("%s: invalid 'target' %q: must be one of branch, tag, push", operation, target)
	}
	if isCreate && target == "" {
		target = "branch"
	}

	enforcement, err := extractOptionalTrimmedString(inputs, operation, "enforcement")
	if err != nil {
		return nil, err
	}
	enforcement = strings.ToLower(enforcement)
	if enforcement != "" && enforcement != "active" && enforcement != "disabled" && enforcement != "evaluate" {
		return nil, fmt.Errorf("%s: invalid 'enforcement' %q: must be one of active, disabled, evaluate", operation, enforcement)
	}
	if isCreate && enforcement == "" {
		enforcement = "active"
	}

	if rawApprovals, hasApprovals := inputs["required_approving_review_count"]; hasApprovals && rawApprovals != nil {
		approvals, ok := getIntInput(inputs, "required_approving_review_count")
		if !ok || approvals < 0 || approvals > maxApprovingReviewCount {
			return nil, fmt.Errorf("%s: 'required_approving_review_count' must be an integer between 0 and %d", operation, maxApprovingReviewCount)
		}
	}

	if _, err := extractStrictStringSlice(inputs, operation, "required_status_checks_contexts"); err != nil {
		return nil, err
	}
	for _, boolKey := range []string{
		"requires_commit_signatures",
		"required_linear_history",
		"allow_force_pushes",
		"allow_deletions",
	} {
		if _, _, err := extractOptionalBool(inputs, operation, boolKey); err != nil {
			return nil, err
		}
	}

	reqBody := map[string]any{}
	if rulesetName != "" {
		reqBody["name"] = rulesetName
	}
	if target != "" {
		reqBody["target"] = target
	}
	if enforcement != "" {
		reqBody["enforcement"] = enforcement
	}

	conditions, err := buildRulesetConditions(operation, inputs, target, isCreate)
	if err != nil {
		return nil, err
	}
	if conditions != nil {
		reqBody["conditions"] = conditions
	}

	if rawActors, hasActors := inputs["bypass_actors"]; hasActors && rawActors != nil {
		actors, err := parseBypassActors(operation, rawActors)
		if err != nil {
			return nil, err
		}
		reqBody["bypass_actors"] = actors
	}

	rawRulesVal, hasRawRules := inputs["rules"]
	var rawRules []map[string]any
	if hasRawRules && rawRulesVal != nil {
		rawRules, err = parseRawRulesetRules(operation, rawRulesVal)
		if err != nil {
			return nil, err
		}
	}

	if isCreate || (hasRawRules && rawRulesVal != nil) {
		convRules := buildRulesetRules(inputs)
		reqBody["rules"] = mergeRulesetRules(convRules, rawRules)
	}

	return reqBody, nil
}

func buildRulesetConditions(operation string, inputs map[string]any, target string, isCreate bool) (map[string]any, error) {
	includeRefs, err := extractStrictStringSlice(inputs, operation, "include_refs")
	if err != nil {
		return nil, err
	}
	excludeRefs, err := extractStrictStringSlice(inputs, operation, "exclude_refs")
	if err != nil {
		return nil, err
	}
	excludeRefsOrEmpty := excludeRefs
	if excludeRefsOrEmpty == nil {
		excludeRefsOrEmpty = []string{}
	}

	rawCond, hasCond := inputs["conditions"]
	if hasCond && rawCond != nil {
		condMap, ok := rawCond.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: 'conditions' must be an object, got %T", operation, rawCond)
		}
		condCopy := make(map[string]any, len(condMap)+1)
		for k, v := range condMap {
			condCopy[k] = v
		}
		if _, hasRefName := condCopy["ref_name"]; !hasRefName {
			if len(includeRefs) > 0 {
				condCopy["ref_name"] = map[string]any{
					"include": includeRefs,
					"exclude": excludeRefsOrEmpty,
				}
			} else if len(excludeRefs) > 0 {
				return nil, fmt.Errorf("%s: 'include_refs' is required when 'exclude_refs' is set", operation)
			}
		}
		if len(condCopy) == 0 && isCreate && target != "push" {
			return nil, requiredInputError(operation, "include_refs", inputs, `e.g. ["refs/heads/main"], or provide 'conditions'`)
		}
		if len(condCopy) == 0 {
			return nil, nil
		}
		return condCopy, nil
	}

	if len(includeRefs) > 0 {
		return map[string]any{
			"ref_name": map[string]any{
				"include": includeRefs,
				"exclude": excludeRefsOrEmpty,
			},
		}, nil
	}

	if len(excludeRefs) > 0 {
		return nil, fmt.Errorf("%s: 'include_refs' is required when 'exclude_refs' is set", operation)
	}
	if isCreate && target != "push" {
		return nil, requiredInputError(operation, "include_refs", inputs, `e.g. ["refs/heads/main"], or provide 'conditions'`)
	}
	return nil, nil
}

func parseBypassActors(operation string, rawActors any) ([]map[string]any, error) {
	items, err := normalizeObjectSlice(operation, "bypass_actors", rawActors)
	if err != nil {
		return nil, err
	}
	actors := make([]map[string]any, 0, len(items))
	for i, m := range items {
		rawActorType, hasType := m["actor_type"]
		if !hasType || rawActorType == nil {
			return nil, fmt.Errorf("%s: bypass_actors[%d].actor_type is required", operation, i)
		}
		actorType, ok := rawActorType.(string)
		if !ok {
			return nil, fmt.Errorf("%s: bypass_actors[%d].actor_type must be a string, got %T", operation, i, rawActorType)
		}
		actorType = strings.TrimSpace(actorType)
		switch actorType {
		case "Integration", "OrganizationAdmin", "RepositoryRole", "Team", "User", "DeployKey", "EnterpriseOwner", "EnterpriseRole":
		default:
			return nil, fmt.Errorf("%s: bypass_actors[%d].actor_type %q is invalid", operation, i, actorType)
		}

		actorCopy := make(map[string]any, len(m))
		for k, v := range m {
			actorCopy[k] = v
		}
		actorCopy["actor_type"] = actorType

		if rawActorID, hasID := m["actor_id"]; hasID {
			if rawActorID == nil {
				actorCopy["actor_id"] = nil
			} else {
				actorID, ok := getIntInput(m, "actor_id")
				if !ok || actorID < 1 {
					return nil, fmt.Errorf("%s: bypass_actors[%d].actor_id must be an integer >= 1", operation, i)
				}
				actorCopy["actor_id"] = actorID
			}
		}

		if rawMode, hasMode := m["bypass_mode"]; hasMode && rawMode != nil {
			mode, ok := rawMode.(string)
			if !ok {
				return nil, fmt.Errorf("%s: bypass_actors[%d].bypass_mode must be a string, got %T", operation, i, rawMode)
			}
			mode = strings.TrimSpace(mode)
			switch mode {
			case "always", "pull_request", "exempt":
			default:
				return nil, fmt.Errorf("%s: bypass_actors[%d].bypass_mode %q is invalid: must be one of always, pull_request, exempt", operation, i, mode)
			}
			actorCopy["bypass_mode"] = mode
		}

		actors = append(actors, actorCopy)
	}
	return actors, nil
}

func parseRawRulesetRules(operation string, rawRules any) ([]map[string]any, error) {
	items, err := normalizeObjectSlice(operation, "rules", rawRules)
	if err != nil {
		return nil, err
	}
	rules := make([]map[string]any, 0, len(items))
	for i, m := range items {
		rawType, hasType := m["type"]
		if !hasType || rawType == nil {
			return nil, fmt.Errorf("%s: rules[%d].type is required", operation, i)
		}
		ruleType, ok := rawType.(string)
		if !ok || strings.TrimSpace(ruleType) == "" {
			return nil, fmt.Errorf("%s: rules[%d].type must be a non-empty string", operation, i)
		}
		ruleCopy := make(map[string]any, len(m))
		for k, v := range m {
			ruleCopy[k] = v
		}
		ruleCopy["type"] = strings.TrimSpace(ruleType)

		if rawParams, hasParams := m["parameters"]; hasParams && rawParams != nil {
			params, ok := rawParams.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("%s: rules[%d].parameters must be an object, got %T", operation, i, rawParams)
			}
			ruleCopy["parameters"] = params
		}
		rules = append(rules, ruleCopy)
	}
	return rules, nil
}

func normalizeObjectSlice(operation, field string, raw any) ([]map[string]any, error) {
	switch typed := raw.(type) {
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for i, item := range typed {
			m, ok := item.(map[string]any)
			if !ok || m == nil {
				return nil, fmt.Errorf("%s: %s[%d] must be a non-null object, got %T", operation, field, i, item)
			}
			out = append(out, m)
		}
		return out, nil
	case []map[string]any:
		out := make([]map[string]any, 0, len(typed))
		for i, m := range typed {
			if m == nil {
				return nil, fmt.Errorf("%s: %s[%d] must be a non-null object", operation, field, i)
			}
			out = append(out, m)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%s: '%s' must be an array of objects, got %T", operation, field, raw)
	}
}

func hasConvenienceRuleInputs(inputs map[string]any) bool {
	for _, key := range []string{
		"required_status_checks_contexts",
		"required_approving_review_count",
		"requires_commit_signatures",
		"required_linear_history",
		"allow_force_pushes",
		"allow_deletions",
	} {
		if val, exists := inputs[key]; exists && val != nil {
			return true
		}
	}
	return false
}

func mergeRulesetRules(convRules, rawRules []map[string]any) []map[string]any {
	if len(rawRules) == 0 {
		return convRules
	}
	rawTypes := make(map[string]bool, len(rawRules))
	for _, rr := range rawRules {
		if rt, ok := rr["type"].(string); ok {
			rawTypes[rt] = true
		}
	}
	combined := make([]map[string]any, 0, len(convRules)+len(rawRules))
	for _, cr := range convRules {
		if ct, ok := cr["type"].(string); ok && rawTypes[ct] {
			continue
		}
		combined = append(combined, cr)
	}
	combined = append(combined, rawRules...)
	return combined
}

// buildRulesetRules converts flat input fields into the GitHub Rulesets rules array.
func buildRulesetRules(inputs map[string]any) []map[string]any {
	rules := make([]map[string]any, 0)

	// Required status checks
	if contexts, err := extractStrictStringSlice(inputs, "buildRulesetRules", "required_status_checks_contexts"); err == nil && len(contexts) > 0 {
		checks := make([]map[string]any, 0, len(contexts))
		for _, name := range contexts {
			checks = append(checks, map[string]any{"context": name})
		}
		rules = append(rules, map[string]any{
			"type": "required_status_checks",
			"parameters": map[string]any{
				"required_status_checks":               checks,
				"strict_required_status_checks_policy": true,
			},
		})
	}

	// Pull request reviews
	if approvals, ok := getIntInput(inputs, "required_approving_review_count"); ok && approvals > 0 {
		rules = append(rules, map[string]any{
			"type": "pull_request",
			"parameters": map[string]any{
				"required_approving_review_count":   approvals,
				"dismiss_stale_reviews_on_push":     true,
				"require_code_owner_review":         false,
				"require_last_push_approval":        false,
				"required_review_thread_resolution": true,
			},
		})
	}

	// Required signatures
	if v, ok := getBoolInput(inputs, "requires_commit_signatures"); ok && v {
		rules = append(rules, map[string]any{
			"type": "required_signatures",
		})
	}

	// Required linear history
	if v, ok := getBoolInput(inputs, "required_linear_history"); ok && v {
		rules = append(rules, map[string]any{
			"type": "required_linear_history",
		})
	}

	// Prevent force pushes (non_fast_forward)
	if v, ok := getBoolInput(inputs, "allow_force_pushes"); ok && !v {
		rules = append(rules, map[string]any{
			"type": "non_fast_forward",
		})
	}

	// Prevent deletion
	if v, ok := getBoolInput(inputs, "allow_deletions"); ok && !v {
		rules = append(rules, map[string]any{
			"type": "deletion",
		})
	}

	return rules
}

// ─── Enable Vulnerability Alerts (REST) ──────────────────────────────────────
//
// Vulnerability alerts have no GraphQL mutation — REST only.

func (p *Provider) executeEnableVulnerabilityAlerts(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) (*sdkprovider.Output, error) {
	escapedOwner, err := escapePathSegment("enable_vulnerability_alerts", "owner", owner)
	if err != nil {
		return nil, err
	}
	escapedRepo, err := escapePathSegment("enable_vulnerability_alerts", "repo", repo)
	if err != nil {
		return nil, err
	}
	restURL := fmt.Sprintf("%s/repos/%s/%s/vulnerability-alerts", apiBase, escapedOwner, escapedRepo)
	_, err = p.doRESTRequest(ctx, client, http.MethodPut, restURL, nil)
	if err != nil {
		return nil, err
	}

	return actionOutput("enable_vulnerability_alerts", map[string]any{
		"enabled": true,
	}), nil
}

// ─── Enable Automated Security Fixes (REST) ──────────────────────────────────
//
// Automated security fixes have no GraphQL mutation — REST only.

func (p *Provider) executeEnableAutomatedSecurityFixes(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) (*sdkprovider.Output, error) {
	escapedOwner, err := escapePathSegment("enable_automated_security_fixes", "owner", owner)
	if err != nil {
		return nil, err
	}
	escapedRepo, err := escapePathSegment("enable_automated_security_fixes", "repo", repo)
	if err != nil {
		return nil, err
	}
	restURL := fmt.Sprintf("%s/repos/%s/%s/automated-security-fixes", apiBase, escapedOwner, escapedRepo)
	_, err = p.doRESTRequest(ctx, client, http.MethodPut, restURL, nil)
	if err != nil {
		return nil, err
	}

	return actionOutput("enable_automated_security_fixes", map[string]any{
		"enabled": true,
	}), nil
}

// ─── Enable Private Vulnerability Reporting (REST) ───────────────────────────
//
// Private vulnerability reporting has no GraphQL mutation — REST only.

func (p *Provider) executeEnablePrivateVulnerabilityReporting(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) (*sdkprovider.Output, error) {
	escapedOwner, err := escapePathSegment("enable_private_vulnerability_reporting", "owner", owner)
	if err != nil {
		return nil, err
	}
	escapedRepo, err := escapePathSegment("enable_private_vulnerability_reporting", "repo", repo)
	if err != nil {
		return nil, err
	}
	restURL := fmt.Sprintf("%s/repos/%s/%s/private-vulnerability-reporting", apiBase, escapedOwner, escapedRepo)
	_, err = p.doRESTRequest(ctx, client, http.MethodPut, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("enabling private vulnerability reporting: %w", err)
	}

	return actionOutput("enable_private_vulnerability_reporting", map[string]any{
		"enabled": true,
	}), nil
}

// ─── Update Repository ───────────────────────────────────────────────────────

func (p *Provider) executeUpdateRepo(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	escapedOwner, err := escapePathSegment("update_repo", "owner", owner)
	if err != nil {
		return nil, err
	}
	escapedRepo, err := escapePathSegment("update_repo", "repo", repo)
	if err != nil {
		return nil, err
	}

	reqBody := map[string]any{}

	for _, strKey := range []string{"description", "homepage", "default_branch"} {
		val, err := extractOptionalString(inputs, "update_repo", strKey)
		if err != nil {
			return nil, err
		}
		if val != "" {
			reqBody[strKey] = val
		}
	}

	visibility, err := extractOptionalTrimmedString(inputs, "update_repo", "visibility")
	if err != nil {
		return nil, err
	}
	if visibility != "" {
		vis := strings.ToLower(visibility)
		switch vis {
		case "public", "private", "internal":
		default:
			return nil, fmt.Errorf("update_repo: invalid 'visibility' %q: must be one of public, private, internal", visibility)
		}
		reqBody["visibility"] = vis
	}

	for _, boolKey := range []string{
		"has_issues",
		"has_projects",
		"has_wiki",
		"has_discussions",
		"allow_squash_merge",
		"allow_merge_commit",
		"allow_rebase_merge",
		"allow_auto_merge",
		"allow_update_branch",
		"delete_branch_on_merge",
		"web_commit_signoff_required",
		"archived",
	} {
		v, ok, err := extractOptionalBool(inputs, "update_repo", boolKey)
		if err != nil {
			return nil, err
		}
		if ok {
			reqBody[boolKey] = v
		}
	}

	squashTitle, err := extractOptionalTrimmedString(inputs, "update_repo", "squash_merge_commit_title")
	if err != nil {
		return nil, err
	}
	if squashTitle != "" {
		upperTitle := strings.ToUpper(squashTitle)
		switch upperTitle {
		case "PR_TITLE", "COMMIT_OR_PR_TITLE":
		default:
			return nil, fmt.Errorf("update_repo: invalid 'squash_merge_commit_title' %q: must be one of PR_TITLE, COMMIT_OR_PR_TITLE", squashTitle)
		}
		reqBody["squash_merge_commit_title"] = upperTitle
	}

	squashMessage, err := extractOptionalTrimmedString(inputs, "update_repo", "squash_merge_commit_message")
	if err != nil {
		return nil, err
	}
	if squashMessage != "" {
		upperMessage := strings.ToUpper(squashMessage)
		switch upperMessage {
		case "PR_BODY", "COMMIT_MESSAGES", "BLANK":
		default:
			return nil, fmt.Errorf("update_repo: invalid 'squash_merge_commit_message' %q: must be one of PR_BODY, COMMIT_MESSAGES, BLANK", squashMessage)
		}
		reqBody["squash_merge_commit_message"] = upperMessage
	}

	securityAndAnalysis := map[string]any{}
	if v, ok, err := extractOptionalBool(inputs, "update_repo", "secret_scanning"); err != nil {
		return nil, err
	} else if ok {
		securityAndAnalysis["secret_scanning"] = map[string]any{"status": enabledDisabledStatus(v)}
	}
	if v, ok, err := extractOptionalBool(inputs, "update_repo", "secret_scanning_push_protection"); err != nil {
		return nil, err
	} else if ok {
		securityAndAnalysis["secret_scanning_push_protection"] = map[string]any{"status": enabledDisabledStatus(v)}
	}
	if len(securityAndAnalysis) > 0 {
		reqBody["security_and_analysis"] = securityAndAnalysis
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s", apiBase, escapedOwner, escapedRepo)
	result, err := p.doRESTRequest(ctx, client, http.MethodPatch, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("updating repository: %w", err)
	}
	return actionOutput("update_repo", result), nil
}

func enabledDisabledStatus(enabled bool) string {
	if enabled {
		return "enabled"
	}
	return "disabled"
}

// ─── List Topics ─────────────────────────────────────────────────────────────

func (p *Provider) executeListTopics(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) (*sdkprovider.Output, error) {
	restURL := fmt.Sprintf("%s/repos/%s/%s/topics", apiBase, owner, repo)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing topics: %w", err)
	}
	return readOutput(result), nil
}

// ─── Replace Topics ──────────────────────────────────────────────────────────

func (p *Provider) executeReplaceTopics(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	topics := getStringSliceInput(inputs, "topics")
	if topics == nil {
		topics = []string{}
	}

	reqBody := map[string]any{
		"names": topics,
	}
	restURL := fmt.Sprintf("%s/repos/%s/%s/topics", apiBase, owner, repo)
	result, err := p.doRESTRequest(ctx, client, http.MethodPut, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("replacing topics: %w", err)
	}
	return actionOutput("replace_topics", result), nil
}

// ─── Fork Repository ─────────────────────────────────────────────────────────

func (p *Provider) executeForkRepo(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	reqBody := map[string]any{}
	if org := getStringInput(inputs, "organization"); org != "" {
		reqBody["organization"] = org
	}
	if name := getStringInput(inputs, "name"); name != "" {
		reqBody["name"] = name
	}
	if v, ok := getBoolInput(inputs, "default_branch_only"); ok {
		reqBody["default_branch_only"] = v
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/forks", apiBase, owner, repo)
	result, err := p.doRESTRequest(ctx, client, http.MethodPost, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("forking repository: %w", err)
	}
	return actionOutput("fork_repo", result), nil
}

// ─── Create from Template ────────────────────────────────────────────────────

func (p *Provider) executeCreateFromTemplate(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	newOwner := getStringInput(inputs, "new_owner")
	if newOwner == "" {
		newOwner = owner
	}
	newName := getStringInput(inputs, "new_repo_name")
	if newName == "" {
		return nil, requiredInputError("create_from_template", "new_repo_name", inputs, "")
	}

	reqBody := map[string]any{
		"owner": newOwner,
		"name":  newName,
	}
	if desc := getStringInput(inputs, "description"); desc != "" {
		reqBody["description"] = desc
	}
	if v, ok := getBoolInput(inputs, "include_all_branches"); ok {
		reqBody["include_all_branches"] = v
	}
	if visibility := getStringInput(inputs, "visibility"); visibility != "" {
		reqBody["visibility"] = strings.ToLower(visibility)
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/generate", apiBase, owner, repo)
	result, err := p.doRESTRequest(ctx, client, http.MethodPost, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("creating from template: %w", err)
	}
	return actionOutput("create_from_template", result), nil
}

// ─── List Custom Properties ──────────────────────────────────────────────────

func (p *Provider) executeListCustomProperties(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) (*sdkprovider.Output, error) {
	restURL := fmt.Sprintf("%s/repos/%s/%s/properties/values", apiBase, owner, repo)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing custom properties: %w", err)
	}
	return readOutput(result), nil
}

// ─── Set Custom Properties ───────────────────────────────────────────────────

func (p *Provider) executeSetCustomProperties(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	props := getMapInput(inputs, "properties")
	if len(props) == 0 {
		return nil, requiredInputError("set_custom_properties", "properties", inputs, "map of property_name -> value")
	}

	// Convert flat map to GitHub API format: [{"property_name": "k", "value": "v"}, ...]
	propList := make([]map[string]any, 0, len(props))
	for k, v := range props {
		propList = append(propList, map[string]any{
			"property_name": k,
			"value":         v,
		})
	}
	reqBody := map[string]any{"properties": propList}

	restURL := fmt.Sprintf("%s/repos/%s/%s/properties/values", apiBase, owner, repo)
	result, err := p.doRESTRequest(ctx, client, http.MethodPatch, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("setting custom properties: %w", err)
	}
	return actionOutput("set_custom_properties", result), nil
}

// ─── Create Fork PR (compound) ──────────────────────────────────────────────

// executeCreateForkPR performs a compound fork → sync → branch → commit → PR workflow.
// This replaces the error-prone 4-action chain previously required in solutions.
func (p *Provider) executeCreateForkPR(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	lgr := logr.FromContextOrDiscard(ctx)

	// --- Validate required inputs ---
	forkOrg := getStringInput(inputs, "fork_org")
	if forkOrg == "" {
		return nil, requiredInputError("create_fork_pr", "fork_org", inputs, "organization to fork into")
	}
	// The fork can be given an explicit name at fork time, so that forks of
	// different upstreams that happen to share a name can coexist in one
	// destination org. Everything on the fork side below therefore uses
	// forkRepoName, not repo.
	forkRepoName := getStringInput(inputs, "fork_repo_name")
	if forkRepoName == "" {
		forkRepoName = repo
	}
	branch := getStringInput(inputs, "branch")
	if branch == "" {
		return nil, requiredInputError("create_fork_pr", "branch", inputs, "branch name for the PR")
	}
	message := getStringInput(inputs, "message")
	if message == "" {
		return nil, requiredInputError("create_fork_pr", "message", inputs, "commit message headline")
	}

	additions, deletions, err := parseFileChanges(inputs)
	if err != nil {
		return nil, fmt.Errorf("create_fork_pr: %w", err)
	}
	if len(additions) == 0 && len(deletions) == 0 {
		return nil, fmt.Errorf("create_fork_pr requires at least one 'additions' or 'deletions' entry")
	}

	// Optional inputs with defaults.
	title := getStringInput(inputs, "title")
	if title == "" {
		title = message
	}
	body := getStringInput(inputs, "body")
	base := getStringInput(inputs, "base")
	draft, _ := getBoolInput(inputs, "draft")
	syncFork := true
	if v, ok := getBoolInput(inputs, "sync_fork"); ok {
		syncFork = v
	}
	force, _ := getBoolInput(inputs, "force")

	// --- Step 1: Fetch upstream default branch (for PR base) ---
	lgr.V(1).Info("create_fork_pr: fetching upstream repo info", "owner", owner, "repo", repo)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	upstreamDefaultBranch, upstreamRepoID, err := p.getRepoInfo(ctx, client, apiBase, owner, repo)
	if err != nil {
		return nil, fmt.Errorf("create_fork_pr: fetching upstream repo: %w", err)
	}
	if base == "" {
		base = upstreamDefaultBranch
	}

	// --- Step 2: Fork the repository ---
	lgr.V(1).Info("create_fork_pr: forking repository", "owner", owner, "repo", repo, "fork_org", forkOrg, "fork_repo_name", forkRepoName)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	forkResult, err := p.forkOrGetExisting(ctx, client, apiBase, owner, repo, forkOrg, forkRepoName, base == upstreamDefaultBranch)
	if err != nil {
		return nil, fmt.Errorf("create_fork_pr: fork failed: %w", err)
	}
	forkNodeID, _ := forkResult["node_id"].(string)
	if forkNodeID == "" {
		return nil, fmt.Errorf("create_fork_pr: fork response missing node_id for %s/%s", forkOrg, forkRepoName)
	}

	// GitHub's fork endpoint only applies "name" when it actually creates the
	// fork. If a fork of this upstream already exists in forkOrg under another
	// name, the API returns that existing repository unrenamed -- so trust the
	// name GitHub reports rather than the requested one, otherwise every
	// subsequent fork-side call would target a repository that does not exist
	// and fail as an opaque "fork not ready" timeout.
	if actualName, ok := forkResult["name"].(string); ok && actualName != "" && actualName != forkRepoName {
		lgr.V(1).Info("create_fork_pr: fork exists under a different name; using the existing name",
			"requested", forkRepoName, "actual", actualName)
		forkRepoName = actualName
	}

	// --- Step 3: Wait for fork readiness ---
	lgr.V(1).Info("create_fork_pr: waiting for fork readiness", "fork_org", forkOrg, "repo", forkRepoName)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	headOID, err := p.waitForForkReady(ctx, client, apiBase, forkOrg, forkRepoName, base)
	if err != nil {
		return nil, fmt.Errorf("create_fork_pr: fork not ready: %w", err)
	}

	// --- Step 4: Sync fork with upstream (if enabled) ---
	if syncFork {
		lgr.V(1).Info("create_fork_pr: syncing fork with upstream", "fork_org", forkOrg, "repo", forkRepoName)
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		if syncErr := p.syncForkWithUpstream(ctx, client, apiBase, forkOrg, forkRepoName, base); syncErr != nil {
			// Non-fatal: log and continue (fork may already be up to date or merge-upstream unsupported)
			lgr.V(1).Info("create_fork_pr: sync fork warning (continuing)", "error", syncErr)
		} else {
			// Re-fetch HEAD OID after sync.
			newOID, err := p.getHeadOID(ctx, client, apiBase, forkOrg, forkRepoName, base)
			if err == nil {
				headOID = newOID
			}
		}
	}

	// --- Step 5: Create or force-reset branch on fork ---
	lgr.V(1).Info("create_fork_pr: creating branch on fork", "fork_org", forkOrg, "repo", forkRepoName, "branch", branch, "force", force)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	branchOID, err := p.createOrResetBranch(ctx, client, apiBase, forkOrg, forkRepoName, branch, headOID, force)
	if err != nil {
		return nil, fmt.Errorf("create_fork_pr: branch creation failed: %w", err)
	}

	// --- Step 6: Commit files ---
	lgr.V(1).Info("create_fork_pr: committing files", "fork_org", forkOrg, "repo", forkRepoName, "branch", branch)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	commitOutput, err := p.commitWithRetry(ctx, client, apiBase, forkOrg, forkRepoName, branch, message, branchOID, additions, deletions, inputs)
	if err != nil {
		return nil, fmt.Errorf("create_fork_pr: commit failed (fork: %s/%s): %w", forkOrg, forkRepoName, err)
	}
	var commitResult any
	if dataMap, ok := commitOutput.Data.(map[string]any); ok {
		commitResult = dataMap["result"]
	}

	// --- Step 7: Create cross-repo pull request ---
	lgr.V(1).Info("create_fork_pr: creating pull request", "head", forkOrg+":"+branch, "base", base)
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	prOutput, err := p.createCrossRepoPR(ctx, client, apiBase, upstreamRepoID, forkNodeID, branch, base, title, body, draft)
	if err != nil {
		return nil, fmt.Errorf("create_fork_pr: pull request creation failed: %w", err)
	}

	return actionOutput("create_fork_pr", map[string]any{
		"fork":           forkResult,
		"fork_repo_name": forkRepoName,
		"commit":         commitResult,
		"pull_request":   prOutput,
	}), nil
}

// getRepoInfo fetches the default branch and node ID for a repository.
func (p *Provider) getRepoInfo(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) (defaultBranch, nodeID string, err error) {
	query := `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    id
    defaultBranchRef { name }
  }
}`
	data, err := graphqlDo(ctx, client, apiBase, query, map[string]any{"owner": owner, "name": repo})
	if err != nil {
		return "", "", err
	}
	repoNode, err := extractNodeMap(data, "repository")
	if err != nil {
		return "", "", err
	}
	nodeID, _ = repoNode["id"].(string)
	if nodeID == "" {
		return "", "", fmt.Errorf("repository %s/%s: missing node ID in GraphQL response", owner, repo)
	}
	if branchRef, ok := repoNode["defaultBranchRef"].(map[string]any); ok {
		defaultBranch, _ = branchRef["name"].(string)
	}
	if defaultBranch == "" {
		return "", "", fmt.Errorf("repository %s/%s: could not determine default branch from API response", owner, repo)
	}
	return defaultBranch, nodeID, nil
}

// forkOrGetExisting forks a repo or returns existing fork details on 422.
// forkRepoName is the name the fork should have and must be non-empty (callers
// default it to repo). When it differs from repo it is sent as the REST API's
// optional "name" field to name the new fork, and is used for the fork-side
// lookup in the "already exists" fallback.
func (p *Provider) forkOrGetExisting(ctx context.Context, client *httpc.Client, apiBase, owner, repo, forkOrg, forkRepoName string, defaultBranchOnly bool) (map[string]any, error) {
	reqBody := map[string]any{
		"organization":        forkOrg,
		"default_branch_only": defaultBranchOnly,
	}
	renamed := forkRepoName != repo
	if renamed {
		reqBody["name"] = forkRepoName
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/forks", apiBase, owner, repo)
	result, err := p.doRESTRequest(ctx, client, http.MethodPost, restURL, reqBody)
	if err != nil {
		var re *restError
		if errors.As(err, &re) && re.StatusCode == http.StatusUnprocessableEntity {
			// Fork already exists -- fetch it by the fork's own name.
			getURL := fmt.Sprintf("%s/repos/%s/%s", apiBase, forkOrg, url.PathEscape(forkRepoName))
			existing, getErr := p.doRESTRequest(ctx, client, http.MethodGet, getURL, nil)
			if getErr != nil {
				return nil, fmt.Errorf("fork already exists but failed to fetch: %w", getErr)
			}
			m, ok := existing.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("fork already exists but response for %s/%s is not a JSON object", forkOrg, forkRepoName)
			}
			// Validate that the existing repo is actually a fork of the upstream.
			expected := owner + "/" + repo
			if parent, hasParent := m["parent"].(map[string]any); hasParent {
				parentFullName, _ := parent["full_name"].(string)
				if parentFullName != expected {
					return nil, fmt.Errorf("repo %s/%s exists but is not a fork of %s (parent: %s)", forkOrg, forkRepoName, expected, parentFullName)
				}
			} else if renamed {
				// With a caller-supplied fork name the target repo is not
				// guaranteed to be related to the upstream at all, so an
				// unverifiable parent must not be treated as good enough --
				// committing into the wrong repository is unrecoverable.
				return nil, fmt.Errorf("repo %s/%s exists but its parent could not be verified against %s; refusing to commit to an unverified repository", forkOrg, forkRepoName, expected)
			} else if isFork, _ := m["fork"].(bool); !isFork {
				return nil, fmt.Errorf("repo %s/%s exists but is not a fork", forkOrg, forkRepoName)
			}
			return m, nil
		}
		return nil, err
	}
	m, ok := result.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("fork response for %s/%s is not a JSON object", owner, repo)
	}
	return m, nil
}

// waitForForkReady polls get_head_oid on the fork until the branch is accessible.
func (p *Provider) waitForForkReady(ctx context.Context, client *httpc.Client, apiBase, forkOrg, repo, branch string) (string, error) {
	lgr := logr.FromContextOrDiscard(ctx)

	var lastErr error
	for attempt := range p.forkReadyMaxAttempts {
		if attempt > 0 {
			delay := p.forkReadyBackoff
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", ctx.Err()
			case <-timer.C:
			}
		}

		oid, err := p.getHeadOID(ctx, client, apiBase, forkOrg, repo, branch)
		if err == nil {
			lgr.V(1).Info("fork ready", "attempt", attempt+1, "oid", oid)
			return oid, nil
		}
		lastErr = err
		lgr.V(1).Info("fork not ready yet", "attempt", attempt+1, "error", err)
	}
	return "", fmt.Errorf("fork not ready after %d attempts: %w", p.forkReadyMaxAttempts, lastErr)
}

// branchNotFoundError is returned when a branch (ref) does not exist on the
// repository. It is a typed error so callers can distinguish a missing branch
// (e.g. a first-time state save) from other failures via errors.As.
type branchNotFoundError struct {
	branch string
	owner  string
	repo   string
}

func (e *branchNotFoundError) Error() string {
	return fmt.Sprintf("branch %q not found on %s/%s", e.branch, e.owner, e.repo)
}

// isBranchNotFound reports whether err indicates a missing branch.
func isBranchNotFound(err error) bool {
	var bnf *branchNotFoundError
	return errors.As(err, &bnf)
}

// getHeadOID fetches the HEAD OID for a branch on a repository.
func (p *Provider) getHeadOID(ctx context.Context, client *httpc.Client, apiBase, owner, repo, branch string) (string, error) {
	query := `query($owner: String!, $name: String!, $qualifiedName: String!) {
  repository(owner: $owner, name: $name) {
    ref(qualifiedName: $qualifiedName) {
      target { oid }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "qualifiedName": "refs/heads/" + branch}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return "", err
	}
	ref, err := extractNode(data, "repository.ref")
	if err != nil {
		return "", err
	}
	if ref == nil {
		return "", &branchNotFoundError{branch: branch, owner: owner, repo: repo}
	}
	refMap, ok := ref.(map[string]any)
	if !ok {
		return "", fmt.Errorf("unexpected ref format")
	}
	target, ok := refMap["target"].(map[string]any)
	if !ok {
		return "", fmt.Errorf("unexpected ref target format")
	}
	oid, _ := target["oid"].(string)
	if oid == "" {
		return "", fmt.Errorf("empty OID for branch %q", branch)
	}
	return oid, nil
}

// resolveBaseRefOID resolves a base ref -- a branch name, a tag name, or a
// commit SHA -- to a commit OID suitable for creating a new branch. It tries,
// in order: the ref as a branch (refs/heads/<ref>), as a tag (refs/tags/<ref>,
// peeling annotated tags to their underlying commit), and finally -- when the
// ref is a full 40-character hex SHA -- as a commit object. It returns a
// *branchNotFoundError when the ref cannot be resolved by any of these.
func (p *Provider) resolveBaseRefOID(ctx context.Context, client *httpc.Client, apiBase, owner, repo, ref string) (string, error) {
	query := `query($owner: String!, $name: String!, $branch: String!, $tag: String!) {
  repository(owner: $owner, name: $name) {
    branchRef: ref(qualifiedName: $branch) { target { oid } }
    tagRef: ref(qualifiedName: $tag) {
      target {
        oid
        ... on Tag { target { oid } }
      }
    }
  }
}`
	vars := map[string]any{
		"owner":  owner,
		"name":   repo,
		"branch": "refs/heads/" + ref,
		"tag":    "refs/tags/" + ref,
	}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return "", err
	}

	// Prefer a branch match, then a tag match (peeled to the underlying commit).
	if oid := oidFromRefTarget(data, "repository.branchRef", false); oid != "" {
		return oid, nil
	}
	if oid := oidFromRefTarget(data, "repository.tagRef", true); oid != "" {
		return oid, nil
	}

	// Finally, treat a full 40-character hex SHA as a commit OID and verify it
	// exists in the repository before using it.
	if isFullCommitSHA(ref) {
		oid, err := p.resolveCommitOID(ctx, client, apiBase, owner, repo, ref)
		if err != nil {
			return "", err
		}
		if oid != "" {
			return oid, nil
		}
	}

	return "", &branchNotFoundError{branch: ref, owner: owner, repo: repo}
}

// oidFromRefTarget extracts the commit OID from a resolved ref target at the
// given path. When peelTag is true and the target is an annotated tag (it has a
// nested "target"), the underlying commit OID is returned instead of the tag
// object OID. Returns "" when the ref did not resolve.
func oidFromRefTarget(data map[string]any, path string, peelTag bool) string {
	node, err := extractNode(data, path)
	if err != nil || node == nil {
		return ""
	}
	refMap, ok := node.(map[string]any)
	if !ok {
		return ""
	}
	target, ok := refMap["target"].(map[string]any)
	if !ok {
		return ""
	}
	if peelTag {
		if inner, ok := target["target"].(map[string]any); ok {
			if oid, _ := inner["oid"].(string); oid != "" {
				return oid
			}
		}
	}
	oid, _ := target["oid"].(string)
	return oid
}

// resolveCommitOID verifies that oid refers to an existing commit in the
// repository and returns its OID. It returns "" when the object does not exist
// or is not a commit.
func (p *Provider) resolveCommitOID(ctx context.Context, client *httpc.Client, apiBase, owner, repo, oid string) (string, error) {
	query := `query($owner: String!, $name: String!, $oid: GitObjectID!) {
  repository(owner: $owner, name: $name) {
    object(oid: $oid) {
      __typename
      ... on Commit { oid }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "oid": oid}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return "", err
	}
	obj, err := extractNode(data, "repository.object")
	if err != nil || obj == nil {
		return "", nil
	}
	objMap, ok := obj.(map[string]any)
	if !ok {
		return "", nil
	}
	if t, _ := objMap["__typename"].(string); t != "Commit" {
		return "", nil
	}
	commitOID, _ := objMap["oid"].(string)
	return commitOID, nil
}

// isFullCommitSHA reports whether ref is a full 40-character lowercase-or-upper
// hexadecimal SHA-1 commit identifier.
func isFullCommitSHA(ref string) bool {
	if len(ref) != 40 {
		return false
	}
	for _, r := range ref {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

// syncForkWithUpstream syncs the fork's branch with the upstream using the merge-upstream API.
func (p *Provider) syncForkWithUpstream(ctx context.Context, client *httpc.Client, apiBase, forkOrg, repo, branch string) error {
	restURL := fmt.Sprintf("%s/repos/%s/%s/merge-upstream", apiBase, forkOrg, url.PathEscape(repo))
	reqBody := map[string]any{"branch": branch}
	_, err := p.doRESTRequest(ctx, client, http.MethodPost, restURL, reqBody)
	return err
}

// createOrResetBranch creates a branch on the fork, handling force-reset and already-exists scenarios.
func (p *Provider) createOrResetBranch(ctx context.Context, client *httpc.Client, apiBase, forkOrg, repo, branch, oid string, force bool) (string, error) {
	_, err := p.executeCreateRef(ctx, client, apiBase, forkOrg, repo, "create_branch", "refs/heads/"+branch, oid)
	if err == nil {
		return oid, nil
	}

	// Check if branch already exists (GraphQL returns UNPROCESSABLE or error containing "already exists").
	if !isBranchAlreadyExists(err) {
		return "", err
	}

	if force {
		// Delete and recreate.
		refID, delErr := p.resolveRefID(ctx, client, apiBase, forkOrg, repo, "refs/heads/"+branch)
		if delErr != nil {
			return "", fmt.Errorf("resolving branch for deletion: %w", delErr)
		}
		delMutation := `mutation($input: DeleteRefInput!) { deleteRef(input: $input) { clientMutationId } }`
		if _, delErr = graphqlDo(ctx, client, apiBase, delMutation, map[string]any{"input": map[string]any{"refId": refID}}); delErr != nil {
			return "", fmt.Errorf("deleting branch for force-reset: %w", delErr)
		}
		// Recreate.
		if _, err = p.executeCreateRef(ctx, client, apiBase, forkOrg, repo, "create_branch", "refs/heads/"+branch, oid); err != nil {
			return "", fmt.Errorf("recreating branch after force-delete: %w", err)
		}
		return oid, nil
	}

	// Not forcing -- use existing branch HEAD OID.
	existingOID, err := p.getHeadOID(ctx, client, apiBase, forkOrg, repo, branch)
	if err != nil {
		return "", fmt.Errorf("fetching existing branch OID: %w", err)
	}
	return existingOID, nil
}

// isBranchAlreadyExists checks if an error indicates the ref already exists.
func isBranchAlreadyExists(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "already exists") || strings.Contains(msg, "reference already exists")
}

// commitWithRetry commits with FORBIDDEN retry logic for permission
// propagation. Before any retry it re-reads the branch HEAD: if HEAD no
// longer equals expectedOID, the previous mutation may have already applied,
// so it stops rather than replaying a non-idempotent mutation with a stale
// optimistic lock.
func (p *Provider) commitWithRetry(ctx context.Context, client *httpc.Client, apiBase, owner, repo, branch, message, expectedOID string, additions []fileAddition, deletions []fileDeletion, inputs map[string]any) (*sdkprovider.Output, error) {
	lgr := logr.FromContextOrDiscard(ctx)
	var lastErr error

	for attempt := range p.commitMaxAttempts {
		if attempt > 0 {
			currentOID, headErr := p.getHeadOID(ctx, client, apiBase, owner, repo, branch)
			if headErr != nil {
				return nil, fmt.Errorf("commit outcome is ambiguous after a FORBIDDEN response: could not verify branch %q HEAD before retrying: %w (original error: %w)", branch, headErr, lastErr)
			}
			if currentOID != expectedOID {
				return nil, fmt.Errorf("commit outcome is ambiguous after a FORBIDDEN response: branch %q HEAD moved from %s to %s, so the previous mutation may have already applied; verify the branch before retrying (original error: %w)", branch, expectedOID, currentOID, lastErr)
			}

			delay := time.Duration(attempt) * p.commitRetryBackoff
			lgr.V(1).Info("retrying commit after FORBIDDEN", "attempt", attempt+1, "delay", delay)
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}

		output, err := p.executeCreateCommitGraphQL(ctx, client, apiBase, owner, repo, branch, message, expectedOID, additions, deletions, inputs)
		if err == nil {
			return output, nil
		}
		lastErr = err

		if !isGraphQLForbidden(err) {
			return nil, err
		}
	}
	return nil, lastErr
}

// createCrossRepoPR creates a pull request from a fork branch to the upstream repo.
func (p *Provider) createCrossRepoPR(ctx context.Context, client *httpc.Client, apiBase, upstreamRepoID, forkRepoNodeID, headBranch, baseBranch, title, body string, draft bool) (map[string]any, error) {
	mutInput := map[string]any{
		"repositoryId": upstreamRepoID,
		"title":        title,
		"headRefName":  headBranch,
		"baseRefName":  baseBranch,
	}
	if forkRepoNodeID != "" {
		mutInput["headRepositoryId"] = forkRepoNodeID
	}
	if body != "" {
		mutInput["body"] = body
	}
	if draft {
		mutInput["draft"] = true
	}

	mutation := `mutation($input: CreatePullRequestInput!) {
  createPullRequest(input: $input) {
    pullRequest {
      id
      number
      title
      url
      state
      headRefName
      baseRefName
      isDraft
      createdAt
      author { login }
    }
  }
}`

	data, err := graphqlDo(ctx, client, apiBase, mutation, map[string]any{"input": mutInput})
	if err != nil {
		return nil, err
	}

	pr, err := extractNodeMap(data, "createPullRequest.pullRequest")
	if err != nil {
		return nil, err
	}
	return pr, nil
}
