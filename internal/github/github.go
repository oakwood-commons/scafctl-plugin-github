// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

// Package github implements the GitHub API provider plugin for scafctl.
//
// It supports read operations (repos, files, issues, PRs, releases, branches, tags)
// via the GitHub GraphQL API, write operations (issues, PRs, commits, branches, tags)
// via GraphQL mutations, and release writes via the REST API (no GraphQL mutation exists).
//
// Commit operations use the createCommitOnBranch GraphQL mutation which produces
// GPG-signed commits automatically -- no local key management required.
//
// Authentication is handled via the HostService auth RPC (GetAuthToken for "github" handler).
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/go-logr/logr"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/hashicorp/go-retryablehttp"

	"github.com/oakwood-commons/httpc"

	sdkplugin "github.com/oakwood-commons/scafctl-plugin-sdk/plugin"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
	sdkhelper "github.com/oakwood-commons/scafctl-plugin-sdk/provider/schemahelper"
)

// ProviderName is the registered name for this provider.
const ProviderName = "github"

// version is set at build time via -ldflags.
var version string

// Version returns the build-time version string, or "dev" if unset.
func Version() string {
	if version != "" {
		return version
	}
	return "dev"
}

// defaultAPIBase is the default GitHub API base URL.
const defaultAPIBase = "https://api.github.com"

// Default retry configuration values. These are production defaults that can
// be overridden via WithRetryConfig for testing.
const (
	defaultCommitMaxAttempts    = 5
	defaultCommitRetryBackoff   = 3 * time.Second
	defaultWaitMaxAttempts      = 15
	defaultWaitPollInterval     = 2 * time.Second
	defaultInitRepoMaxRetries   = 3
	defaultInitRepoRetryBackoff = 1 * time.Second
	defaultForkReadyMaxAttempts = 10
	defaultForkReadyBackoff     = 3 * time.Second
)

// allOperations lists every supported operation name for error messages.
var allOperations = []string{
	// Read operations
	"get_repo", "get_file",
	"list_releases", "get_latest_release",
	"list_pull_requests", "get_pull_request",
	"list_issues", "get_issue", "list_issue_comments", "list_issue_timeline",
	"list_branches", "get_branch", "list_tags",
	"list_pr_comments",
	// Search operations (REST)
	"search_repos", "search_code", "search_issues",
	// Review thread & PR review operations
	"list_review_threads", "list_pr_reviews", "reply_to_review_thread", "resolve_review_thread",
	// CI/CD check operations (REST)
	"list_check_runs", "get_workflow_run", "get_job_logs",
	// Commit lookup operations (REST)
	"list_commit_pulls",
	// Issue write operations
	"create_issue", "update_issue", "create_issue_comment",
	// PR write operations
	"create_pull_request", "update_pull_request", "merge_pull_request", "close_pull_request", "request_reviewers",
	// Commit & ref operations
	"create_commit", "get_head_oid",
	"create_branch", "delete_branch", "create_tag", "delete_tag",
	// Release write operations (REST)
	"create_release", "update_release", "delete_release",
	// Repository management operations (GraphQL + REST)
	"create_repo", "update_repo",
	"list_rulesets", "get_ruleset", "create_ruleset", "update_ruleset", "delete_ruleset", "create_or_update_ruleset",
	"enable_vulnerability_alerts", "enable_automated_security_fixes", "enable_private_vulnerability_reporting",
	// Label operations (REST)
	"list_labels", "create_label", "update_label", "delete_label",
	"add_labels_to_issue", "remove_label_from_issue",
	// Milestone operations (REST)
	"list_milestones", "create_milestone", "update_milestone", "delete_milestone",
	// Reaction operations (REST)
	"add_reaction", "list_reactions", "delete_reaction",
	// Collaborator operations (REST)
	"list_collaborators", "add_collaborator", "remove_collaborator",
	// Team operations (REST)
	"list_org_teams", "get_org_team", "list_repo_teams", "add_or_update_repo_team", "remove_repo_team",
	// Webhook operations (REST)
	"list_webhooks", "create_webhook", "update_webhook", "delete_webhook",
	// GitHub Actions operations (REST)
	"dispatch_workflow", "list_workflow_runs", "cancel_workflow_run", "rerun_workflow",
	"get_repo_actions_permissions", "set_repo_actions_permissions",
	"get_org_actions_permissions", "set_org_actions_permissions",
	"get_repo_workflow_permissions", "set_repo_workflow_permissions",
	"get_org_workflow_permissions", "set_org_workflow_permissions",
	"list_repo_variables", "create_or_update_variable", "delete_variable",
	"list_environment_variables", "create_or_update_environment_variable", "delete_environment_variable",
	"list_repo_secrets", "list_environment_secrets",
	"list_environments", "create_or_update_environment", "delete_environment",
	// Repository settings (REST)
	"list_topics", "replace_topics",
	"fork_repo", "create_from_template", "create_fork_pr",
	// Custom properties (REST)
	"list_custom_properties", "set_custom_properties",
	// Organization governance operations (REST)
	"list_org_rulesets", "get_org_ruleset", "create_org_ruleset", "update_org_ruleset", "delete_org_ruleset", "create_or_update_org_ruleset",
	"list_org_variables", "create_or_update_org_variable", "delete_org_variable",
	"list_org_secrets",
	"list_org_custom_properties", "create_or_update_org_custom_property", "delete_org_custom_property",
	// Generic API call (REST)
	"api_call",
	// State operations
	"state_load", "state_save", "state_delete",
}

// readOperations are operations that return data (CapabilityFrom/Transform).
var readOperations = map[string]bool{
	"get_repo": true, "get_file": true,
	"list_releases": true, "get_latest_release": true,
	"list_pull_requests": true, "get_pull_request": true,
	"list_issues": true, "get_issue": true, "list_issue_comments": true, "list_issue_timeline": true,
	"list_branches": true, "get_branch": true, "list_tags": true,
	"get_head_oid":        true,
	"list_pr_comments":    true,
	"search_repos":        true,
	"search_code":         true,
	"search_issues":       true,
	"list_review_threads": true,
	"list_pr_reviews":     true,
	"list_check_runs":     true, "get_workflow_run": true, "get_job_logs": true,
	"list_commit_pulls":             true,
	"list_rulesets":                 true,
	"get_ruleset":                   true,
	"list_labels":                   true,
	"list_milestones":               true,
	"list_reactions":                true,
	"list_collaborators":            true,
	"list_org_teams":                true,
	"get_org_team":                  true,
	"list_repo_teams":               true,
	"list_webhooks":                 true,
	"list_workflow_runs":            true,
	"get_repo_actions_permissions":  true,
	"get_org_actions_permissions":   true,
	"get_repo_workflow_permissions": true,
	"get_org_workflow_permissions":  true,
	"list_repo_variables":           true,
	"list_environment_variables":    true,
	"list_repo_secrets":             true,
	"list_environment_secrets":      true,
	"list_environments":             true,
	"list_topics":                   true,
	"list_custom_properties":        true,
	"list_org_rulesets":             true,
	"get_org_ruleset":               true,
	"list_org_variables":            true,
	"list_org_secrets":              true,
	"list_org_custom_properties":    true,
	"state_load":                    true,
}

// noOwnerRepoOperations are operations that do not require owner or repo up front in execute().
var noOwnerRepoOperations = map[string]bool{
	"create_repo":   true,
	"api_call":      true,
	"search_repos":  true,
	"search_code":   true,
	"search_issues": true,
}

// orgScopedOperations are organization-scoped operations that require owner,
// without requiring repo, up front in execute().
var orgScopedOperations = map[string]bool{
	"list_org_rulesets":                    true,
	"get_org_ruleset":                      true,
	"create_org_ruleset":                   true,
	"update_org_ruleset":                   true,
	"delete_org_ruleset":                   true,
	"create_or_update_org_ruleset":         true,
	"list_org_variables":                   true,
	"create_or_update_org_variable":        true,
	"delete_org_variable":                  true,
	"list_org_secrets":                     true,
	"list_org_custom_properties":           true,
	"create_or_update_org_custom_property": true,
	"delete_org_custom_property":           true,
	"list_org_teams":                       true,
	"get_org_team":                         true,
	"get_org_actions_permissions":          true,
	"set_org_actions_permissions":          true,
	"get_org_workflow_permissions":         true,
	"set_org_workflow_permissions":         true,
}

// Provider implements GitHub API operations as a provider.
type Provider struct {
	descriptor *sdkprovider.Descriptor

	clientMu sync.Mutex
	// client can be overridden for testing via WithClient option.
	client *httpc.Client

	// rulesetLocks serializes per-ruleset read-modify-write updates across concurrent Execute calls.
	rulesetLocks sync.Map

	// allowPrivateIPs is set by ConfigureProvider from host settings.
	allowPrivateIPs bool

	// Retry configuration -- overridable for testing.
	commitMaxAttempts    int
	commitRetryBackoff   time.Duration
	waitMaxAttempts      int
	waitPollInterval     time.Duration
	initRepoMaxRetries   int
	initRepoRetryBackoff time.Duration
	forkReadyMaxAttempts int
	forkReadyBackoff     time.Duration
}

// Option configures a Provider.
type Option func(*Provider)

// WithClient sets a custom httpc.Client (useful for testing).
func WithClient(c *httpc.Client) Option {
	return func(p *Provider) {
		p.client = c
	}
}

// WithRetryConfig overrides the default retry timing (useful for testing).
// Attempt counts are clamped to a minimum of 1; durations are clamped to >= 0.
func WithRetryConfig(commitMaxAttempts int, commitRetryBackoff time.Duration, waitMaxAttempts int, waitPollInterval time.Duration, initRepoMaxRetries int, initRepoRetryBackoff time.Duration) Option {
	return func(p *Provider) {
		p.commitMaxAttempts = max(1, commitMaxAttempts)
		p.commitRetryBackoff = max(0, commitRetryBackoff)
		p.waitMaxAttempts = max(1, waitMaxAttempts)
		p.waitPollInterval = max(0, waitPollInterval)
		p.initRepoMaxRetries = max(1, initRepoMaxRetries)
		p.initRepoRetryBackoff = max(0, initRepoRetryBackoff)
	}
}

// WithForkReadyConfig overrides fork-readiness retry timing (useful for testing).
func WithForkReadyConfig(maxAttempts int, backoff time.Duration) Option {
	return func(p *Provider) {
		p.forkReadyMaxAttempts = max(1, maxAttempts)
		p.forkReadyBackoff = max(0, backoff)
	}
}

// Plugin wraps Provider with the sdkplugin.ProviderPlugin interface.
type Plugin struct {
	provider *Provider
}

// NewPlugin creates a new GitHub provider plugin.
func NewPlugin(opts ...Option) *Plugin {
	return &Plugin{
		provider: newProvider(opts...),
	}
}

