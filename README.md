# scafctl-plugin-github

A [scafctl](https://github.com/oakwood-commons/scafctl) plugin that provides the **github** provider for interacting with GitHub via GraphQL and REST APIs.

## Capabilities

| Capability | Description |
|------------|-------------|
| **from** | Read data from GitHub (repos, files, issues, PRs, releases, branches, tags) |
| **transform** | Transform data using GitHub API responses |
| **action** | Write operations (create issues, PRs, commits, releases, repos, labels, etc.) |
| **state** | Persist and load JSON state files via signed commits (`state_load`, `state_save`, `state_delete`) |

## Supported Operations

### Read Operations
`get_repo`, `get_file`, `list_releases`, `get_latest_release`, `list_pull_requests`, `get_pull_request`, `list_issues`, `get_issue`, `list_issue_comments`, `list_issue_timeline`, `list_branches`, `get_branch`, `list_tags`, `get_head_oid`, `list_pr_comments`, `list_review_threads`, `list_pr_reviews`, `list_check_runs`, `get_workflow_run`, `get_job_logs`, `list_commit_pulls`, `list_rulesets`, `get_ruleset`, `list_labels`, `list_milestones`, `list_reactions`, `list_collaborators`, `list_org_teams` (org-scoped), `get_org_team` (org-scoped), `list_repo_teams`, `list_webhooks`, `list_workflow_runs`, `get_repo_actions_permissions`, `get_org_actions_permissions` (org-scoped), `get_repo_workflow_permissions`, `get_org_workflow_permissions` (org-scoped), `list_repo_variables`, `list_environment_variables`, `list_repo_secrets`, `list_environment_secrets`, `list_environments`, `list_topics`, `list_custom_properties`, `list_org_rulesets`, `get_org_ruleset`, `list_org_variables`, `list_org_secrets`, `list_org_custom_properties`

### Search Operations
`search_repos`, `search_code`, `search_issues` -- GitHub REST Search API read operations (`query`, optional `search_sort`, `order`, `per_page`, `max_results`; no `owner` or `repo` required; `search_code` requires authentication)

### Write Operations
`create_issue`, `update_issue`, `create_issue_comment`, `create_pull_request`, `update_pull_request`, `merge_pull_request`, `close_pull_request`, `request_reviewers`, `create_commit`, `create_branch`, `delete_branch`, `create_tag`, `delete_tag`, `create_release`, `update_release`, `delete_release`, `create_repo`, `update_repo`, `create_ruleset`, `update_ruleset`, `delete_ruleset`, `create_or_update_ruleset`, `enable_vulnerability_alerts`, `enable_automated_security_fixes`, `enable_private_vulnerability_reporting`, `create_label`, `update_label`, `delete_label`, `add_labels_to_issue`, `remove_label_from_issue`, `create_milestone`, `update_milestone`, `delete_milestone`, `add_reaction`, `delete_reaction`, `add_collaborator`, `remove_collaborator`, `add_or_update_repo_team`, `remove_repo_team`, `create_webhook`, `update_webhook`, `delete_webhook`, `dispatch_workflow`, `cancel_workflow_run`, `rerun_workflow`, `set_repo_actions_permissions`, `set_org_actions_permissions` (org-scoped), `set_repo_workflow_permissions`, `set_org_workflow_permissions` (org-scoped), `create_or_update_variable`, `delete_variable`, `create_or_update_environment_variable`, `delete_environment_variable`, `create_or_update_environment`, `delete_environment`, `replace_topics`, `fork_repo`, `create_from_template`, `set_custom_properties`, `reply_to_review_thread`, `resolve_review_thread`, `create_org_ruleset`, `update_org_ruleset`, `delete_org_ruleset`, `create_or_update_org_ruleset`, `create_or_update_org_variable`, `delete_org_variable`, `create_or_update_org_custom_property`, `delete_org_custom_property`

### Organization-Scoped Operations
These 19 operations require `owner` (the organization login) and omit `repo`:
- **Rulesets**: `list_org_rulesets`, `get_org_ruleset`, `create_org_ruleset`, `update_org_ruleset`, `delete_org_ruleset`, `create_or_update_org_ruleset`
- **Teams**: `list_org_teams`, `get_org_team`
- **Actions & workflow permissions**: `get_org_actions_permissions`, `set_org_actions_permissions`, `get_org_workflow_permissions`, `set_org_workflow_permissions`
- **Actions variables**: `list_org_variables`, `create_or_update_org_variable`, `delete_org_variable`
- **Actions secrets metadata (read-only)**: `list_org_secrets` (returns metadata only, never secret values)
- **Custom property schemas**: `list_org_custom_properties`, `create_or_update_org_custom_property`, `delete_org_custom_property`

### Compound Operations
`create_fork_pr` -- fork a repository, sync it with upstream, create a branch, commit files, and open a cross-repo pull request in a single action

### Generic
`api_call` -- call any GitHub REST endpoint

## Installation

~~~bash
# Install from catalog
scafctl plugins install github

# Or build and install locally
scafctl run action build
scafctl build plugin --force --name github --kind provider --version 0.1.0 --platform "$(go env GOOS)/$(go env GOARCH)=dist/scafctl-plugin-github$(go env GOEXE)"
~~~

## Usage

Declare the `github` plugin in `bundle.plugins` and reference the **github** provider in your solutions (see [examples/solution.yaml](examples/solution.yaml) for a minimal runnable example):

~~~yaml
bundle:
  plugins:
    - name: github
      kind: provider
      version: ">=0.1.0"
~~~

```yaml
# Get repository info
resolvers:
  repo-info:
    resolve:
      with:
        - provider: github
          inputs:
            operation: get_repo
            owner: octocat
            repo: hello-world
```

```yaml
# Search repositories, code, and issues (no owner/repo required)
resolvers:
  org-repos:
    resolve:
      with:
        - provider: github
          inputs:
            operation: search_repos
            query: "org:my-org topic:scafctl"
            search_sort: updated
            order: desc
            max_results: 50
  code-matches:
    resolve:
      with:
        - provider: github
          inputs:
            operation: search_code
            query: "org:my-org path:actions.yaml"
  open-issues:
    resolve:
      with:
        - provider: github
          inputs:
            operation: search_issues
            query: "org:my-org is:issue is:open label:bug"
            search_sort: comments
            order: desc
```

```yaml
# Create a signed commit
actions:
  - provider: github
    inputs:
      operation: create_commit
      owner: my-org
      repo: my-repo
      branch: feature-branch
      message: "feat: add scaffolded files"
      expected_head_oid: abc123def456
      additions:
        - path: src/main.go
          content: "package main\n\nfunc main() {}\n"
```

```yaml
# Fork a repository, commit to it, and open a cross-repo pull request
actions:
  - provider: github
    inputs:
      operation: create_fork_pr
      owner: upstream-org
      repo: upstream-repo
      fork_org: my-fork-org
      # Optional: name the fork explicitly, so forks of different
      # upstreams that share a name (upstream-a/config and
      # upstream-b/config) can coexist in one destination org.
      # Defaults to the upstream repo name. If a fork of this upstream
      # already exists in fork_org under a different name, GitHub returns
      # that existing fork and its name is used instead.
      fork_repo_name: upstream-repo-my-app
      branch: feat/add-config
      message: "feat: add config"
      additions:
        - path: config.yaml
          content: "key: value\n"
```

```yaml
# Resolve open pull request for a branch and list filtered issues
resolvers:
  branch-pr:
    resolve:
      with:
        - provider: github
          inputs:
            operation: list_pull_requests
            owner: my-org
            repo: my-repo
            state: open # open | closed (unmerged) | merged | all
            head: feat/add-config
            base: main
  triaged-bugs:
    resolve:
      with:
        - provider: github
          inputs:
            operation: list_issues
            owner: my-org
            repo: my-repo
            state: open
            labels:
              - bug
            assignee: octocat
            sort: updated
            direction: desc
```

```yaml
# Snapshot pull request reviews, timeline events, and unresolved review threads
resolvers:
  pr-reviews:
    resolve:
      with:
        - provider: github
          inputs:
            operation: list_pr_reviews
            owner: my-org
            repo: my-repo
            number: 42
  pr-timeline:
    resolve:
      with:
        - provider: github
          inputs:
            operation: list_issue_timeline
            owner: my-org
            repo: my-repo
            number: 42
  open-threads:
    resolve:
      with:
        - provider: github
          inputs:
            operation: list_review_threads
            owner: my-org
            repo: my-repo
            number: 42
            unresolved_only: true
```

```yaml
# Fetch trailing logs from a failed GitHub Actions job
resolvers:
  failed-job-logs:
    resolve:
      with:
        - provider: github
          inputs:
            operation: get_job_logs
            owner: my-org
            repo: my-repo
            job_id: 123456789
            tail_lines: 200
```

```yaml
# Mark a pull request ready for review and request human, team, and Copilot reviewers
actions:
  - provider: github
    inputs:
      operation: update_pull_request
      owner: my-org
      repo: my-repo
      number: 42
      draft: false
  - provider: github
    inputs:
      operation: request_reviewers
      owner: my-org
      repo: my-repo
      number: 42
      reviewers:
        - octocat
        - "@copilot"
      team_reviewers:
        - platform-reviewers
```

```yaml
# Configure repository governance, security settings, rulesets, and idempotent labels
actions:
  - provider: github
    inputs:
      operation: update_repo
      owner: my-org
      repo: my-repo
      visibility: internal
      has_discussions: true
      allow_auto_merge: true
      allow_update_branch: true
      web_commit_signoff_required: true
      squash_merge_commit_title: PR_TITLE
      squash_merge_commit_message: PR_BODY
      secret_scanning: true
      secret_scanning_push_protection: true
  - provider: github
    inputs:
      operation: enable_private_vulnerability_reporting
      owner: my-org
      repo: my-repo
  - provider: github
    inputs:
      operation: create_or_update_ruleset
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
      requires_commit_signatures: true
      rules:
        - type: copilot_code_review
          parameters:
            review_on_push: false
            review_draft_pull_requests: false
  - provider: github
    inputs:
      operation: create_label
      owner: my-org
      repo: my-repo
      label_name: triage
      color: "0e8a16"
      label_description: "Needs triage"
      upsert: true
```

```yaml
# Configure teams, Actions permissions, workflow token defaults, and environment governance
resolvers:
  platform-team:
    resolve:
      with:
        - provider: github
          inputs:
            operation: get_org_team
            owner: my-org
            team_slug: platform-engineers
  repo-secrets-meta:
    resolve:
      with:
        - provider: github
          inputs:
            operation: list_repo_secrets
            owner: my-org
            repo: my-repo
  env-secrets-meta:
    resolve:
      with:
        - provider: github
          inputs:
            operation: list_environment_secrets
            owner: my-org
            repo: my-repo
            environment_name: production

actions:
  - provider: github
    inputs:
      operation: add_or_update_repo_team
      owner: my-org
      repo: my-repo
      team_slug: platform-engineers
      permission: maintain
  - provider: github
    inputs:
      operation: set_repo_actions_permissions
      owner: my-org
      repo: my-repo
      actions_enabled: true
      allowed_actions: selected
      sha_pinning_required: true
      github_owned_allowed: true
      verified_allowed: false
  - provider: github
    inputs:
      operation: set_repo_workflow_permissions
      owner: my-org
      repo: my-repo
      default_workflow_permissions: read
      can_approve_pull_request_reviews: false
  - provider: github
    inputs:
      operation: create_or_update_environment
      owner: my-org
      repo: my-repo
      environment_name: production
      prevent_self_review: true
      deployment_branch_policy:
        protected_branches: true
        custom_branch_policies: false
  - provider: github
    inputs:
      operation: create_or_update_environment_variable
      owner: my-org
      repo: my-repo
      environment_name: production
      variable_name: DEPLOY_REGION
      variable_value: us-east-1
```

### Repository Initialization in Signed-Commit Organizations

When calling `create_repo` with `auto_init: true`, GitHub's REST `auto_init` option and the REST Contents API create unsigned initial commits when authenticated with personal access tokens or OAuth tokens (GraphQL `createCommitOnBranch` requires an existing branch HEAD OID, so it cannot initialize an empty repository). If an organization enforces signed commits or branch rulesets on initial creation and returns HTTP `409` or `422`, authenticate with a GitHub App installation token, configure a ruleset bypass actor for initial creation, or create the repository with `auto_init: false`.

```yaml
# Manage organization governance (rulesets, Actions variables, secrets metadata, custom properties)
actions:
  - provider: github
    inputs:
      operation: create_or_update_org_ruleset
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
      requires_commit_signatures: true
  - provider: github
    inputs:
      operation: create_or_update_org_variable
      owner: my-org
      variable_name: DEPLOY_ENV
      variable_value: staging
      variable_visibility: selected
      selected_repository_ids:
        - 123456
  - provider: github
    inputs:
      operation: create_or_update_org_custom_property
      owner: my-org
      property_name: tier
      value_type: single_select
      required: true
      default_value: standard
      allowed_values:
        - critical
        - standard
      values_editable_by: org_actors

resolvers:
  org-secrets:
    resolve:
      with:
        - provider: github
          inputs:
            operation: list_org_secrets
            owner: my-org
```

```yaml
# Generic REST API call
actions:
  - provider: github
    inputs:
      operation: api_call
      endpoint: /repos/my-org/my-repo/labels
      method: POST
      request_body:
        name: help-wanted
        color: "00ff00"
```

## State

The **state** capability stores a solution's state document as a JSON file in a repository. `state_load` reads the file at `path` on `ref`, `state_save` writes it with a GitHub-signed commit to `branch`, and `state_delete` removes it. On the first save the branch is created from `base_ref` (a branch, tag, or commit SHA; default: the repository's default branch).

