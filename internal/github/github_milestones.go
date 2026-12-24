// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/oakwood-commons/httpc"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
)

// mapMilestoneListState validates and normalizes the state query parameter for list_milestones.
// GitHub REST expects lowercase open, closed, or all (defaulting to open).
func mapMilestoneListState(state string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "", "open":
		return "open", nil
	case "closed":
		return "closed", nil
	case "all":
		return "all", nil
	case "merged":
		return "", fmt.Errorf("list_milestones: invalid 'state' %q: 'merged' is only valid for list_pull_requests (must be one of open, closed, all)", state)
	default:
		return "", fmt.Errorf("list_milestones: invalid 'state' %q: must be one of open, closed, all", state)
	}
}

// mapMilestoneMutationState validates and normalizes a target state for create_milestone
// and update_milestone (GitHub REST expects lowercase open or closed).
func mapMilestoneMutationState(operation, state string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "open":
		return "open", nil
	case "closed":
		return "closed", nil
	case "merged":
		return "", fmt.Errorf("%s: invalid 'state' %q: 'merged' is only valid for list_pull_requests (must be one of open, closed)", operation, state)
	default:
		return "", fmt.Errorf("%s: invalid 'state' %q: must be one of open, closed", operation, state)
	}
}

// ─── List Milestones ─────────────────────────────────────────────────────────

func (p *Provider) executeListMilestones(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	perPage := getPerPage(inputs)
	rawState, err := extractOptionalTrimmedString(inputs, "list_milestones", "state")
	if err != nil {
		return nil, err
	}
	state, err := mapMilestoneListState(rawState)
	if err != nil {
		return nil, err
	}
	restURL := fmt.Sprintf("%s/repos/%s/%s/milestones?state=%s&per_page=%d", apiBase, owner, repo, url.QueryEscape(state), perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing milestones: %w", err)
	}
	return readOutput(result), nil
}

// ─── Create Milestone ────────────────────────────────────────────────────────

func (p *Provider) executeCreateMilestone(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	title := getStringInput(inputs, "title")
	if title == "" {
		return nil, requiredInputError("create_milestone", "title", inputs, "")
	}

	reqBody := map[string]any{
		"title": title,
	}
	if desc := getStringInput(inputs, "description"); desc != "" {
		reqBody["description"] = desc
	}
	rawState, err := extractOptionalTrimmedString(inputs, "create_milestone", "state")
	if err != nil {
		return nil, err
	}
	if rawState != "" {
		state, stateErr := mapMilestoneMutationState("create_milestone", rawState)
		if stateErr != nil {
			return nil, stateErr
		}
		reqBody["state"] = state
	}
	if dueOn := getStringInput(inputs, "due_on"); dueOn != "" {
		reqBody["due_on"] = dueOn
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/milestones", apiBase, owner, repo)
	result, err := p.doRESTRequest(ctx, client, http.MethodPost, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("creating milestone: %w", err)
	}
	return actionOutput("create_milestone", result), nil
}

// ─── Update Milestone ────────────────────────────────────────────────────────

func (p *Provider) executeUpdateMilestone(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	milestoneNumber, ok := getIntInput(inputs, "milestone_number")
	if !ok || milestoneNumber == 0 {
		return nil, requiredInputError("update_milestone", "milestone_number", inputs, "")
	}

	reqBody := map[string]any{}
	if title := getStringInput(inputs, "title"); title != "" {
		reqBody["title"] = title
	}
	if desc := getStringInput(inputs, "description"); desc != "" {
		reqBody["description"] = desc
	}
	rawState, err := extractOptionalTrimmedString(inputs, "update_milestone", "state")
	if err != nil {
		return nil, err
	}
	if rawState != "" {
		state, stateErr := mapMilestoneMutationState("update_milestone", rawState)
		if stateErr != nil {
			return nil, stateErr
		}
		reqBody["state"] = state
	}
	if dueOn := getStringInput(inputs, "due_on"); dueOn != "" {
		reqBody["due_on"] = dueOn
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/milestones/%d", apiBase, owner, repo, milestoneNumber)
	result, err := p.doRESTRequest(ctx, client, http.MethodPatch, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("updating milestone: %w", err)
	}
	return actionOutput("update_milestone", result), nil
}

// ─── Delete Milestone ────────────────────────────────────────────────────────

func (p *Provider) executeDeleteMilestone(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	milestoneNumber, ok := getIntInput(inputs, "milestone_number")
	if !ok || milestoneNumber == 0 {
		return nil, requiredInputError("delete_milestone", "milestone_number", inputs, "")
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/milestones/%d", apiBase, owner, repo, milestoneNumber)
	result, err := p.doRESTRequest(ctx, client, http.MethodDelete, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("deleting milestone: %w", err)
	}
	return actionOutput("delete_milestone", result), nil
}