// newProvider creates a new GitHub API provider.
func newProvider(opts ...Option) *Provider {
	version, _ := semver.NewVersion("2.1.0")

	p := &Provider{
		commitMaxAttempts:    defaultCommitMaxAttempts,
		commitRetryBackoff:   defaultCommitRetryBackoff,
		waitMaxAttempts:      defaultWaitMaxAttempts,
		waitPollInterval:     defaultWaitPollInterval,
		initRepoMaxRetries:   defaultInitRepoMaxRetries,
		initRepoRetryBackoff: defaultInitRepoRetryBackoff,
		forkReadyMaxAttempts: defaultForkReadyMaxAttempts,
		forkReadyBackoff:     defaultForkReadyBackoff,
		descriptor: &sdkprovider.Descriptor{
			Name:        ProviderName,
			DisplayName: "GitHub API",
			APIVersion:  "v1",
			Version:     version,
			Description: "Interact with GitHub via GraphQL (reads, issues, PRs, review threads, signed commits, branches, tags, " +
				"repos, branch protection) and REST (releases, search, CI check runs, workflow runs, labels, milestones, reactions, " +
				"collaborators, webhooks, Actions workflows, variables, environments, repo settings, tag protection, security settings, " +
				"organization rulesets, organization Actions variables/secrets metadata, and organization custom property schemas). " +
				"Includes a generic api_call operation for arbitrary GitHub REST endpoints. " +
				"Uses the configured GitHub auth handler automatically. " +
				"Commit operations use createCommitOnBranch for GPG-signed multi-file atomic commits.",
			Category: "data",
			Capabilities: []sdkprovider.Capability{
				sdkprovider.CapabilityFrom,
				sdkprovider.CapabilityTransform,
				sdkprovider.CapabilityAction,
				sdkprovider.CapabilityState,
			},
			Schema: buildInputSchema(),
			OutputSchemas: map[sdkprovider.Capability]*jsonschema.Schema{
				sdkprovider.CapabilityFrom: sdkhelper.ObjectSchema(nil, map[string]*jsonschema.Schema{
					"result": sdkhelper.AnyProp("The API response data -- structure varies by operation"),
				}),
				sdkprovider.CapabilityTransform: sdkhelper.ObjectSchema(nil, map[string]*jsonschema.Schema{
					"result": sdkhelper.AnyProp("The API response data -- structure varies by operation"),
				}),
				sdkprovider.CapabilityAction: sdkhelper.ObjectSchema([]string{"success"}, map[string]*jsonschema.Schema{
					"success":   sdkhelper.BoolProp("Whether the operation succeeded"),
					"result":    sdkhelper.AnyProp("The API response data -- structure varies by operation"),
					"operation": sdkhelper.StringProp("The operation that was performed"),
				}),
				sdkprovider.CapabilityState: sdkhelper.ObjectSchema([]string{"success"}, map[string]*jsonschema.Schema{
					"success":    sdkhelper.BoolProp("Whether the state operation succeeded"),
					"found":      sdkhelper.BoolProp("Whether the state file existed (for state_load)"),
					"data":       sdkhelper.AnyProp("The state data (for state_load)"),
					"commit_oid": sdkhelper.StringProp("The OID of the commit created by state_save or state_delete"),
					"pull_request": sdkhelper.ObjectProp("Pull request opened or reused by state_save", nil, map[string]*jsonschema.Schema{
						"number":  sdkhelper.IntProp("Pull request number"),
						"url":     sdkhelper.StringProp("Pull request URL"),
						"created": sdkhelper.BoolProp("True when state_save opened a new pull request, false when it reused an already-open one"),
					}),
				}),
			},
			Examples: buildExamples(),
			Tags:     []string{"github", "api", "data", "graphql", "git"},
			WriteOperations: []string{
				// State mutations
				"state_save", "state_delete",
				// Review thread mutations
				"reply_to_review_thread", "resolve_review_thread",
				// Issue mutations
				"create_issue", "update_issue", "create_issue_comment",
				// PR mutations
				"create_pull_request", "update_pull_request", "merge_pull_request", "close_pull_request", "request_reviewers",
				// Commit & ref mutations
				"create_commit",
				"create_branch", "delete_branch", "create_tag", "delete_tag",
				// Release mutations
				"create_release", "update_release", "delete_release",
				// Repository management
				"create_repo", "update_repo",
				"create_ruleset", "update_ruleset", "delete_ruleset", "create_or_update_ruleset",
				"enable_vulnerability_alerts", "enable_automated_security_fixes", "enable_private_vulnerability_reporting",
				// Label mutations
				"create_label", "update_label", "delete_label",
				"add_labels_to_issue", "remove_label_from_issue",
				// Milestone mutations
				"create_milestone", "update_milestone", "delete_milestone",
				// Reaction mutations
				"add_reaction", "delete_reaction",
				// Collaborator mutations
				"add_collaborator", "remove_collaborator",
				// Team mutations
				"add_or_update_repo_team", "remove_repo_team",
				// Webhook mutations
				"create_webhook", "update_webhook", "delete_webhook",
				// GitHub Actions mutations
				"dispatch_workflow", "cancel_workflow_run", "rerun_workflow",
				"set_repo_actions_permissions", "set_org_actions_permissions",
				"set_repo_workflow_permissions", "set_org_workflow_permissions",
				"create_or_update_variable", "delete_variable",
				"create_or_update_environment_variable", "delete_environment_variable",
				"create_or_update_environment", "delete_environment",
				// Repository settings mutations
				"replace_topics",
				"fork_repo", "create_from_template", "create_fork_pr",
				// Custom properties mutations
				"set_custom_properties",
				// Organization governance mutations
				"create_org_ruleset", "update_org_ruleset", "delete_org_ruleset", "create_or_update_org_ruleset",
				"create_or_update_org_variable", "delete_org_variable",
				"create_or_update_org_custom_property", "delete_org_custom_property",
			},
			SensitiveFields: []string{"webhook_secret", "token"},
			Links: []sdkprovider.Link{
				{Name: "GitHub GraphQL API", URL: "https://docs.github.com/en/graphql"},
				{Name: "GitHub REST API", URL: "https://docs.github.com/en/rest"},
			},
		},
	}

	for _, opt := range opts {
		opt(p)
	}
	if p.client != nil {
		installCrossOriginRedirectStripper(p.client)
	}
	return p
}

// Descriptor returns the provider descriptor.
func (p *Provider) Descriptor() *sdkprovider.Descriptor {
	return p.descriptor
}

// GetProviders returns the list of providers exposed by this plugin.
func (*Plugin) GetProviders(_ context.Context) ([]string, error) {
	return []string{ProviderName}, nil
}

// GetProviderDescriptor returns the descriptor for the named provider.
func (p *Plugin) GetProviderDescriptor(_ context.Context, providerName string) (*sdkprovider.Descriptor, error) {
	if providerName != ProviderName {
		return nil, fmt.Errorf("unknown provider: %s", providerName)
	}
	return p.provider.descriptor, nil
}

// ConfigureProvider accepts host configuration.
func (p *Plugin) ConfigureProvider(_ context.Context, providerName string, cfg sdkplugin.ProviderConfig) error {
	if providerName != ProviderName {
		return fmt.Errorf("unknown provider: %s", providerName)
	}

	var allowPrivateIPs bool
	// Read httpClient settings from host.
	if raw, ok := cfg.Settings["httpClient"]; ok {
		var httpCfg struct {
			AllowPrivateIPs bool `json:"allowPrivateIPs"`
		}
		if err := json.Unmarshal(raw, &httpCfg); err != nil {
			return fmt.Errorf("configuring provider %s: unmarshal httpClient settings: %w", providerName, err)
		}
		allowPrivateIPs = httpCfg.AllowPrivateIPs
	}

	// Reset to defaults so that a reconfiguration call (or one that omits the
	// httpClient block) always produces a consistent result rather than
	// inheriting state from a prior call, and invalidate any cached HTTP client
	// so the next getClient call picks up the newly applied configuration.
	p.provider.clientMu.Lock()
	oldClient := p.provider.client
	p.provider.allowPrivateIPs = allowPrivateIPs
	p.provider.client = nil
	p.provider.clientMu.Unlock()

	if oldClient != nil {
		_ = oldClient.Close()
	}

	return nil
}

// ExecuteProvider performs the GitHub API operation.
func (p *Plugin) ExecuteProvider(ctx context.Context, providerName string, inputs map[string]any) (*sdkprovider.Output, error) {
	if providerName != ProviderName {
		return nil, fmt.Errorf("unknown provider: %s", providerName)
	}
	return p.provider.execute(ctx, inputs)
}

// ExecuteProviderStream returns an error because streaming is not supported.
func (*Plugin) ExecuteProviderStream(_ context.Context, _ string, _ map[string]any, _ func(sdkplugin.StreamChunk)) error {
	return sdkplugin.ErrStreamingNotSupported
}

// DescribeWhatIf returns a human-readable description of what the operation would do.
func (*Plugin) DescribeWhatIf(_ context.Context, providerName string, inputs map[string]any) (string, error) {
	if providerName != ProviderName {
		return "", fmt.Errorf("unknown provider: %s", providerName)
	}
	operation := strings.TrimSpace(getStringInput(inputs, "operation"))
	owner := strings.TrimSpace(getStringInput(inputs, "owner"))
	repo := strings.TrimSpace(getStringInput(inputs, "repo"))
	if orgScopedOperations[operation] {
		repo = ""
	}

	var target string
	switch {
	case owner != "" && repo != "":
		target = owner + "/" + repo
	case owner != "":
		target = owner
	case repo != "":
		target = repo
	}

	if target == "" {
		if operation == "" {
			return "Would perform GitHub operation", nil
		}
		return fmt.Sprintf("Would perform GitHub %s", operation), nil
	}

	// create_fork_pr writes to a fork rather than the named repo, so the
	// destination is the most useful part of a what-if for it.
	if operation == "create_fork_pr" {
		if forkOrg := strings.TrimSpace(getStringInput(inputs, "fork_org")); forkOrg != "" {
			forkRepoName := strings.TrimSpace(getStringInput(inputs, "fork_repo_name"))
			if forkRepoName == "" {
				forkRepoName = repo
			}
			return fmt.Sprintf("Would perform GitHub %s on %s via fork %s/%s", operation, target, forkOrg, forkRepoName), nil
		}
	}
	if operation == "request_reviewers" {
		if num, ok := getIntInput(inputs, "number"); ok && num > 0 {
			return fmt.Sprintf("Would perform GitHub %s on %s#%d", operation, target, num), nil
		}
	}
	return fmt.Sprintf("Would perform GitHub %s on %s", operation, target), nil
}

// ExtractDependencies returns nil (no external dependencies).
func (*Plugin) ExtractDependencies(_ context.Context, _ string, _ map[string]any) ([]string, error) {
	return nil, nil
}

// StopProvider releases any cached HTTP client idle connections.
func (p *Plugin) StopProvider(_ context.Context, providerName string) error {
	if providerName == "" || providerName == ProviderName {
		p.provider.clientMu.Lock()
		oldClient := p.provider.client
		p.provider.client = nil
		p.provider.clientMu.Unlock()
		if oldClient != nil {
			_ = oldClient.Close()
		}
	}
	return nil
}