### Open a pull request from `state_save`

Add an optional `pull_request` block and `state_save` also opens a pull request for the state branch once the commit lands:

```yaml
state:
  save:
    - provider: github
      inputs:
        owner: my-org
        repo: my-state-repo
        path: intent/state.json
        branch: intent/my-app
        base_ref: main
        message: "intent: my-app"
        pull_request:
          title: "intent: my-app"
          body: "Automated state update"
          base: main
          draft: false
```

| Field | Required | Description |
|-------|----------|-------------|
| `title` | yes | Pull request title. |
| `body` | no | Pull request body. |
| `base` | no | Branch the pull request targets. Defaults to `base_ref`, else the repository's default branch. Must differ from `branch`. |
| `draft` | no | Open the pull request as a draft. Defaults to `false`. |

- An already-open pull request from `branch` to `base` is reused, not duplicated, so repeated saves keep feeding one pull request. A pull request from a fork that happens to use the same branch name is not mistaken for it.
- The output gains `pull_request: {number, url, created}`; `created` is `false` when an open pull request was reused.
- The block is validated before anything is committed. If the commit succeeds but the pull request cannot be opened, `state_save` fails with an error that names the commit OID and the branch. A re-run repeats the commit and then retries the pull request.
- `base_ref` may be a tag or commit SHA when it only seeds the branch, but a pull request needs a branch. `state_save` verifies that the effective pull request base exists under `refs/heads/` before creating a branch or committing, so a SHA or tag `base_ref` without `pull_request.base` (or a nonexistent `pull_request.base` branch) fails up front before any commit.
- Not supported when `state_save` has to initialize an empty repository (one with no commits). It fails before writing anything; add an initial commit first.

