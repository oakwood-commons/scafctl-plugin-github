// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/oakwood-commons/httpc"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
)

const (
	defaultSearchPerPage  = 30
	maxSearchPerPage      = 100
	maxSearchResultsLimit = 1000
	maxSearchQueryLength  = 1000
	defaultSearchOrder    = "desc"
)

var allowedSearchSorts = map[string][]string{
	"search_repos":  {"stars", "forks", "help-wanted-issues", "updated"},
	"search_code":   {"indexed"},
	"search_issues": {"comments", "reactions", "reactions-+1", "reactions--1", "reactions-smile", "reactions-thinking_face", "reactions-heart", "reactions-tada", "interactions", "created", "updated"},
}

type searchParams struct {
	query         string
	sort          string
	order         string
	orderExplicit bool
	perPage       int
	maxResults    int
	hasMaxResults bool
}

func isSearchOperation(operation string) bool {
	_, ok := allowedSearchSorts[operation]
	return ok
}

func allAllowedSearchSortValues() []string {
	var all []string
	for _, op := range []string{"search_repos", "search_code", "search_issues"} {
		for _, v := range allowedSearchSorts[op] {
			if !slices.Contains(all, v) {
				all = append(all, v)
			}
		}
	}
	return all
}

// caseInsensitiveLiteralPattern builds an anchored ECMA-262 and RE2 compatible
// regular expression matching any of values case-insensitively.
func caseInsensitiveLiteralPattern(values ...string) string {
	parts := make([]string, 0, len(values))
	for _, val := range values {
		var sb strings.Builder
		for i := 0; i < len(val); i++ {
			b := val[i]
			switch {
			case b >= 'a' && b <= 'z':
				sb.WriteByte('[')
				sb.WriteByte(b)
				sb.WriteByte(b - 'a' + 'A')
				sb.WriteByte(']')
			case b >= 'A' && b <= 'Z':
				sb.WriteByte('[')
				sb.WriteByte(b - 'A' + 'a')
				sb.WriteByte(b)
				sb.WriteByte(']')
			default:
				sb.WriteString(regexp.QuoteMeta(string(b)))
			}
		}
		parts = append(parts, sb.String())
	}
	return "^(" + strings.Join(parts, "|") + ")$"
}

func prepareSearchParams(operation string, inputs map[string]any) (searchParams, error) {
	rawQuery, exists := inputs["query"]
	if !exists || rawQuery == nil {
		return searchParams{}, requiredInputError(operation, "query", inputs, "")
	}
	queryStr, ok := rawQuery.(string)
	if !ok {
		return searchParams{}, fmt.Errorf("%s: 'query' must be a string, got %T", operation, rawQuery)
	}
	if queryStr == "" {
		return searchParams{}, requiredInputError(operation, "query", inputs, "")
	}
	trimmedQuery := strings.TrimSpace(queryStr)
	if trimmedQuery == "" {
		return searchParams{}, fmt.Errorf("%s: 'query' must not be empty or whitespace", operation)
	}
	if utf8.RuneCountInString(queryStr) > maxSearchQueryLength {
		return searchParams{}, fmt.Errorf("%s: 'query' exceeds maximum length of %d characters", operation, maxSearchQueryLength)
	}

	rawSort, err := extractOptionalTrimmedString(inputs, operation, "search_sort")
	if err != nil {
		return searchParams{}, err
	}
	var sortVal string
	if rawSort != "" {
		lowerSort := strings.ToLower(rawSort)
		allowed := allowedSearchSorts[operation]
		if !slices.Contains(allowed, lowerSort) {
			return searchParams{}, fmt.Errorf("%s: invalid 'search_sort' %q: must be one of %s", operation, rawSort, strings.Join(allowed, ", "))
		}
		sortVal = lowerSort
	}

	rawOrder, err := extractOptionalTrimmedString(inputs, operation, "order")
	if err != nil {
		return searchParams{}, err
	}
	orderVal := defaultSearchOrder
	orderExplicit := false
	if rawOrder != "" {
		lowerOrder := strings.ToLower(rawOrder)
		if lowerOrder != "asc" && lowerOrder != "desc" {
			return searchParams{}, fmt.Errorf("%s: invalid 'order' %q: must be one of asc, desc", operation, rawOrder)
		}
		orderVal = lowerOrder
		orderExplicit = true
	}

	perPage := defaultSearchPerPage
	if rawPP, hasPP := inputs["per_page"]; hasPP && rawPP != nil {
		pp, valid := getIntInput(inputs, "per_page")
		if !valid || pp < 1 {
			return searchParams{}, fmt.Errorf("%s: 'per_page' must be an integer >= 1", operation)
		}
		if pp > maxSearchPerPage {
			return searchParams{}, fmt.Errorf("%s: 'per_page' must be between 1 and %d, got %d", operation, maxSearchPerPage, pp)
		}
		perPage = pp
	}

	var maxResults int
	hasMaxResults := false
	if rawMR, hasMR := inputs["max_results"]; hasMR && rawMR != nil {
		mr, valid := getIntInput(inputs, "max_results")
		if !valid {
			return searchParams{}, fmt.Errorf("%s: 'max_results' must be an integer", operation)
		}
		if mr < 1 || mr > maxSearchResultsLimit {
			return searchParams{}, fmt.Errorf("%s: 'max_results' must be between 1 and %d, got %d", operation, maxSearchResultsLimit, mr)
		}
		maxResults = mr
		hasMaxResults = true
	}

	return searchParams{
		query:         trimmedQuery,
		sort:          sortVal,
		order:         orderVal,
		orderExplicit: orderExplicit,
		perPage:       perPage,
		maxResults:    maxResults,
		hasMaxResults: hasMaxResults,
	}, nil
}