// getClient returns the provider's httpc client, creating a default one if needed.
// In plugin mode, auth is injected via HostService RPC (GetAuthToken for "github" handler).
// Auth tokens are obtained per-request via req.Context() which carries the fresh
// HostClient injected by the SDK on each ExecuteProvider RPC.
func (p *Provider) getClient() *httpc.Client {
	p.clientMu.Lock()
	defer p.clientMu.Unlock()

	if p.client != nil {
		return p.client
	}
	cfg := httpc.DefaultConfig()
	cfg.EnableCache = false
	if p.allowPrivateIPs {
		cfg.IPPolicy = httpc.AllowAllPrivateIPs()
	}
	cfg.CheckRetry = func(ctx context.Context, resp *http.Response, err error) (bool, error) {
		if isGraphQLMutation(ctx) {
			return false, nil
		}
		return retryablehttp.DefaultRetryPolicy(ctx, resp, err)
	}
	cfg.OnUnauthorized = refreshRequestAuth
	cfg.RequestHooks = append(cfg.RequestHooks, injectRequestAuth)
	p.client = httpc.NewClient(cfg)
	registerHostAuthClient(p.client)
	installCrossOriginRedirectStripper(p.client)
	return p.client
}

// execute runs the requested GitHub API operation.
func (p *Provider) execute(ctx context.Context, inputs map[string]any) (*sdkprovider.Output, error) {
	lgr := logr.FromContextOrDiscard(ctx)

	operation, _ := inputs["operation"].(string)
	lgr.V(1).Info("executing provider", "provider", ProviderName, "operation", operation)

	if operation == "" {
		return nil, fmt.Errorf("%s: 'operation' is required", ProviderName)
	}

	var err error
	ctx, err = withRequestAuthOverride(ctx, inputs)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ProviderName, err)
	}

	if rawPerPage, hasPerPage := inputs["per_page"]; hasPerPage && rawPerPage != nil {
		if pp, ok := getIntInput(inputs, "per_page"); !ok || pp < 1 {
			return nil, fmt.Errorf("%s: %s: 'per_page' must be an integer >= 1", ProviderName, operation)
		}
	}

	if err := validateOperationState(operation, inputs); err != nil {
		return nil, fmt.Errorf("%s: %w", ProviderName, err)
	}

	if isSearchOperation(operation) {
		if _, err := prepareSearchParams(operation, inputs); err != nil {
			return nil, fmt.Errorf("%s: %w", ProviderName, err)
		}
	}

	// Dry-run support: return mock data for write operations
	if dryRun := sdkprovider.DryRunFromContext(ctx); dryRun {
		return executeDryRun(operation)
	}

	owner, _ := inputs["owner"].(string)
	repo, _ := inputs["repo"].(string)
	apiBase, _ := inputs["api_base"].(string)
	if apiBase == "" {
		apiBase = defaultAPIBase
	}
	apiBase = strings.TrimRight(apiBase, "/")

	if err := validateOperationScope(operation, owner, repo); err != nil {
		return nil, err
	}

	client := p.getClient()

	var result *sdkprovider.Output

	switch operation {
	// --- Read operations (GraphQL) ---
	case "get_repo":
		result, err = p.executeGetRepo(ctx, client, apiBase, owner, repo)
	case "get_file":
		result, err = p.executeGetFile(ctx, client, apiBase, owner, repo, inputs)
	case "list_releases":
		result, err = p.executeListReleases(ctx, client, apiBase, owner, repo, inputs)
	case "get_latest_release":
		result, err = p.executeGetLatestRelease(ctx, client, apiBase, owner, repo)
	case "list_pull_requests":
		result, err = p.executeListPullRequests(ctx, client, apiBase, owner, repo, inputs)
	case "get_pull_request":
		result, err = p.executeGetPullRequest(ctx, client, apiBase, owner, repo, inputs)
	case "list_issues":
		result, err = p.executeListIssues(ctx, client, apiBase, owner, repo, inputs)
	case "get_issue":
		result, err = p.executeGetIssue(ctx, client, apiBase, owner, repo, inputs)
	case "list_issue_comments":
		result, err = p.executeListIssueComments(ctx, client, apiBase, owner, repo, inputs)
	case "list_issue_timeline":
		result, err = p.executeListIssueTimeline(ctx, client, apiBase, owner, repo, inputs)
	case "list_pr_comments":
		result, err = p.executeListPRComments(ctx, client, apiBase, owner, repo, inputs)
	case "list_branches":
		result, err = p.executeListBranches(ctx, client, apiBase, owner, repo, inputs)
	case "get_branch":
		result, err = p.executeGetBranch(ctx, client, apiBase, owner, repo, inputs)
	case "list_tags":
		result, err = p.executeListTags(ctx, client, apiBase, owner, repo, inputs)
	case "get_head_oid":
		result, err = p.executeGetHeadOID(ctx, client, apiBase, owner, repo, inputs)

	// --- Search operations (REST) ---
	case "search_repos":
		result, err = p.executeSearchRepos(ctx, client, apiBase, inputs)
	case "search_code":
		result, err = p.executeSearchCode(ctx, client, apiBase, inputs)
	case "search_issues":
		result, err = p.executeSearchIssues(ctx, client, apiBase, inputs)

	// --- Review thread & PR review operations (GraphQL) ---
	case "list_review_threads":
		result, err = p.executeListReviewThreads(ctx, client, apiBase, owner, repo, inputs)
	case "list_pr_reviews":
		result, err = p.executeListPRReviews(ctx, client, apiBase, owner, repo, inputs)
	case "reply_to_review_thread":
		result, err = p.executeReplyToReviewThread(ctx, client, apiBase, owner, repo, inputs)
	case "resolve_review_thread":
		result, err = p.executeResolveReviewThread(ctx, client, apiBase, owner, repo, inputs)

	// --- CI/CD check operations (REST) ---
	case "list_check_runs":
		result, err = p.executeListCheckRuns(ctx, client, apiBase, owner, repo, inputs)
	case "get_workflow_run":
		result, err = p.executeGetWorkflowRun(ctx, client, apiBase, owner, repo, inputs)
	case "get_job_logs":
		result, err = p.executeGetJobLogs(ctx, client, apiBase, owner, repo, inputs)

	// --- Commit lookup operations (REST) ---
	case "list_commit_pulls":
		result, err = p.executeListCommitPulls(ctx, client, apiBase, owner, repo, inputs)

	// --- Issue write operations (GraphQL mutations) ---
	case "create_issue":
		result, err = p.executeCreateIssue(ctx, client, apiBase, owner, repo, inputs)
	case "update_issue":
		result, err = p.executeUpdateIssue(ctx, client, apiBase, owner, repo, inputs)
	case "create_issue_comment":
		result, err = p.executeCreateIssueComment(ctx, client, apiBase, owner, repo, inputs)

	// --- PR write operations (GraphQL + REST) ---
	case "create_pull_request":
		result, err = p.executeCreatePullRequest(ctx, client, apiBase, owner, repo, inputs)
	case "update_pull_request":
		result, err = p.executeUpdatePullRequest(ctx, client, apiBase, owner, repo, inputs)
	case "merge_pull_request":
		result, err = p.executeMergePullRequest(ctx, client, apiBase, owner, repo, inputs)
	case "close_pull_request":
		result, err = p.executeClosePullRequest(ctx, client, apiBase, owner, repo, inputs)
	case "request_reviewers":
		result, err = p.executeRequestReviewers(ctx, client, apiBase, owner, repo, inputs)

	// --- Commit & ref operations (GraphQL mutations) ---
	case "create_commit":
		result, err = p.executeCreateCommit(ctx, client, apiBase, owner, repo, inputs)
	case "create_branch":
		result, err = p.executeCreateBranch(ctx, client, apiBase, owner, repo, inputs)
	case "delete_branch":
		result, err = p.executeDeleteBranch(ctx, client, apiBase, owner, repo, inputs)
	case "create_tag":
		result, err = p.executeCreateTag(ctx, client, apiBase, owner, repo, inputs)
	case "delete_tag":
		result, err = p.executeDeleteTag(ctx, client, apiBase, owner, repo, inputs)

	// --- Release write operations (REST) ---
	case "create_release":
		result, err = p.executeCreateRelease(ctx, client, apiBase, owner, repo, inputs)
	case "update_release":
		result, err = p.executeUpdateRelease(ctx, client, apiBase, owner, repo, inputs)
	case "delete_release":
		result, err = p.executeDeleteRelease(ctx, client, apiBase, owner, repo, inputs)

	// --- Repository management operations (GraphQL + REST) ---
	case "create_repo":
		result, err = p.executeCreateRepo(ctx, client, apiBase, inputs)
	case "update_repo":
		result, err = p.executeUpdateRepo(ctx, client, apiBase, owner, repo, inputs)
	case "list_rulesets":
		result, err = p.executeListRulesets(ctx, client, apiBase, owner, repo, inputs)
	case "get_ruleset":
		result, err = p.executeGetRuleset(ctx, client, apiBase, owner, repo, inputs)
	case "create_ruleset":
		result, err = p.executeCreateRuleset(ctx, client, apiBase, owner, repo, inputs)
	case "update_ruleset":
		result, err = p.executeUpdateRuleset(ctx, client, apiBase, owner, repo, inputs)
	case "delete_ruleset":
		result, err = p.executeDeleteRuleset(ctx, client, apiBase, owner, repo, inputs)
	case "create_or_update_ruleset":
		result, err = p.executeCreateOrUpdateRuleset(ctx, client, apiBase, owner, repo, inputs)
	case "enable_vulnerability_alerts":
		result, err = p.executeEnableVulnerabilityAlerts(ctx, client, apiBase, owner, repo)
	case "enable_automated_security_fixes":
		result, err = p.executeEnableAutomatedSecurityFixes(ctx, client, apiBase, owner, repo)
	case "enable_private_vulnerability_reporting":
		result, err = p.executeEnablePrivateVulnerabilityReporting(ctx, client, apiBase, owner, repo)

	// --- Label operations (REST) ---
	case "list_labels":
		result, err = p.executeListLabels(ctx, client, apiBase, owner, repo, inputs)
	case "create_label":
		result, err = p.executeCreateLabel(ctx, client, apiBase, owner, repo, inputs)
	case "update_label":
		result, err = p.executeUpdateLabel(ctx, client, apiBase, owner, repo, inputs)
	case "delete_label":
		result, err = p.executeDeleteLabel(ctx, client, apiBase, owner, repo, inputs)
	case "add_labels_to_issue":
		result, err = p.executeAddLabelsToIssue(ctx, client, apiBase, owner, repo, inputs)
	case "remove_label_from_issue":
		result, err = p.executeRemoveLabelFromIssue(ctx, client, apiBase, owner, repo, inputs)

	// --- Milestone operations (REST) ---
	case "list_milestones":
		result, err = p.executeListMilestones(ctx, client, apiBase, owner, repo, inputs)
	case "create_milestone":
		result, err = p.executeCreateMilestone(ctx, client, apiBase, owner, repo, inputs)
	case "update_milestone":
		result, err = p.executeUpdateMilestone(ctx, client, apiBase, owner, repo, inputs)
	case "delete_milestone":
		result, err = p.executeDeleteMilestone(ctx, client, apiBase, owner, repo, inputs)

	// --- Reaction operations (REST) ---
	case "add_reaction":
		result, err = p.executeAddReaction(ctx, client, apiBase, owner, repo, inputs)
	case "list_reactions":
		result, err = p.executeListReactions(ctx, client, apiBase, owner, repo, inputs)
	case "delete_reaction":
		result, err = p.executeDeleteReaction(ctx, client, apiBase, owner, repo, inputs)

	// --- Collaborator operations (REST) ---
	case "list_collaborators":
		result, err = p.executeListCollaborators(ctx, client, apiBase, owner, repo, inputs)
	case "add_collaborator":
		result, err = p.executeAddCollaborator(ctx, client, apiBase, owner, repo, inputs)
	case "remove_collaborator":
		result, err = p.executeRemoveCollaborator(ctx, client, apiBase, owner, repo, inputs)

	// --- Team operations (REST) ---
	case "list_org_teams":
		result, err = p.executeListOrgTeams(ctx, client, apiBase, owner, inputs)
	case "get_org_team":
		result, err = p.executeGetOrgTeam(ctx, client, apiBase, owner, inputs)
	case "list_repo_teams":
		result, err = p.executeListRepoTeams(ctx, client, apiBase, owner, repo, inputs)
	case "add_or_update_repo_team":
		result, err = p.executeAddOrUpdateRepoTeam(ctx, client, apiBase, owner, repo, inputs)
	case "remove_repo_team":
		result, err = p.executeRemoveRepoTeam(ctx, client, apiBase, owner, repo, inputs)

	// --- Webhook operations (REST) ---
	case "list_webhooks":
		result, err = p.executeListWebhooks(ctx, client, apiBase, owner, repo, inputs)
	case "create_webhook":
		result, err = p.executeCreateWebhook(ctx, client, apiBase, owner, repo, inputs)
	case "update_webhook":
		result, err = p.executeUpdateWebhook(ctx, client, apiBase, owner, repo, inputs)
	case "delete_webhook":
		result, err = p.executeDeleteWebhook(ctx, client, apiBase, owner, repo, inputs)

	// --- GitHub Actions operations (REST) ---
	case "dispatch_workflow":
		result, err = p.executeDispatchWorkflow(ctx, client, apiBase, owner, repo, inputs)
	case "list_workflow_runs":
		result, err = p.executeListWorkflowRuns(ctx, client, apiBase, owner, repo, inputs)
	case "cancel_workflow_run":
		result, err = p.executeCancelWorkflowRun(ctx, client, apiBase, owner, repo, inputs)
	case "rerun_workflow":
		result, err = p.executeRerunWorkflow(ctx, client, apiBase, owner, repo, inputs)
	case "get_repo_actions_permissions":
		result, err = p.executeGetRepoActionsPermissions(ctx, client, apiBase, owner, repo)
	case "set_repo_actions_permissions":
		result, err = p.executeSetRepoActionsPermissions(ctx, client, apiBase, owner, repo, inputs)
	case "get_org_actions_permissions":
		result, err = p.executeGetOrgActionsPermissions(ctx, client, apiBase, owner)
	case "set_org_actions_permissions":
		result, err = p.executeSetOrgActionsPermissions(ctx, client, apiBase, owner, inputs)
	case "get_repo_workflow_permissions":
		result, err = p.executeGetRepoWorkflowPermissions(ctx, client, apiBase, owner, repo)
	case "set_repo_workflow_permissions":
		result, err = p.executeSetRepoWorkflowPermissions(ctx, client, apiBase, owner, repo, inputs)
	case "get_org_workflow_permissions":
		result, err = p.executeGetOrgWorkflowPermissions(ctx, client, apiBase, owner)
	case "set_org_workflow_permissions":
		result, err = p.executeSetOrgWorkflowPermissions(ctx, client, apiBase, owner, inputs)
	case "list_repo_variables":
		result, err = p.executeListRepoVariables(ctx, client, apiBase, owner, repo, inputs)
	case "create_or_update_variable":
		result, err = p.executeCreateOrUpdateVariable(ctx, client, apiBase, owner, repo, inputs)
	case "delete_variable":
		result, err = p.executeDeleteVariable(ctx, client, apiBase, owner, repo, inputs)
	case "list_environment_variables":
		result, err = p.executeListEnvironmentVariables(ctx, client, apiBase, owner, repo, inputs)
	case "create_or_update_environment_variable":
		result, err = p.executeCreateOrUpdateEnvironmentVariable(ctx, client, apiBase, owner, repo, inputs)
	case "delete_environment_variable":
		result, err = p.executeDeleteEnvironmentVariable(ctx, client, apiBase, owner, repo, inputs)
	case "list_repo_secrets":
		result, err = p.executeListRepoSecrets(ctx, client, apiBase, owner, repo, inputs)
	case "list_environment_secrets":
		result, err = p.executeListEnvironmentSecrets(ctx, client, apiBase, owner, repo, inputs)
	case "list_environments":
		result, err = p.executeListEnvironments(ctx, client, apiBase, owner, repo, inputs)
	case "create_or_update_environment":
		result, err = p.executeCreateOrUpdateEnvironment(ctx, client, apiBase, owner, repo, inputs)
	case "delete_environment":
		result, err = p.executeDeleteEnvironment(ctx, client, apiBase, owner, repo, inputs)

	// --- Repo settings (REST) ---
	case "list_topics":
		result, err = p.executeListTopics(ctx, client, apiBase, owner, repo)
	case "replace_topics":
		result, err = p.executeReplaceTopics(ctx, client, apiBase, owner, repo, inputs)
	case "fork_repo":
		result, err = p.executeForkRepo(ctx, client, apiBase, owner, repo, inputs)
	case "create_fork_pr":
		result, err = p.executeCreateForkPR(ctx, client, apiBase, owner, repo, inputs)
	case "create_from_template":
		result, err = p.executeCreateFromTemplate(ctx, client, apiBase, owner, repo, inputs)

	// --- Custom properties (REST) ---
	case "list_custom_properties":
		result, err = p.executeListCustomProperties(ctx, client, apiBase, owner, repo)
	case "set_custom_properties":
		result, err = p.executeSetCustomProperties(ctx, client, apiBase, owner, repo, inputs)

	// --- Organization governance operations (REST) ---
	case "list_org_rulesets":
		result, err = p.executeListOrgRulesets(ctx, client, apiBase, owner, inputs)
	case "get_org_ruleset":
		result, err = p.executeGetOrgRuleset(ctx, client, apiBase, owner, inputs)
	case "create_org_ruleset":
		result, err = p.executeCreateOrgRuleset(ctx, client, apiBase, owner, inputs)
	case "update_org_ruleset":
		result, err = p.executeUpdateOrgRuleset(ctx, client, apiBase, owner, inputs)
	case "delete_org_ruleset":
		result, err = p.executeDeleteOrgRuleset(ctx, client, apiBase, owner, inputs)
	case "create_or_update_org_ruleset":
		result, err = p.executeCreateOrUpdateOrgRuleset(ctx, client, apiBase, owner, inputs)
	case "list_org_variables":
		result, err = p.executeListOrgVariables(ctx, client, apiBase, owner, inputs)
	case "create_or_update_org_variable":
		result, err = p.executeCreateOrUpdateOrgVariable(ctx, client, apiBase, owner, inputs)
	case "delete_org_variable":
		result, err = p.executeDeleteOrgVariable(ctx, client, apiBase, owner, inputs)
	case "list_org_secrets":
		result, err = p.executeListOrgSecrets(ctx, client, apiBase, owner, inputs)
	case "list_org_custom_properties":
		result, err = p.executeListOrgCustomProperties(ctx, client, apiBase, owner)
	case "create_or_update_org_custom_property":
		result, err = p.executeCreateOrUpdateOrgCustomProperty(ctx, client, apiBase, owner, inputs)
	case "delete_org_custom_property":
		result, err = p.executeDeleteOrgCustomProperty(ctx, client, apiBase, owner, inputs)

	// --- Generic API call (REST) ---
	case "api_call":
		result, err = p.executeAPICall(ctx, client, apiBase, inputs)

	// --- State operations (GraphQL + createCommitOnBranch) ---
	case "state_load":
		result, err = p.executeStateLoad(ctx, client, apiBase, owner, repo, inputs)
	case "state_save":
		result, err = p.executeStateSave(ctx, client, apiBase, owner, repo, inputs)
	case "state_delete":
		result, err = p.executeStateDelete(ctx, client, apiBase, owner, repo, inputs)

	default:
		return nil, fmt.Errorf("%s: unknown operation %q -- supported: %s", ProviderName, operation, strings.Join(allOperations, ", "))
	}

	if err != nil {
		return nil, fmt.Errorf("%s: %w", ProviderName, err)
	}

	lgr.V(1).Info("provider completed", "provider", ProviderName, "operation", operation)
	return result, nil
}