## Authentication

Authentication is handled automatically via the configured `github` auth handler in scafctl. No manual token configuration is needed for single-account runs.

GraphQL operations and `search_code` always require authentication and fail fast with login guidance (`scafctl auth login github`, `GITHUB_TOKEN`, or `token`) when no credentials are available. Other unauthenticated REST operations (including `search_repos` and `search_issues`) against public repositories proceed without a token and include the same login guidance if GitHub responds with HTTP 401 or 403.

For multi-account or multi-organization workflows, individual steps can override credentials using either `auth_profile` or `token` (mutually exclusive):

- `auth_profile`: selects a named profile from the host `github` auth handler for that step (for example `auth_profile: secondary`).
- `token`: supplies an explicit bearer token for that step (compatible with scafctl `tkn:` and `scrt:` credential references; marked sensitive/write-only and never refreshed via the ambient host session on HTTP 401).

Both fields fail closed when set to an empty or whitespace-only string so a misconfigured step never falls back to ambient credentials. Cross-origin HTTP redirects (such as GitHub Actions log downloads redirecting to object storage) automatically strip `Authorization` and `X-GitHub-Api-Version` headers.

For GitHub Enterprise, set the `api_base` input to your instance URL.

## Development

Tasks are defined in [actions.yaml](actions.yaml) and executed with `scafctl`:

~~~bash
scafctl run action test          # Run unit tests with -race
scafctl run action test-cover    # Run tests with atomic coverage
scafctl run action format-check  # Check gofmt -s formatting
scafctl run action lint          # Run golangci-lint
scafctl run action lint-fix      # Run golangci-lint with auto-fix
scafctl run action build         # Build dist/scafctl-plugin-github
scafctl run action bench         # Run benchmarks
scafctl run action clean         # Remove build and coverage artifacts
scafctl run action ci            # Full local CI pipeline (format-check, lint, test, build)
~~~

## Local Testing

~~~bash
# Build and install as a local catalog artifact
scafctl run action build
scafctl build plugin --force --name github --kind provider --version 99.0.0 --platform "$(go env GOOS)/$(go env GOARCH)=dist/scafctl-plugin-github$(go env GOEXE)"

# Validate and dry-run the bundled example solution
scafctl validate -f examples/solution.yaml
scafctl run solution -f examples/solution.yaml --dry-run
~~~

## Release

Pushing a signed `vX.Y.Z` tag triggers [.github/workflows/release.yaml](.github/workflows/release.yaml), which invokes the shared `oakwood-commons/.github/.github/workflows/plugin-release.yml@v1` workflow using the built-in `GITHUB_TOKEN` (no static PAT required): it runs `-race` tests, builds multi-platform GoReleaser archives with keyless Cosign checksum signing, publishes and signs the OCI catalog artifact, and refreshes and verifies the catalog index.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

## License

Apache-2.0 -- see [LICENSE](LICENSE) for details.
