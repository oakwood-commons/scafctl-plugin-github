// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"fmt"
	"strings"

	"github.com/oakwood-commons/httpc"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
)

// ─── Repository ──────────────────────────────────────────────────────────────

func (p *Provider) executeGetRepo(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) (*sdkprovider.Output, error) {
	query := `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    name
    nameWithOwner
    description
    url
    homepageUrl
    isPrivate
    isFork
    isArchived
    defaultBranchRef { name }
    stargazerCount
    forkCount
    primaryLanguage { name }
    licenseInfo { name spdxId }
    createdAt
    updatedAt
    pushedAt
    diskUsage
    owner { login url }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	repoNode, err := extractNodeMap(data, "repository")
	if err != nil {
		return nil, err
	}

	// Flatten defaultBranchRef for convenience
	if dbr, ok := repoNode["defaultBranchRef"].(map[string]any); ok {
		repoNode["default_branch"] = dbr["name"]
	}

	// Alias nameWithOwner → full_name for familiarity
	if now, ok := repoNode["nameWithOwner"]; ok {
		repoNode["full_name"] = now
	}

	return readOutput(repoNode), nil
}

// ─── File Content ────────────────────────────────────────────────────────────

func (p *Provider) executeGetFile(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	path := getStringInput(inputs, "path")
	if path == "" {
		return nil, requiredInputError("get_file", "path", inputs, "")
	}
	ref := getStringInput(inputs, "ref")

	// Build the expression: "branch:path" or "HEAD:path" for the default branch
	var expression string
	if ref != "" {
		expression = ref + ":" + path
	} else {
		expression = "HEAD:" + path
	}

	query := `query($owner: String!, $name: String!, $expression: String!) {
  repository(owner: $owner, name: $name) {
    object(expression: $expression) {
      ... on Blob {
        text
        byteSize
        oid
        isTruncated
      }
    }
  }
}`
	vars := map[string]any{
		"owner":      owner,
		"name":       repo,
		"expression": expression,
	}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	obj, err := extractNode(data, "repository.object")
	if err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, fmt.Errorf("file not found: %s", path)
	}

	blob, ok := obj.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("object at %s is not a file (blob)", path)
	}

	// Build a clean result
	result := map[string]any{
		"name":    pathBasename(path),
		"path":    path,
		"content": blob["text"],
		"size":    blob["byteSize"],
		"sha":     blob["oid"],
	}
	if truncated, ok := blob["isTruncated"].(bool); ok && truncated {
		result["truncated"] = true
	}

	return readOutput(result), nil
}

// ─── Releases ────────────────────────────────────────────────────────────────

func (p *Provider) executeListReleases(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	perPage := getPerPage(inputs)

	query := `query($owner: String!, $name: String!, $first: Int!) {
  repository(owner: $owner, name: $name) {
    releases(first: $first, orderBy: {field: CREATED_AT, direction: DESC}) {
      nodes {
        name
        tagName
        description
        url
        isDraft
        isPrerelease
        isLatest
        publishedAt
        createdAt
        author { login }
        tagCommit { oid }
      }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "first": perPage}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	nodes, err := extractNodes(data, "repository.releases")
	if err != nil {
		return nil, err
	}
	return readOutput(nodes), nil
}

func (p *Provider) executeGetLatestRelease(ctx context.Context, client *httpc.Client, apiBase, owner, repo string) (*sdkprovider.Output, error) {
	query := `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    latestRelease {
      name
      tagName
      description
      url
      isDraft
      isPrerelease
      publishedAt
      createdAt
      author { login }
      tagCommit { oid }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	release, err := extractNode(data, "repository.latestRelease")
	if err != nil {
		return nil, err
	}
	if release == nil {
		return nil, fmt.Errorf("no releases found for %s/%s", owner, repo)
	}
	return readOutput(release), nil
}

// ─── Pull Requests ───────────────────────────────────────────────────────────

func (p *Provider) executeListPullRequests(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	perPage := getPerPage(inputs)
	rawState, err := extractOptionalTrimmedString(inputs, "list_pull_requests", "state")
	if err != nil {
		return nil, err
	}
	state, err := mapPRState(rawState)
	if err != nil {
		return nil, err
	}

	head, err := extractOptionalTrimmedString(inputs, "list_pull_requests", "head")
	if err != nil {
		return nil, err
	}
	base, err := extractOptionalTrimmedString(inputs, "list_pull_requests", "base")
	if err != nil {
		return nil, err
	}

	var headOwner, headBranch string
	if head != "" {
		if idx := strings.IndexByte(head, ':'); idx >= 0 {
			headOwner = strings.TrimSpace(head[:idx])
			headBranch = strings.TrimSpace(head[idx+1:])
			if headBranch == "" {
				return nil, fmt.Errorf("list_pull_requests: 'head' branch name cannot be empty in %q", head)
			}
		} else {
			headBranch = head
		}
	}

	query := `query($owner: String!, $name: String!, $first: Int!, $after: String, $states: [PullRequestState!], $head: String, $base: String) {
  repository(owner: $owner, name: $name) {
    pullRequests(first: $first, after: $after, states: $states, headRefName: $head, baseRefName: $base, orderBy: {field: CREATED_AT, direction: DESC}) {
      nodes {
        number
        title
        state
        url
        body
        createdAt
        updatedAt
        author { login }
        headRefName
        baseRefName
        headRepository { owner { login } }
        headRepositoryOwner { login }
        isDraft
        mergeable
        additions
        deletions
        changedFiles
      }
      pageInfo {
        hasNextPage
        endCursor
      }
    }
  }
}`

	if headOwner == "" {
		vars := map[string]any{"owner": owner, "name": repo, "first": min(perPage, defaultGraphQLPageSize)}
		if state != nil {
			vars["states"] = state
		}
		if headBranch != "" {
			vars["head"] = headBranch
		}
		if base != "" {
			vars["base"] = base
		}

		data, err := graphqlDo(ctx, client, apiBase, query, vars)
		if err != nil {
			return nil, err
		}

		nodes, err := extractNodes(data, "repository.pullRequests")
		if err != nil {
			return nil, err
		}
		return readOutput(nodes), nil
	}

	filtered := make([]any, 0, min(perPage, defaultGraphQLPageSize))
	var after string

	for page := 0; page < maxGraphQLPaginationPages; page++ {
		vars := map[string]any{
			"owner": owner,
			"name":  repo,
			"first": defaultGraphQLPageSize,
		}
		if after != "" {
			vars["after"] = after
		}
		if state != nil {
			vars["states"] = state
		}
		if headBranch != "" {
			vars["head"] = headBranch
		}
		if base != "" {
			vars["base"] = base
		}

		data, err := graphqlDo(ctx, client, apiBase, query, vars)
		if err != nil {
			return nil, err
		}

		conn, err := extractNodeMap(data, "repository.pullRequests")
		if err != nil {
			return nil, err
		}
		rawNodes, ok := conn["nodes"]
		if !ok {
			return nil, fmt.Errorf("key %q has no 'nodes' field", "repository.pullRequests")
		}
		pageNodes, ok := rawNodes.([]any)
		if !ok {
			return nil, fmt.Errorf("'nodes' at %q is not an array", "repository.pullRequests")
		}

		for _, n := range pageNodes {
			nm, isMap := n.(map[string]any)
			if !isMap {
				continue
			}
			if strings.EqualFold(extractHeadRepoOwner(nm), headOwner) {
				filtered = append(filtered, n)
				if len(filtered) >= perPage {
					return readOutput(filtered[:perPage]), nil
				}
			}
		}

		hasNext, endCursor := extractPageInfo(conn)
		if !hasNext {
			break
		}
		if endCursor == "" {
			return nil, fmt.Errorf("list_pull_requests pagination: hasNextPage is true with empty endCursor")
		}
		if page == maxGraphQLPaginationPages-1 {
			return nil, fmt.Errorf("list_pull_requests: exceeded pagination safety limit (%d pages)", maxGraphQLPaginationPages)
		}
		after = endCursor
	}

	return readOutput(filtered), nil
}

func extractHeadRepoOwner(prNode map[string]any) string {
	if hr, ok := prNode["headRepository"].(map[string]any); ok {
		if ownerMap, ok := hr["owner"].(map[string]any); ok {
			if login, _ := ownerMap["login"].(string); login != "" {
				return login
			}
		}
	}
	if hro, ok := prNode["headRepositoryOwner"].(map[string]any); ok {
		if login, _ := hro["login"].(string); login != "" {
			return login
		}
	}
	return ""
}

func (p *Provider) executeGetPullRequest(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	num, ok := getIntInput(inputs, "number")
	if !ok || num == 0 {
		return nil, requiredInputError("get_pull_request", "number", inputs, "")
	}

	query := `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      id
      number
      title
      state
      url
      body
      createdAt
      updatedAt
      mergedAt
      closedAt
      author { login }
      headRefName
      headRefOid
      baseRefName
      baseRefOid
      isDraft
      mergeable
      mergeStateStatus
      merged
      mergeCommit { oid }
      additions
      deletions
      changedFiles
      reviewDecision
      reviewRequests(first: 20) {
        nodes {
          requestedReviewer {
            __typename
            ... on User { login }
            ... on Team { name slug }
            ... on Bot { id login }
            ... on Mannequin { login }
          }
        }
      }
      commits { totalCount }
      comments { totalCount }
      reviews { totalCount }
      statusCheckRollup: commits(last: 1) {
        nodes {
          commit {
            statusCheckRollup {
              state
              contexts(first: 50) {
                nodes {
                  ... on CheckRun {
                    __typename
                    name
                    status
                    conclusion
                    detailsUrl
                  }
                  ... on StatusContext {
                    __typename
                    context
                    state
                    targetUrl
                  }
                }
              }
            }
          }
        }
      }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "number": num}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	pr, err := extractNodeMap(data, "repository.pullRequest")
	if err != nil {
		return nil, err
	}

	// Flatten statusCheckRollup and reviewRequests into top-level fields
	flattenStatusCheckRollup(pr)
	flattenReviewRequests(pr)

	return readOutput(pr), nil
}

// ─── Issues ──────────────────────────────────────────────────────────────────

func (p *Provider) executeListIssues(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	perPage := getPerPage(inputs)
	rawState, err := extractOptionalTrimmedString(inputs, "list_issues", "state")
	if err != nil {
		return nil, err
	}
	state, err := mapIssueState(rawState)
	if err != nil {
		return nil, err
	}

	sortStr, err := extractOptionalTrimmedString(inputs, "list_issues", "sort")
	if err != nil {
		return nil, err
	}
	orderField, err := mapIssueOrderField(sortStr)
	if err != nil {
		return nil, err
	}

	dirStr, err := extractOptionalTrimmedString(inputs, "list_issues", "direction")
	if err != nil {
		return nil, err
	}
	orderDirection, err := mapOrderDirection(dirStr)
	if err != nil {
		return nil, err
	}

	filterBy, emptyMatch, err := p.buildIssueFilters(ctx, client, apiBase, owner, repo, inputs)
	if err != nil {
		return nil, err
	}
	if emptyMatch {
		return readOutput([]any{}), nil
	}

	query := `query($owner: String!, $name: String!, $first: Int!, $states: [IssueState!], $filterBy: IssueFilters, $orderField: IssueOrderField!, $orderDirection: OrderDirection!) {
  repository(owner: $owner, name: $name) {
    issues(first: $first, states: $states, filterBy: $filterBy, orderBy: {field: $orderField, direction: $orderDirection}) {
      nodes {
        number
        title
        state
        url
        body
        createdAt
        updatedAt
        closedAt
        author { login }
        milestone { title number }
        labels(first: 20) { nodes { name color } }
        assignees(first: 10) { nodes { login } }
        comments { totalCount }
      }
    }
  }
}`
	vars := map[string]any{
		"owner":          owner,
		"name":           repo,
		"first":          min(perPage, defaultGraphQLPageSize),
		"orderField":     orderField,
		"orderDirection": orderDirection,
	}
	if state != nil {
		vars["states"] = state
	}
	if len(filterBy) > 0 {
		vars["filterBy"] = filterBy
	}

	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	nodes, err := extractNodes(data, "repository.issues")
	if err != nil {
		return nil, err
	}
	return readOutput(nodes), nil
}

func (p *Provider) executeGetIssue(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	num, ok := getIntInput(inputs, "number")
	if !ok || num == 0 {
		return nil, requiredInputError("get_issue", "number", inputs, "")
	}

	query := `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    issue(number: $number) {
      id
      number
      title
      state
      url
      body
      createdAt
      updatedAt
      closedAt
      author { login }
      labels(first: 20) { nodes { name color } }
      assignees(first: 10) { nodes { login } }
      comments { totalCount }
      milestone { title number }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "number": num}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	issue, err := extractNodeMap(data, "repository.issue")
	if err != nil {
		return nil, err
	}
	return readOutput(issue), nil
}

func (p *Provider) executeListIssueComments(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	num, ok := getIntInput(inputs, "number")
	if !ok || num == 0 {
		return nil, requiredInputError("list_issue_comments", "number", inputs, "")
	}
	perPage := getPerPage(inputs)

	query := `query($owner: String!, $name: String!, $number: Int!, $first: Int!) {
  repository(owner: $owner, name: $name) {
    issue(number: $number) {
      comments(first: $first) {
        nodes {
          id
          body
          createdAt
          updatedAt
          author { login }
        }
      }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "number": num, "first": perPage}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	nodes, err := extractNodes(data, "repository.issue.comments")
	if err != nil {
		return nil, err
	}
	return readOutput(nodes), nil
}

// ─── Branches ────────────────────────────────────────────────────────────────

func (p *Provider) executeListBranches(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	perPage := getPerPage(inputs)

	query := `query($owner: String!, $name: String!, $first: Int!) {
  repository(owner: $owner, name: $name) {
    refs(refPrefix: "refs/heads/", first: $first, orderBy: {field: ALPHABETICAL, direction: ASC}) {
      nodes {
        name
        target {
          ... on Commit {
            oid
            message
            committedDate
            author { name email }
          }
        }
      }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "first": perPage}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	nodes, err := extractNodes(data, "repository.refs")
	if err != nil {
		return nil, err
	}
	return readOutput(nodes), nil
}

func (p *Provider) executeGetBranch(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	branchName := getStringInput(inputs, "branch")
	if branchName == "" {
		return nil, requiredInputError("get_branch", "branch", inputs, "")
	}

	qualifiedName := "refs/heads/" + branchName

	query := `query($owner: String!, $name: String!, $qualifiedName: String!) {
  repository(owner: $owner, name: $name) {
    ref(qualifiedName: $qualifiedName) {
      name
      target {
        ... on Commit {
          oid
          message
          committedDate
          author { name email }
          tree { oid }
        }
      }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "qualifiedName": qualifiedName}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	ref, err := extractNode(data, "repository.ref")
	if err != nil {
		return nil, err
	}
	if ref == nil {
		return nil, fmt.Errorf("branch %q not found", branchName)
	}
	return readOutput(ref), nil
}

// ─── Tags ────────────────────────────────────────────────────────────────────

func (p *Provider) executeListTags(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	perPage := getPerPage(inputs)

	query := `query($owner: String!, $name: String!, $first: Int!) {
  repository(owner: $owner, name: $name) {
    refs(refPrefix: "refs/tags/", first: $first, orderBy: {field: ALPHABETICAL, direction: DESC}) {
      nodes {
        name
        target {
          ... on Commit { oid committedDate }
          ... on Tag { name target { ... on Commit { oid committedDate } } }
        }
      }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "first": perPage}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	nodes, err := extractNodes(data, "repository.refs")
	if err != nil {
		return nil, err
	}
	return readOutput(nodes), nil
}

// ─── HEAD OID ────────────────────────────────────────────────────────────────

func (p *Provider) executeGetHeadOID(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	branchName := getStringInput(inputs, "branch")
	if branchName == "" {
		return nil, requiredInputError("get_head_oid", "branch", inputs, "")
	}

	qualifiedName := "refs/heads/" + branchName

	query := `query($owner: String!, $name: String!, $qualifiedName: String!) {
  repository(owner: $owner, name: $name) {
    ref(qualifiedName: $qualifiedName) {
      target { oid }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "qualifiedName": qualifiedName}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	ref, err := extractNode(data, "repository.ref")
	if err != nil {
		return nil, err
	}
	if ref == nil {
		return nil, fmt.Errorf("branch %q not found", branchName)
	}

	refMap, ok := ref.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("unexpected ref format")
	}
	target, ok := refMap["target"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("unexpected ref target format")
	}

	return readOutput(map[string]any{
		"oid":    target["oid"],
		"branch": branchName,
	}), nil
}

// ─── PR Comments ─────────────────────────────────────────────────────────────

func (p *Provider) executeListPRComments(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	num, ok := getIntInput(inputs, "number")
	if !ok || num == 0 {
		return nil, requiredInputError("list_pr_comments", "number", inputs, "")
	}
	perPage := getPerPage(inputs)

	query := `query($owner: String!, $name: String!, $number: Int!, $first: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      comments(first: $first) {
        nodes {
          id
          body
          createdAt
          updatedAt
          author { login }
          url
        }
      }
    }
  }
}`
	vars := map[string]any{"owner": owner, "name": repo, "number": num, "first": perPage}
	data, err := graphqlDo(ctx, client, apiBase, query, vars)
	if err != nil {
		return nil, err
	}

	nodes, err := extractNodes(data, "repository.pullRequest.comments")
	if err != nil {
		return nil, err
	}
	return readOutput(nodes), nil
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

// mapPRState converts user-friendly state strings to GitHub GraphQL PullRequestState enums.
// Empty string defaults to OPEN; "all" returns nil (no filter).
func mapPRState(state string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "", "open":
		return []string{"OPEN"}, nil
	case "closed":
		return []string{"CLOSED"}, nil
	case "merged":
		return []string{"MERGED"}, nil
	case "all":
		return nil, nil
	default:
		return nil, fmt.Errorf("list_pull_requests: invalid 'state' %q: must be one of open, closed, merged, all", state)
	}
}

// mapIssueState converts user-friendly state strings to GitHub GraphQL IssueState enums.
// Empty string defaults to OPEN; "all" returns nil (no filter).
func mapIssueState(state string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "", "open":
		return []string{"OPEN"}, nil
	case "closed":
		return []string{"CLOSED"}, nil
	case "all":
		return nil, nil
	case "merged":
		return nil, fmt.Errorf("list_issues: invalid 'state' %q: 'merged' is only valid for list_pull_requests (must be one of open, closed, all)", state)
	default:
		return nil, fmt.Errorf("list_issues: invalid 'state' %q: must be one of open, closed, all", state)
	}
}

// pathBasename returns the last component of a file path.
func pathBasename(p string) string {
	if idx := strings.LastIndex(p, "/"); idx >= 0 {
		return p[idx+1:]
	}
	return p
}

// flattenStatusCheckRollup extracts the nested statusCheckRollup from the aliased
// commits field and replaces it with a flattened representation containing
// the rollup state and individual check contexts.
func flattenStatusCheckRollup(pr map[string]any) {
	raw, ok := pr["statusCheckRollup"]
	if !ok {
		return
	}

	nodesWrapper, ok := raw.(map[string]any)
	if !ok {
		return
	}
	nodes, ok := nodesWrapper["nodes"].([]any)
	if !ok || len(nodes) == 0 {
		return
	}
	commitWrapper, ok := nodes[0].(map[string]any)
	if !ok {
		return
	}
	commit, ok := commitWrapper["commit"].(map[string]any)
	if !ok {
		return
	}
	rollup, ok := commit["statusCheckRollup"].(map[string]any)
	if !ok {
		return
	}

	result := map[string]any{
		"state": rollup["state"],
	}
	if contexts, ok := rollup["contexts"].(map[string]any); ok {
		if ctxNodes, ok := contexts["nodes"].([]any); ok {
			result["checks"] = ctxNodes
		}
	}
	pr["statusCheckRollup"] = result
}

// flattenReviewRequests extracts requestedReviewer objects from the GraphQL
// reviewRequests connection into a non-nil []map[string]any slice.
func flattenReviewRequests(pr map[string]any) {
	flattened := make([]map[string]any, 0)
	raw, ok := pr["reviewRequests"].(map[string]any)
	if !ok {
		pr["reviewRequests"] = flattened
		return
	}
	nodes, ok := raw["nodes"].([]any)
	if !ok {
		pr["reviewRequests"] = flattened
		return
	}
	for _, n := range nodes {
		nodeMap, ok := n.(map[string]any)
		if !ok {
			continue
		}
		reviewer, ok := nodeMap["requestedReviewer"].(map[string]any)
		if !ok || len(reviewer) == 0 {
			continue
		}
		flattened = append(flattened, reviewer)
	}
	pr["reviewRequests"] = flattened
}