// validateOperationScope enforces the 3-tier owner/repo scope requirement for operation.
func validateOperationScope(operation, owner, repo string) error {
	return validateOperationScopeWithSets(operation, owner, repo, noOwnerRepoOperations, orgScopedOperations)
}

func validateOperationScopeWithSets(operation, owner, repo string, noOwnerRepo, orgScoped map[string]bool) error {
	if noOwnerRepo[operation] {
		return nil
	}
	trimmedOwner := strings.TrimSpace(owner)
	if orgScoped[operation] {
		if trimmedOwner == "" {
			return fmt.Errorf("%s: 'owner' is required for %s operation", ProviderName, operation)
		}
		return nil
	}
	if trimmedOwner == "" || strings.TrimSpace(repo) == "" {
		return fmt.Errorf("%s: 'owner' and 'repo' are required for %s operation", ProviderName, operation)
	}
	return nil
}

// validateOperationState validates operation-specific 'state' values before dry-run
// or network execution so unsupported states (such as 'merged' on non-PR operations)
// fail fast.
func validateOperationState(operation string, inputs map[string]any) error {
	if _, hasState := inputs["state"]; !hasState {
		return nil
	}
	rawState, err := extractOptionalTrimmedString(inputs, operation, "state")
	if err != nil {
		return err
	}
	switch operation {
	case "list_pull_requests":
		_, err = mapPRState(rawState)
	case "list_issues":
		_, err = mapIssueState(rawState)
	case "list_milestones":
		_, err = mapMilestoneListState(rawState)
	case "update_issue":
		if rawState != "" {
			_, err = mapIssueStateForMutation(rawState)
		}
	case "update_pull_request":
		if rawState != "" {
			_, err = mapMutationState(operation, rawState)
		}
	case "create_milestone", "update_milestone":
		if rawState != "" {
			_, err = mapMilestoneMutationState(operation, rawState)
		}
	}
	return err
}

// executeDryRun returns mock output without making API calls.
func executeDryRun(operation string) (*sdkprovider.Output, error) {
	// State operations return state-shaped output.
	switch operation {
	case "state_load":
		return stateOutput(true, false, map[string]any{}), nil
	case "state_save", "state_delete":
		return &sdkprovider.Output{
			Data: map[string]any{
				"success": true,
			},
		}, nil
	}

	if readOperations[operation] {
		return &sdkprovider.Output{
			Data: map[string]any{
				"result": map[string]any{
					"dry_run":   true,
					"operation": operation,
				},
			},
		}, nil
	}
	return &sdkprovider.Output{
		Data: map[string]any{
			"success":   true,
			"operation": operation,
			"result": map[string]any{
				"dry_run": true,
			},
		},
	}, nil
}

// readOutput wraps a result in the standard read output shape.
func readOutput(result any) *sdkprovider.Output {
	return &sdkprovider.Output{
		Data: map[string]any{
			"result": result,
		},
	}
}

// actionOutput wraps a result in the standard action output shape.
func actionOutput(operation string, result any) *sdkprovider.Output {
	return &sdkprovider.Output{
		Data: map[string]any{
			"success":   true,
			"operation": operation,
			"result":    result,
		},
	}
}