// ─── Search Repositories ─────────────────────────────────────────────────────

func (p *Provider) executeSearchRepos(ctx context.Context, client *httpc.Client, apiBase string, inputs map[string]any) (*sdkprovider.Output, error) {
	params, err := prepareSearchParams("search_repos", inputs)
	if err != nil {
		return nil, err
	}
	return p.executeSearchWithParams(ctx, client, apiBase, "search_repos", "/search/repositories", params)
}

// ─── Search Code ─────────────────────────────────────────────────────────────

func (p *Provider) executeSearchCode(ctx context.Context, client *httpc.Client, apiBase string, inputs map[string]any) (*sdkprovider.Output, error) {
	params, err := prepareSearchParams("search_code", inputs)
	if err != nil {
		return nil, err
	}
	ctx, err = ensureHostAuth(ctx, client)
	if err != nil {
		return nil, err
	}
	return p.executeSearchWithParams(ctx, client, apiBase, "search_code", "/search/code", params)
}

// ─── Search Issues ───────────────────────────────────────────────────────────

func (p *Provider) executeSearchIssues(ctx context.Context, client *httpc.Client, apiBase string, inputs map[string]any) (*sdkprovider.Output, error) {
	params, err := prepareSearchParams("search_issues", inputs)
	if err != nil {
		return nil, err
	}
	return p.executeSearchWithParams(ctx, client, apiBase, "search_issues", "/search/issues", params)
}

// ─── Shared Search Executor & Pagination ─────────────────────────────────────

func (p *Provider) executeSearchWithParams(ctx context.Context, client *httpc.Client, apiBase, operation, path string, params searchParams) (*sdkprovider.Output, error) {
	paginate := params.hasMaxResults && params.maxResults > params.perPage
	items := make([]any, 0)
	totalCount := 0
	hasTotalCount := false
	incompleteResults := false

	for page := 1; ; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		q := url.Values{}
		q.Set("q", params.query)
		q.Set("per_page", strconv.Itoa(params.perPage))
		q.Set("page", strconv.Itoa(page))
		if params.sort != "" {
			q.Set("sort", params.sort)
		}
		if params.sort != "" || params.orderExplicit {
			q.Set("order", params.order)
		}

		searchURL := apiBase + path + "?" + q.Encode()
		res, headers, err := p.doRESTRequestWithHeaders(ctx, client, http.MethodGet, searchURL, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", operation, err)
		}

		respMap, ok := res.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unexpected %s response format: expected object, got %T", operation, res)
		}

		if tc, ok := getIntInput(respMap, "total_count"); ok {
			totalCount = tc
			hasTotalCount = true
		}
		if ir, ok := respMap["incomplete_results"].(bool); ok && ir {
			incompleteResults = true
		}

		var pageItems []any
		if rawItems, exists := respMap["items"]; exists && rawItems != nil {
			parsedItems, ok := rawItems.([]any)
			if !ok {
				return nil, fmt.Errorf("unexpected %s response format: 'items' is not an array, got %T", operation, rawItems)
			}
			pageItems = parsedItems
			items = append(items, pageItems...)
		}

		if !paginate {
			break
		}
		if len(pageItems) == 0 {
			break
		}
		if len(items) >= params.maxResults || len(items) >= maxSearchResultsLimit {
			break
		}
		if page*params.perPage >= maxSearchResultsLimit {
			break
		}

		var linkHeaders []string
		if headers != nil {
			linkHeaders = headers.Values("Link")
		}
		var hasNext bool
		if len(linkHeaders) > 0 {
			hasNext = restLinkHasNextPage(linkHeaders)
		} else {
			hasNext = len(pageItems) == params.perPage && (!hasTotalCount || len(items) < totalCount)
		}
		if !hasNext {
			break
		}
	}

	limit := maxSearchResultsLimit
	if params.hasMaxResults && params.maxResults < limit {
		limit = params.maxResults
	}
	if len(items) > limit {
		items = items[:limit]
	}

	return readOutput(map[string]any{
		"total_count":        totalCount,
		"incomplete_results": incompleteResults,
		"items":              items,
	}), nil
}