// getPerPage extracts the per_page value from inputs, defaulting to 30.
func getPerPage(inputs map[string]any) int {
	if v, ok := getIntInput(inputs, "per_page"); ok && v > 0 {
		return v
	}
	return 30
}

// getStringInput extracts a string from the input map.
func getStringInput(inputs map[string]any, key string) string {
	v, _ := inputs[key].(string)
	return v
}

// getStringInputWithAliases extracts a string from the input map, trying the
// primary key first then falling back to aliases in order.
func getStringInputWithAliases(inputs map[string]any, key string, aliases ...string) string {
	if v := getStringInput(inputs, key); v != "" {
		return v
	}
	for _, alias := range aliases {
		if v := getStringInput(inputs, alias); v != "" {
			return v
		}
	}
	return ""
}

// commonInputKeys are top-level inputs handled by execute before dispatch.
// They are excluded from the "received inputs" list in error messages.
var commonInputKeys = []string{"operation", "owner", "repo", "api_base", "token", "auth_profile"}

// requiredInputError builds an error for a missing required input, listing the
// operation-specific keys the caller provided so the user can spot typos.
func requiredInputError(operation, field string, inputs map[string]any, hint string) error {
	var userKeys []string
	for k := range inputs {
		if !slices.Contains(commonInputKeys, k) {
			userKeys = append(userKeys, k)
		}
	}
	sort.Strings(userKeys)

	msg := fmt.Sprintf("'%s' is required for %s operation", field, operation)
	if len(userKeys) > 0 {
		msg += fmt.Sprintf(" (received inputs: %s)", strings.Join(userKeys, ", "))
	}
	if hint != "" {
		msg += "; " + hint
	}
	return fmt.Errorf("%s", msg)
}

// getMapInput extracts a map[string]any from the input map.
func getMapInput(inputs map[string]any, key string) map[string]any {
	v, ok := inputs[key].(map[string]any)
	if !ok {
		return nil
	}
	return v
}

// getStringSliceInput extracts a string slice from the input map.
func getStringSliceInput(inputs map[string]any, key string) []string {
	v, ok := inputs[key].([]any)
	if !ok {
		return nil
	}
	result := make([]string, 0, len(v))
	for _, item := range v {
		if s, ok := item.(string); ok {
			result = append(result, s)
		}
	}
	return result
}

// getBoolInput extracts a bool from the input map.
func getBoolInput(inputs map[string]any, key string) (bool, bool) {
	v, ok := inputs[key].(bool)
	return v, ok
}

// getIntInput extracts an exact integer from the input map, handling integral float64
// values (from JSON) as well as int/int64/json.Number while rejecting fractional,
// NaN, Inf, or out-of-range values.
func getIntInput(inputs map[string]any, key string) (int, bool) {
	v, ok := inputs[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0, false
		}
		if n < float64(math.MinInt) || n >= -float64(math.MinInt) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		converted := int(n)
		if int64(converted) != n {
			return 0, false
		}
		return converted, true
	case json.Number:
		parsed, err := n.Int64()
		if err != nil {
			return 0, false
		}
		converted := int(parsed)
		if int64(converted) != parsed {
			return 0, false
		}
		return converted, true
	default:
		return 0, false
	}
}

// requirePositiveIntInput validates that a required integer input is present and >= 1.
func requirePositiveIntInput(inputs map[string]any, operation, key string) (int, error) {
	raw, exists := inputs[key]
	if !exists || raw == nil {
		return 0, requiredInputError(operation, key, inputs, "")
	}
	val, ok := getIntInput(inputs, key)
	if !ok || val < 1 {
		return 0, fmt.Errorf("%s: '%s' must be an integer >= 1", operation, key)
	}
	return val, nil
}

// restError is returned when the GitHub REST API responds with an HTTP error status.
type restError struct {
	StatusCode int
	Message    string
}

// Error implements the error interface.
func (e *restError) Error() string {
	return fmt.Sprintf("GitHub API error (HTTP %d): %s", e.StatusCode, e.Message)
}

// doRESTRequest performs an authenticated REST API request and returns the parsed JSON.
func (p *Provider) doRESTRequest(ctx context.Context, client *httpc.Client, method, url string, body any) (any, error) {
	result, _, err := p.doRESTRequestWithHeaders(ctx, client, method, url, body)
	return result, err
}

// doRESTRequestWithHeaders performs an authenticated REST API request and returns
// both the parsed JSON payload and the HTTP response headers.
func (p *Provider) doRESTRequestWithHeaders(ctx context.Context, client *httpc.Client, method, url string, body any) (any, http.Header, error) {
	if client == nil {
		return nil, nil, fmt.Errorf("HTTP client is not initialized")
	}

	var bodyReader io.Reader
	if body != nil {
		bodyBytes, err := json.Marshal(body)
		if err != nil {
			return nil, nil, fmt.Errorf("marshaling request body: %w", err)
		}
		bodyReader = bytes.NewReader(bodyBytes)
	}

	requestCtx, _ := withRequestAuthState(ctx)
	req, err := http.NewRequestWithContext(requestCtx, method, url, bodyReader)
	if err != nil {
		return nil, nil, fmt.Errorf("creating REST request: %w", err)
	}

	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := client.Do(req)
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close() //nolint:errcheck // best-effort close
	}
	if err != nil {
		return nil, nil, fmt.Errorf("REST request failed: %w", redactURLErrorQuery(err))
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("reading REST response: %w", err)
	}

	if resp.StatusCode >= 400 {
		msg := string(respBody)
		var ghErr map[string]any
		if json.Unmarshal(respBody, &ghErr) == nil {
			if m, ok := ghErr["message"].(string); ok {
				msg = m
			}
		}
		re := &restError{StatusCode: resp.StatusCode, Message: msg}
		if shouldAddUnauthenticatedHint(requestCtx, req, resp) {
			return nil, resp.Header, wrapUnauthenticatedHTTPError(resp.StatusCode, re)
		}
		return nil, resp.Header, re
	}

	// Mutating 2xx REST endpoints such as 204 No Content and 201 Created on variable creation may return empty bodies.
	if resp.StatusCode == http.StatusNoContent ||
		(method != http.MethodGet && resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices && len(bytes.TrimSpace(respBody)) == 0) {
		return map[string]any{}, resp.Header, nil
	}

	var result any
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, resp.Header, fmt.Errorf("parsing REST response JSON: %w", err)
	}

	return result, resp.Header, nil
}

// buildInputSchema constructs the JSON Schema for all GitHub provider operations.
func buildInputSchema() *jsonschema.Schema {
	operationEnums := make([]any, len(allOperations))
	for i, op := range allOperations {
		operationEnums[i] = op
	}
	milestoneMin := 1.0
	milestoneMinLen := 1
	milestoneMaxLen := 200
	customPropDefaultMinLen := 1
	customPropDefaultMaxLen := 1000
	customPropDefaultMinItems := 1
	customPropMaxAllowedValues := maxOrgCustomPropertyAllowedValues

	return sdkhelper.ObjectSchema(
		[]string{"operation"},
		map[string]*jsonschema.Schema{
			// --- Common fields ---
			"operation": sdkhelper.StringProp("GitHub API operation to perform",
				sdkhelper.WithEnum(operationEnums...),
				sdkhelper.WithExample("get_repo"),
			),
			"owner": sdkhelper.StringProp("Repository owner or organization login",
				sdkhelper.WithExample("octocat"),
				sdkhelper.WithMaxLength(200),
			),
			"repo": sdkhelper.StringProp("Repository name (required for repository-scoped operations; omitted for organization-scoped and search operations)",
				sdkhelper.WithExample("hello-world"),
				sdkhelper.WithMaxLength(200),
			),
			"api_base": sdkhelper.StringProp("GitHub API base URL. Defaults to https://api.github.com. Set for GitHub Enterprise.",
				sdkhelper.WithDefault(defaultAPIBase),
				sdkhelper.WithFormat("uri"),
			),
			"token": sdkhelper.StringProp("Optional per-step GitHub access token override (mutually exclusive with auth_profile)",
				sdkhelper.WithWriteOnly(),
				sdkhelper.WithMinLength(1),
				sdkhelper.WithMaxLength(1000),
			),
			"auth_profile": sdkhelper.StringProp("Optional per-step GitHub auth profile name override (mutually exclusive with token)",
				sdkhelper.WithMinLength(1),
				sdkhelper.WithMaxLength(200),
			),

			// --- Read operation fields ---
			"path": sdkhelper.StringProp("File path within the repository (for get_file)",
				sdkhelper.WithExample("README.md"),
				sdkhelper.WithMaxLength(1000),
			),
			"ref": sdkhelper.StringProp("Git reference (branch, tag, or commit SHA). Defaults to the repo's default branch.",
				sdkhelper.WithExample("main"),
				sdkhelper.WithMaxLength(200),
			),
			"commit_sha": sdkhelper.StringProp("Commit SHA for list_commit_pulls operation (alias: sha)",
				sdkhelper.WithExample("abc123def456"),
				sdkhelper.WithMaxLength(40),
			),
			"number": sdkhelper.IntProp("Issue or pull request number",
				sdkhelper.WithMinimum(1),
				sdkhelper.WithExample(42),
			),
			"state": sdkhelper.StringProp("State filter or target state (case-insensitive; list operations default to 'open' when omitted, and update operations leave state unchanged when omitted). On list_pull_requests, 'closed' returns unmerged closed pull requests, 'merged' returns merged pull requests, and 'all' returns all states; 'merged' applies only to list_pull_requests.",
				sdkhelper.WithEnum("open", "closed", "merged", "all", "OPEN", "CLOSED", "MERGED", "ALL"),
			),
			"per_page": sdkhelper.IntProp("Number of results per page (max 100; defaults to 30, or 100 for paginated review and timeline operations)",
				sdkhelper.WithMinimum(1),
				sdkhelper.WithMaximum(100),
				sdkhelper.WithDefault(30),
			),

			// --- Search operation fields ---
			"query": sdkhelper.StringProp("GitHub search query string (for search_repos, search_code, search_issues)",
				sdkhelper.WithMinLength(1),
				sdkhelper.WithMaxLength(maxSearchQueryLength),
				sdkhelper.WithExample("org:my-org topic:scafctl"),
			),
			"search_sort": sdkhelper.StringProp("Case-insensitive sort field for search operations (search_repos: stars, forks, help-wanted-issues, updated; search_code: indexed; search_issues: comments, reactions, reactions-+1, reactions--1, reactions-smile, reactions-thinking_face, reactions-heart, reactions-tada, interactions, created, updated)",
				sdkhelper.WithPattern(caseInsensitiveLiteralPattern(allAllowedSearchSortValues()...)),
			),
			"order": sdkhelper.StringProp("Sort direction for search operations (case-insensitive: asc or desc)",
				sdkhelper.WithPattern(caseInsensitiveLiteralPattern("asc", "desc")),
				sdkhelper.WithDefault(defaultSearchOrder),
			),
			"max_results": sdkhelper.IntProp("Maximum total search results to collect across pages (1..1000). Defaults to fetching a single page (per_page).",
				sdkhelper.WithMinimum(1),
				sdkhelper.WithMaximum(maxSearchResultsLimit),
			),

			// --- Issue fields ---
			"title": sdkhelper.StringProp("Title for issue or pull request create/update",
				sdkhelper.WithMaxLength(1000),
			),
			"body": sdkhelper.StringProp("Body text for issue, pull request, release, or comment",
				sdkhelper.WithMaxLength(65536),
			),
			"labels": sdkhelper.ArrayProp("Label names to filter by (for list_issues) or apply (for create_issue, update_issue, add_labels_to_issue)",
				sdkhelper.WithItems(sdkhelper.StringProp("Label name")),
				sdkhelper.WithMaxItems(100),
			),
			"assignees": sdkhelper.ArrayProp("Assignee login usernames (for create_issue and update_issue)",
				sdkhelper.WithItems(sdkhelper.StringProp("Username")),
				sdkhelper.WithMaxItems(10),
			),
			"assignee": sdkhelper.StringProp("Filter issues by assignee username, '*' for any assigned user, or 'none' for unassigned issues (for list_issues)",
				sdkhelper.WithMaxLength(200),
			),
			"milestone": {
				Description: "Filter issues by milestone title, milestone number, '*' for any milestone, or 'none' for issues without a milestone (for list_issues)",
				Types:       []string{"string", "integer"},
				Minimum:     &milestoneMin,
				MinLength:   &milestoneMinLen,
				MaxLength:   &milestoneMaxLen,
			},
			"creator": sdkhelper.StringProp("Filter issues by creator username (for list_issues)",
				sdkhelper.WithMaxLength(200),
			),
			"mentioned": sdkhelper.StringProp("Filter issues mentioning a username (for list_issues)",
				sdkhelper.WithMaxLength(200),
			),
			"since": sdkhelper.StringProp("Filter issues updated at or after an ISO 8601 timestamp (for list_issues)",
				sdkhelper.WithFormat("date-time"),
				sdkhelper.WithMaxLength(100),
			),
			"sort": sdkhelper.StringProp("Sort field for list_issues",
				sdkhelper.WithEnum("created", "updated", "comments", "created_at", "updated_at", "CREATED_AT", "UPDATED_AT", "COMMENTS"),
				sdkhelper.WithDefault("created"),
			),
			"direction": sdkhelper.StringProp("Sort direction for list_issues",
				sdkhelper.WithEnum("asc", "desc", "ASC", "DESC"),
				sdkhelper.WithDefault("desc"),
			),
			"state_reason": sdkhelper.StringProp("Reason for closing an issue (for update_issue with state=closed)",
				sdkhelper.WithEnum("completed", "not_planned", "reopened"),
			),

			// --- Review thread fields ---
			"thread_id":       sdkhelper.StringProp("Review thread node ID (for reply_to_review_thread and resolve_review_thread operations)"),
			"unresolved_only": sdkhelper.BoolProp("Return only unresolved review threads (for list_review_threads)"),

			// --- CI/CD fields ---
			"run_id": sdkhelper.IntProp("Workflow run ID for get_workflow_run",
				sdkhelper.WithMinimum(1),
			),
			"job_id": sdkhelper.IntProp("Workflow job ID for get_job_logs",
				sdkhelper.WithMinimum(1),
			),
			"tail_lines": sdkhelper.IntProp("Number of trailing log lines to return for get_job_logs (0 returns all lines within max_bytes)",
				sdkhelper.WithMinimum(0),
				sdkhelper.WithMaximum(maxJobLogsTailLines),
				sdkhelper.WithDefault(defaultJobLogsTailLines),
			),
			"max_bytes": sdkhelper.IntProp("Maximum trailing log bytes to retain for get_job_logs",
				sdkhelper.WithMinimum(1),
				sdkhelper.WithMaximum(maxJobLogsMaxBytes),
				sdkhelper.WithDefault(defaultJobLogsMaxBytes),
			),

			// --- PR fields ---
			"head": sdkhelper.StringProp("Head branch name for creating or filtering pull requests (list_pull_requests also accepts owner:branch)",
				sdkhelper.WithMaxLength(300),
			),
			"base": sdkhelper.StringProp("Base branch name for creating, updating, or filtering pull requests",
				sdkhelper.WithMaxLength(200),
			),
			"draft": sdkhelper.BoolProp("Whether the pull request is a draft (for create_pull_request and update_pull_request)"),
			"team_reviewers": sdkhelper.ArrayProp("Team slugs to request pull request reviews from (for request_reviewers)",
				sdkhelper.WithItems(sdkhelper.StringProp("Team slug")),
				sdkhelper.WithMaxItems(100),
			),
			"bot_ids": sdkhelper.ArrayProp("Bot GraphQL node IDs (or '@copilot' alias) to request pull request reviews from (for request_reviewers)",
				sdkhelper.WithItems(sdkhelper.StringProp("Bot node ID or alias")),
				sdkhelper.WithMaxItems(100),
			),
			"merge_method": sdkhelper.StringProp("Merge method for merge_pull_request",
				sdkhelper.WithEnum("MERGE", "SQUASH", "REBASE"),
				sdkhelper.WithDefault("MERGE"),
			),
			"commit_title": sdkhelper.StringProp("Commit title for merge_pull_request",
				sdkhelper.WithMaxLength(500),
			),
			"commit_message": sdkhelper.StringProp("Commit message body for merge_pull_request",
				sdkhelper.WithMaxLength(65536),
			),

			// --- Commit fields ---
			"branch": sdkhelper.StringProp("Branch name for commit, branch, or tag operations",
				sdkhelper.WithMaxLength(200),
			),
			"base_ref": sdkhelper.StringProp("Base ref (branch, tag, or commit SHA) to create the state branch from on first save. Defaults to the repository's default branch. Also the default base of state_save's pull_request, where it must be a branch.",
				sdkhelper.WithExample("main"),
				sdkhelper.WithMaxLength(200),
			),
			"message": sdkhelper.StringProp("Commit message headline",
				sdkhelper.WithMaxLength(500),
			),
			"message_body": sdkhelper.StringProp("Commit message body (optional extended description)",
				sdkhelper.WithMaxLength(65536),
			),
			"expected_head_oid": sdkhelper.StringProp("Expected HEAD OID for optimistic locking in create_commit",
				sdkhelper.WithPattern("^[0-9a-f]{40}$"),
			),
			"additions": sdkhelper.ArrayProp("Files to add/update in a commit. Each item: {path, content}",
				sdkhelper.WithItems(sdkhelper.ObjectProp(
					"File addition",
					[]string{"path", "content"},
					map[string]*jsonschema.Schema{
						"path":    sdkhelper.StringProp("File path relative to repository root"),
						"content": sdkhelper.StringProp("File content (plain text, auto-encoded to base64)"),
					},
				)),
				sdkhelper.WithMaxItems(500),
			),
			"deletions": sdkhelper.ArrayProp("File paths to delete in a commit",
				sdkhelper.WithItems(sdkhelper.ObjectProp(
					"File deletion",
					[]string{"path"},
					map[string]*jsonschema.Schema{
						"path": sdkhelper.StringProp("File path relative to repository root"),
					},
				)),
				sdkhelper.WithMaxItems(500),
			),

			// --- Ref fields ---
			"oid": sdkhelper.StringProp("Git object ID (commit SHA) for branch/tag creation",
				sdkhelper.WithPattern("^[0-9a-f]{40}$"),
			),
			"tag": sdkhelper.StringProp("Tag name for create_tag/delete_tag",
				sdkhelper.WithMaxLength(200),
			),

			// --- Release fields (REST) ---
			"tag_name": sdkhelper.StringProp("Tag name for the release",
				sdkhelper.WithMaxLength(200),
			),
			"target_commitish": sdkhelper.StringProp("Commitish value for the release tag (branch or SHA)",
				sdkhelper.WithMaxLength(200),
			),
			"name": sdkhelper.StringProp("Release name/title",
				sdkhelper.WithMaxLength(500),
			),
			"prerelease": sdkhelper.BoolProp("Whether this is a prerelease"),
			"release_id": sdkhelper.IntProp("Release ID for update_release/delete_release",
				sdkhelper.WithMinimum(1),
			),

			// --- Repo management fields ---
			"description": sdkhelper.StringProp("Repository or resource description",
				sdkhelper.WithMaxLength(1000),
			),
			"visibility": sdkhelper.StringProp("Repository visibility for create_repo, update_repo, and create_from_template (create_repo defaults to private when omitted; update_repo leaves visibility unchanged when omitted)",
				sdkhelper.WithEnum("public", "private", "internal", "PUBLIC", "PRIVATE", "INTERNAL"),
			),
			"auto_init":    sdkhelper.BoolProp("Initialize repo with a README (uses REST API; GraphQL lacks auto_init support). Note: auto_init and REST Contents API commits are unsigned with personal or OAuth tokens, and GraphQL createCommitOnBranch requires an existing branch HEAD OID; in organizations requiring signed commits, authenticate with a GitHub App installation token, configure a ruleset bypass actor, or set auto_init: false."),
			"ruleset_id":   rulesetIDSchema(),
			"ruleset_name": sdkhelper.StringProp("Name for the ruleset", sdkhelper.WithMaxLength(200)),
			"target": sdkhelper.StringProp("Ruleset target type (create operations default to branch when omitted; update operations leave target unchanged when omitted)",
				sdkhelper.WithEnum("branch", "tag", "push"),
			),
			"enforcement": sdkhelper.StringProp("Ruleset enforcement level (create operations default to active when omitted; update operations leave enforcement unchanged when omitted)",
				sdkhelper.WithEnum("active", "disabled", "evaluate"),
			),
			"conditions":    rulesetConditionsSchema(),
			"bypass_actors": rulesetBypassActorsSchema(),
			"rules":         rulesetRulesSchema(),
			"include_refs": sdkhelper.ArrayProp("Ref patterns to include",
				sdkhelper.WithItems(sdkhelper.StringProp("Ref pattern")),
				sdkhelper.WithMaxItems(100),
			),
			"exclude_refs": sdkhelper.ArrayProp("Ref patterns to exclude",
				sdkhelper.WithItems(sdkhelper.StringProp("Ref pattern")),
				sdkhelper.WithMaxItems(100),
			),
			"required_status_checks_contexts": sdkhelper.ArrayProp("Required status check context names",
				sdkhelper.WithItems(sdkhelper.StringProp("Context name")),
				sdkhelper.WithMaxItems(50),
			),
			"required_approving_review_count": sdkhelper.IntProp("Minimum approving reviews required",
				sdkhelper.WithMinimum(0),
				sdkhelper.WithMaximum(maxApprovingReviewCount),
			),
			"required_linear_history":    sdkhelper.BoolProp("Require linear commit history"),
			"allow_force_pushes":         sdkhelper.BoolProp("Allow force pushes to matching refs"),
			"allow_deletions":            sdkhelper.BoolProp("Allow deletion of matching refs"),
			"requires_commit_signatures": sdkhelper.BoolProp("Require signed commits"),

			// --- Label fields ---
			"label_name":        sdkhelper.StringProp("Label name for create/update/delete label operations", sdkhelper.WithMaxLength(200)),
			"new_label_name":    sdkhelper.StringProp("New name when renaming a label (update_label)", sdkhelper.WithMaxLength(200)),
			"color":             sdkhelper.StringProp("Hex color code for labels (without #)", sdkhelper.WithPattern("^[0-9a-fA-F]{6}$"), sdkhelper.WithExample("00ff00")),
			"label_description": sdkhelper.StringProp("Description for a label", sdkhelper.WithMaxLength(1000)),
			"upsert":            sdkhelper.BoolProp("Update existing label via PATCH when creation returns HTTP 422 (for create_label)", sdkhelper.WithDefault(false)),

			// --- Milestone fields ---
			"milestone_number": sdkhelper.IntProp("Milestone number for update/delete operations", sdkhelper.WithMinimum(1)),
			"due_on":           sdkhelper.StringProp("Due date for milestone (ISO 8601: YYYY-MM-DDTHH:MM:SSZ)", sdkhelper.WithFormat("date-time")),

			// --- Reaction fields ---
			"reaction_content": sdkhelper.StringProp("Reaction emoji to add",
				sdkhelper.WithEnum("+1", "-1", "laugh", "confused", "heart", "hooray", "rocket", "eyes"),
			),
			"reaction_subject": sdkhelper.StringProp("Subject type for the reaction",
				sdkhelper.WithEnum("issue", "pull_request", "issue_comment"),
				sdkhelper.WithDefault("issue"),
			),
			"reaction_id": sdkhelper.IntProp("Reaction ID for delete_reaction", sdkhelper.WithMinimum(1)),
			"comment_id":  sdkhelper.IntProp("Comment ID for reaction/comment operations", sdkhelper.WithMinimum(1)),

			// --- Collaborator & Team fields ---
			"username":   sdkhelper.StringProp("GitHub username for collaborator operations", sdkhelper.WithMaxLength(200)),
			"permission": sdkhelper.StringProp("Permission level for collaborator or repository team operations", sdkhelper.WithEnum("pull", "triage", "push", "maintain", "admin")),
			"team_slug":  sdkhelper.StringProp("Team slug for team operations (e.g. platform-team)", sdkhelper.WithMaxLength(200)),
			"team_org":   sdkhelper.StringProp("Organization owning the team for cross-org team operations (defaults to owner)", sdkhelper.WithMaxLength(200)),

			// --- Webhook fields ---
			"webhook_url": sdkhelper.StringProp("Payload URL for the webhook", sdkhelper.WithFormat("uri")),
			"webhook_events": sdkhelper.ArrayProp("Events that trigger the webhook",
				sdkhelper.WithItems(sdkhelper.StringProp("Event name")),
				sdkhelper.WithMaxItems(50),
			),
			"webhook_content_type": sdkhelper.StringProp("Content type for webhook payloads",
				sdkhelper.WithEnum("json", "form"),
				sdkhelper.WithDefault("json"),
			),
			"webhook_secret": sdkhelper.StringProp("Secret for webhook signature verification"),
			"webhook_active": sdkhelper.BoolProp("Whether the webhook is active"),
			"hook_id":        sdkhelper.IntProp("Webhook ID for update/delete operations", sdkhelper.WithMinimum(1)),

			// --- GitHub Actions fields ---
			"workflow_id":     sdkhelper.StringProp("Workflow file name or ID (e.g. ci.yml or numeric ID)", sdkhelper.WithExample("ci.yml")),
			"workflow_inputs": sdkhelper.ObjectProp("Input parameters for workflow dispatch", nil, nil),
			"workflow_status": sdkhelper.StringProp("Filter workflow runs by status",
				sdkhelper.WithEnum("completed", "action_required", "cancelled", "failure", "neutral",
					"skipped", "stale", "success", "timed_out", "in_progress", "queued", "requested", "waiting"),
			),
			"actions_enabled": sdkhelper.BoolProp("Enable or disable GitHub Actions (required for set_repo_actions_permissions; maps true->'all' and false->'none' on set_org_actions_permissions when enabled_repositories is omitted)"),
			"enabled_repositories": sdkhelper.StringProp("Repositories allowed to run GitHub Actions in an organization (for set_org_actions_permissions)",
				sdkhelper.WithEnum("all", "none", "selected"),
			),
			"allowed_actions": sdkhelper.StringProp("Allowed actions and reusable workflows policy (for set_repo_actions_permissions and set_org_actions_permissions)",
				sdkhelper.WithEnum("all", "local_only", "selected"),
			),
			"sha_pinning_required": sdkhelper.BoolProp("Require actions to be pinned to a full-length commit SHA (for set_repo_actions_permissions and set_org_actions_permissions)"),
			"github_owned_allowed": sdkhelper.BoolProp("Allow GitHub-owned actions when allowed_actions is 'selected'"),
			"verified_allowed":     sdkhelper.BoolProp("Allow actions from verified creators when allowed_actions is 'selected'"),
			"patterns_allowed": sdkhelper.ArrayProp("Allowed action/workflow patterns (e.g. 'org/action@*') when allowed_actions is 'selected'",
				sdkhelper.WithItems(sdkhelper.StringProp("Action or reusable workflow pattern")),
				sdkhelper.WithMaxItems(100),
			),
			"default_workflow_permissions": sdkhelper.StringProp("Default GITHUB_TOKEN permission level for workflows (for set_repo_workflow_permissions and set_org_workflow_permissions)",
				sdkhelper.WithEnum("read", "write"),
			),
			"can_approve_pull_request_reviews": sdkhelper.BoolProp("Allow GitHub Actions to create and approve pull requests (for set_repo_workflow_permissions and set_org_workflow_permissions)"),

			// --- Variable fields ---
			"variable_name":  sdkhelper.StringProp("Repository, environment, or organization Actions variable name", sdkhelper.WithMaxLength(200)),
			"variable_value": sdkhelper.StringProp("Repository, environment, or organization Actions variable value", sdkhelper.WithMaxLength(65536)),
			"variable_visibility": sdkhelper.StringProp("Visibility for an organization Actions variable (create defaults to private when omitted; update leaves visibility unchanged when omitted)",
				sdkhelper.WithEnum("all", "private", "selected"),
			),
			"selected_repository_ids": sdkhelper.ArrayProp("Repository IDs allowed to access an organization Actions variable when variable_visibility is 'selected'",
				sdkhelper.WithItems(sdkhelper.IntProp("Repository ID", sdkhelper.WithMinimum(1))),
				sdkhelper.WithMinItems(1),
				sdkhelper.WithMaxItems(1000),
			),

			// --- Environment fields ---
			"environment_name":    sdkhelper.StringProp("Deployment environment name", sdkhelper.WithMaxLength(255)),
			"wait_timer":          sdkhelper.IntProp("Wait timer in minutes before deployments proceed", sdkhelper.WithMinimum(0), sdkhelper.WithMaximum(maxEnvironmentWaitTimer)),
			"prevent_self_review": sdkhelper.BoolProp("Prevent users from approving deployments they triggered (for create_or_update_environment)"),
			"deployment_branch_policy": {
				Description: "Deployment branch policy for create_or_update_environment ({protected_branches: bool, custom_branch_policies: bool}, or null to clear branch restrictions)",
				Types:       []string{"object", "null"},
				Required:    []string{"protected_branches", "custom_branch_policies"},
				Properties: map[string]*jsonschema.Schema{
					"protected_branches":     sdkhelper.BoolProp("Restrict deployments to branches matching branch protection rules"),
					"custom_branch_policies": sdkhelper.BoolProp("Restrict deployments to branches matching custom deployment branch policies"),
				},
				AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
			},
			"reviewers": sdkhelper.ArrayProp("Reviewer usernames or '@copilot' alias (for request_reviewers), or required reviewer objects (for create_or_update_environment)",
				sdkhelper.WithItems(&jsonschema.Schema{
					Description: "Reviewer username or '@copilot' alias string (for request_reviewers), or reviewer object (for create_or_update_environment)",
					Types:       []string{"string", "object"},
				}),
				sdkhelper.WithMaxItems(100),
			),

			// --- Repo settings fields ---
			"homepage":                    sdkhelper.StringProp("Repository homepage URL", sdkhelper.WithFormat("uri")),
			"default_branch":              sdkhelper.StringProp("Default branch name", sdkhelper.WithMaxLength(200)),
			"has_issues":                  sdkhelper.BoolProp("Enable issues feature"),
			"has_projects":                sdkhelper.BoolProp("Enable projects feature"),
			"has_wiki":                    sdkhelper.BoolProp("Enable wiki feature"),
			"has_discussions":             sdkhelper.BoolProp("Enable discussions feature"),
			"allow_squash_merge":          sdkhelper.BoolProp("Allow squash merging"),
			"allow_merge_commit":          sdkhelper.BoolProp("Allow merge commits"),
			"allow_rebase_merge":          sdkhelper.BoolProp("Allow rebase merging"),
			"allow_auto_merge":            sdkhelper.BoolProp("Allow auto-merge on pull requests"),
			"allow_update_branch":         sdkhelper.BoolProp("Suggest updating pull request branches"),
			"delete_branch_on_merge":      sdkhelper.BoolProp("Automatically delete head branches after merge"),
			"web_commit_signoff_required": sdkhelper.BoolProp("Require contributors to sign off on web-based commits"),
			"squash_merge_commit_title": sdkhelper.StringProp("Default commit title for squash merges",
				sdkhelper.WithEnum("PR_TITLE", "COMMIT_OR_PR_TITLE"),
			),
			"squash_merge_commit_message": sdkhelper.StringProp("Default commit message for squash merges",
				sdkhelper.WithEnum("PR_BODY", "COMMIT_MESSAGES", "BLANK"),
			),
			"secret_scanning":                 sdkhelper.BoolProp("Enable or disable secret scanning (update_repo)"),
			"secret_scanning_push_protection": sdkhelper.BoolProp("Enable or disable secret scanning push protection (update_repo)"),
			"archived":                        sdkhelper.BoolProp("Archive the repository"),
			"topics": sdkhelper.ArrayProp("Repository topics/tags",
				sdkhelper.WithItems(sdkhelper.StringProp("Topic name")),
				sdkhelper.WithMaxItems(20),
			),
			"organization":         sdkhelper.StringProp("Organization to fork into (fork_repo)", sdkhelper.WithMaxLength(200)),
			"default_branch_only":  sdkhelper.BoolProp("Fork only the default branch"),
			"new_repo_name":        sdkhelper.StringProp("Name for new repository (create_from_template)", sdkhelper.WithMaxLength(200)),
			"new_owner":            sdkhelper.StringProp("Owner for new repository (create_from_template)", sdkhelper.WithMaxLength(200)),
			"include_all_branches": sdkhelper.BoolProp("Include all branches when creating from template"),

			// --- create_fork_pr compound operation fields ---
			"fork_org": sdkhelper.StringProp("Organization to fork into (for create_fork_pr)", sdkhelper.WithMaxLength(200)),
			"fork_repo_name": sdkhelper.StringProp("Name for the forked repository (create_fork_pr). Defaults to the upstream repo name. If a fork of the upstream already exists in fork_org under a different name, that existing name is used instead.",
				sdkhelper.WithPattern(`^[A-Za-z0-9._-]+$`),
				sdkhelper.WithMaxLength(100),
				sdkhelper.WithExample("upstream-repo-my-app"),
			),
			"force":     sdkhelper.BoolProp("Delete and recreate the branch if it already exists (create_fork_pr)"),
			"sync_fork": sdkhelper.BoolProp("Sync the fork's base branch with upstream before branching (create_fork_pr, default true)"),

			// --- Custom properties fields ---
			"properties": sdkhelper.ObjectProp("Custom properties to set (key-value map)", nil, nil),
			"property_name": sdkhelper.StringProp("Organization custom property schema name",
				sdkhelper.WithMinLength(1),
				sdkhelper.WithMaxLength(200),
			),
			"value_type": sdkhelper.StringProp("Value type for an organization custom property schema",
				sdkhelper.WithEnum("string", "single_select", "multi_select", "true_false", "url"),
			),
			"required": sdkhelper.BoolProp("Whether an organization custom property is required on repositories"),
			"default_value": {
				Description: "Default value for an organization custom property (string for string, url, true_false, or single_select; array of strings for multi_select; null to clear an existing default)",
				Types:       []string{"string", "array", "null"},
				MinLength:   &customPropDefaultMinLen,
				MaxLength:   &customPropDefaultMaxLen,
				Items:       sdkhelper.StringProp("Default option value", sdkhelper.WithMinLength(1), sdkhelper.WithMaxLength(200)),
				MinItems:    &customPropDefaultMinItems,
				MaxItems:    &customPropMaxAllowedValues,
			},
			"allowed_values": sdkhelper.ArrayProp("Allowed option values for single_select or multi_select organization custom properties",
				sdkhelper.WithItems(sdkhelper.StringProp("Allowed option value", sdkhelper.WithMinLength(1), sdkhelper.WithMaxLength(200))),
				sdkhelper.WithMinItems(1),
				sdkhelper.WithMaxItems(customPropMaxAllowedValues),
			),
			"values_editable_by": sdkhelper.StringProp("Who may edit values of an organization custom property (leaves setting unchanged when omitted)",
				sdkhelper.WithEnum("org_actors", "org_and_repo_actors"),
			),

			// --- Generic API call fields ---
			"endpoint": sdkhelper.StringProp("Relative API path for api_call. Must start with /.",
				sdkhelper.WithExample("/repos/octocat/hello-world/labels"),
				sdkhelper.WithMaxLength(2000),
			),
			"method": sdkhelper.StringProp("HTTP method for api_call",
				sdkhelper.WithEnum("GET", "POST", "PUT", "PATCH", "DELETE"),
				sdkhelper.WithDefault("GET"),
			),
			"query_params": sdkhelper.ObjectProp("Query parameters for api_call", nil, nil),
			"request_body": sdkhelper.ObjectProp("Request body (JSON object) for api_call POST/PUT/PATCH", nil, nil),

			// --- State operation fields ---
			"data": sdkhelper.AnyProp("State data to persist (for state_save)"),
			"pull_request": sdkhelper.ObjectProp(
				"Open (or reuse) a pull request for the state branch after state_save commits. Not supported when state_save has to initialize an empty repository.",
				[]string{"title"},
				map[string]*jsonschema.Schema{
					"title": sdkhelper.StringProp("Pull request title",
						sdkhelper.WithMaxLength(1000),
					),
					"body": sdkhelper.StringProp("Pull request body",
						sdkhelper.WithMaxLength(65536),
					),
					"base": sdkhelper.StringProp("Branch the pull request targets; must differ from branch. Defaults to base_ref, else the repository's default branch.",
						sdkhelper.WithMaxLength(200),
					),
					"draft": sdkhelper.BoolProp("Whether to open the pull request as a draft (default false)"),
				},
			),
		},
	)
}

// buildExamples provides configuration examples.
func buildExamples() []sdkprovider.Example {
	return []sdkprovider.Example{
		{
			Name:        "Get repository info",
			Description: "Fetch metadata for a GitHub repository",
			YAML: `operation: get_repo
owner: octocat
repo: hello-world`,
		},
		{
			Name:        "Get file content",
			Description: "Retrieve a file from a repository at a specific branch",
			YAML: `operation: get_file
owner: octocat
repo: hello-world
path: README.md
ref: main`,
		},
		{
			Name:        "Search repositories",
			Description: "Search GitHub repositories using GitHub search syntax",
			YAML: `operation: search_repos
query: "org:my-org topic:scafctl"
search_sort: updated
order: desc
max_results: 50`,
		},
		{
			Name:        "Create a signed commit",
			Description: "Atomically commit multiple files with GPG signing",
			YAML: `operation: create_commit
owner: my-org
repo: my-repo
branch: feature-branch
message: "feat: add scaffolded files"
expected_head_oid: abc123def456
additions:
  - path: src/main.go
    content: "package main\n\nfunc main() {}\n"`,
		},
		{
			Name:        "Create an issue",
			Description: "Create a new issue in a repository",
			YAML: `operation: create_issue
owner: my-org
repo: my-repo
title: "Bug: something is broken"
body: "Steps to reproduce..."
labels:
  - bug`,
		},
		{
			Name:        "List pull requests for a branch",
			Description: "List open pull requests filtered by head and base branch",
			YAML: `operation: list_pull_requests
owner: my-org
repo: my-repo
state: open
head: feat/add-config
base: main`,
		},
		{
			Name:        "List filtered issues",
			Description: "List open issues filtered server-side by label, assignee, and sort order",
			YAML: `operation: list_issues
owner: my-org
repo: my-repo
state: open
labels:
  - bug
assignee: octocat
sort: updated
direction: desc`,
		},
		{
			Name:        "Generic API call",
			Description: "Call any GitHub REST endpoint",
			YAML: `operation: api_call
endpoint: /repos/my-org/my-repo/labels
method: GET`,
		},
		{
			Name:        "Fork, commit, and open a PR",
			Description: "Compound workflow: fork upstream (optionally under a different name), branch, commit, and open a cross-repo PR",
			YAML: `operation: create_fork_pr
owner: upstream-org
repo: upstream-repo
fork_org: my-fork-org
fork_repo_name: upstream-repo-my-app
branch: feat/add-config
message: "feat: add config"
additions:
  - path: config.yaml
    content: "key: value\n"`,
		},
		{
			Name:        "Load state from GitHub",
			Description: "Load persisted state from a JSON file in a repository",
			YAML: `operation: state_load
owner: my-org
repo: my-state-repo
path: state/my-app.json
ref: main`,
		},
		{
			Name:        "Save state to GitHub",
			Description: "Persist state data as a JSON file via a signed commit",
			YAML: `operation: state_save
owner: my-org
repo: my-state-repo
path: state/my-app.json
branch: main
data:
  app_name: my-app
  last_run: "2025-01-01T00:00:00Z"`,
		},
		{
			Name:        "List pull request reviews",
			Description: "Fetch paginated review submissions and commit OIDs for a pull request",
			YAML: `operation: list_pr_reviews
owner: my-org
repo: my-repo
number: 42`,
		},
		{
			Name:        "List issue or pull request timeline events",
			Description: "Fetch paginated timeline events for an issue or pull request",
			YAML: `operation: list_issue_timeline
owner: my-org
repo: my-repo
number: 42`,
		},
		{
			Name:        "Request pull request reviewers",
			Description: "Request human, team, and Copilot reviewers on an open pull request",
			YAML: `operation: request_reviewers
owner: my-org
repo: my-repo
number: 42
reviewers:
  - octocat
  - "@copilot"
team_reviewers:
  - platform-reviewers`,
		},
		{
			Name:        "Fetch failed job logs with per-step auth profile",
			Description: "Retrieve bounded trailing log lines from a GitHub Actions job using a named auth profile",
			YAML: `operation: get_job_logs
owner: work-org
repo: service-repo
job_id: 123456789
tail_lines: 200
auth_profile: secondary`,
		},
		{
			Name:        "Update repository governance and security settings",
			Description: "Update visibility, discussions, merge queue, squash formatting, and secret scanning settings",
			YAML: `operation: update_repo
owner: my-org
repo: my-repo
visibility: internal
has_discussions: true
allow_auto_merge: true
squash_merge_commit_title: PR_TITLE
squash_merge_commit_message: PR_BODY
secret_scanning: true
secret_scanning_push_protection: true`,
		},
		{
			Name:        "Create or update a repository ruleset",
			Description: "Idempotently create or update a repository ruleset with conditions, bypass actors, and rules",
			YAML: `operation: create_or_update_ruleset
owner: my-org
repo: my-repo
ruleset_name: main-protection
target: branch
enforcement: active
conditions:
  ref_name:
    include: ["refs/heads/main"]
    exclude: []
bypass_actors:
  - actor_id: 5
    actor_type: RepositoryRole
    bypass_mode: always
required_approving_review_count: 1
requires_commit_signatures: true`,
		},
		{
			Name:        "Idempotently create or update a label",
			Description: "Create a label or update its color and description if it already exists",
			YAML: `operation: create_label
owner: my-org
repo: my-repo
label_name: triage
color: "0e8a16"
label_description: "Needs triage"
upsert: true`,
		},
		{
			Name:        "Save state and open a pull request",
			Description: "Commit state to a branch (created on first save) and open a pull request for it, or reuse the one already open",
			YAML: `operation: state_save
owner: my-org
repo: my-state-repo
path: intent/my-app.json
branch: intent/my-app
base_ref: main
message: "intent: my-app"
data:
  app_name: my-app
pull_request:
  title: "intent: my-app"
  body: "Automated state update"
  base: main
  draft: false`,
		},
		{
			Name:        "Create or update an organization ruleset",
			Description: "Idempotently create or update an organization-level ruleset targeting selected repositories",
			YAML: `operation: create_or_update_org_ruleset
owner: my-org
ruleset_name: org-main-protection
target: branch
enforcement: active
conditions:
  repository_name:
    include: ["~ALL"]
    exclude: []
  ref_name:
    include: ["~DEFAULT_BRANCH"]
    exclude: []
requires_commit_signatures: true`,
		},
		{
			Name:        "Create or update an organization Actions variable",
			Description: "Upsert an organization-scoped Actions variable scoped to selected repositories",
			YAML: `operation: create_or_update_org_variable
owner: my-org
variable_name: DEPLOY_ENV
variable_value: staging
variable_visibility: selected
selected_repository_ids:
  - 123456`,
		},
		{
			Name:        "Define an organization custom property schema",
			Description: "Create or update an organization custom property schema definition",
			YAML: `operation: create_or_update_org_custom_property
owner: my-org
property_name: tier
value_type: single_select
required: true
default_value: standard
allowed_values:
  - critical
  - standard
description: Service criticality tier
values_editable_by: org_actors`,
		},
		{
			Name:        "Grant a team repository permission",
			Description: "Assign repository permissions to an organization team",
			YAML: `operation: add_or_update_repo_team
owner: my-org
repo: my-repo
team_slug: platform-engineers
permission: maintain`,
		},
		{
			Name:        "Lock down repository Actions permissions",
			Description: "Restrict Actions to selected actions with SHA pinning",
			YAML: `operation: set_repo_actions_permissions
owner: my-org
repo: my-repo
actions_enabled: true
allowed_actions: selected
sha_pinning_required: true
github_owned_allowed: true
verified_allowed: false`,
		},
		{
			Name:        "Configure a protected deployment environment",
			Description: "Require self-review prevention and protected branches on a deployment environment",
			YAML: `operation: create_or_update_environment
owner: my-org
repo: my-repo
environment_name: production
wait_timer: 15
prevent_self_review: true
deployment_branch_policy:
  protected_branches: true
  custom_branch_policies: false`,
		},
	}
}
