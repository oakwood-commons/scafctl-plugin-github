// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/oakwood-commons/httpc"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
)

func escapeOwnerRepo(operation, owner, repo string) (string, string, error) {
	escapedOwner, err := escapePathSegment(operation, "owner", owner)
	if err != nil {
		return "", "", err
	}
	escapedRepo, err := escapePathSegment(operation, "repo", repo)
	if err != nil {
		return "", "", err
	}
	return escapedOwner, escapedRepo, nil
}

// ─── List Labels ─────────────────────────────────────────────────────────────

func (p *Provider) executeListLabels(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	escapedOwner, escapedRepo, err := escapeOwnerRepo("list_labels", owner, repo)
	if err != nil {
		return nil, err
	}
	perPage := getPerPage(inputs)
	restURL := fmt.Sprintf("%s/repos/%s/%s/labels?per_page=%d", apiBase, escapedOwner, escapedRepo, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("listing labels: %w", err)
	}
	return readOutput(result), nil
}

// ─── Create Label ────────────────────────────────────────────────────────────

func (p *Provider) executeCreateLabel(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	name := getStringInput(inputs, "label_name")
	if name == "" {
		return nil, requiredInputError("create_label", "label_name", inputs, "")
	}

	upsert, _, err := extractOptionalBool(inputs, "create_label", "upsert")
	if err != nil {
		return nil, err
	}
	color, err := extractOptionalString(inputs, "create_label", "color")
	if err != nil {
		return nil, err
	}
	desc, err := extractOptionalString(inputs, "create_label", "label_description")
	if err != nil {
		return nil, err
	}
	rawDesc, hasDesc := inputs["label_description"]
	descProvided := hasDesc && rawDesc != nil

	escapedOwner, escapedRepo, err := escapeOwnerRepo("create_label", owner, repo)
	if err != nil {
		return nil, err
	}
	escapedName, err := escapePathSegment("create_label", "label_name", name)
	if err != nil {
		return nil, err
	}

	reqBody := map[string]any{
		"name": name,
	}
	if color != "" {
		reqBody["color"] = color
	}
	if desc != "" {
		reqBody["description"] = desc
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/labels", apiBase, escapedOwner, escapedRepo)
	result, err := p.doRESTRequest(ctx, client, http.MethodPost, restURL, reqBody)
	if err != nil {
		var re *restError
		if upsert && errors.As(err, &re) && re.StatusCode == http.StatusUnprocessableEntity {
			patchBody := map[string]any{}
			if color != "" {
				patchBody["color"] = color
			}
			if descProvided {
				patchBody["description"] = desc
			}
			patchURL := fmt.Sprintf("%s/repos/%s/%s/labels/%s", apiBase, escapedOwner, escapedRepo, escapedName)
			patchResult, patchErr := p.doRESTRequest(ctx, client, http.MethodPatch, patchURL, patchBody)
			if patchErr != nil {
				var patchRE *restError
				if errors.As(patchErr, &patchRE) && patchRE.StatusCode == http.StatusNotFound {
					return nil, fmt.Errorf("creating label failed (%w); updating existing label failed (%w)", err, patchErr)
				}
				return nil, fmt.Errorf("updating existing label (%w) after create failed (%w)", patchErr, err)
			}
			return actionOutput("create_label", patchResult), nil
		}
		return nil, fmt.Errorf("creating label: %w", err)
	}
	return actionOutput("create_label", result), nil
}

// ─── Update Label ────────────────────────────────────────────────────────────

func (p *Provider) executeUpdateLabel(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	name := getStringInput(inputs, "label_name")
	if name == "" {
		return nil, requiredInputError("update_label", "label_name", inputs, "")
	}

	escapedOwner, escapedRepo, err := escapeOwnerRepo("update_label", owner, repo)
	if err != nil {
		return nil, err
	}
	escapedName, err := escapePathSegment("update_label", "label_name", name)
	if err != nil {
		return nil, err
	}

	newName, err := extractOptionalString(inputs, "update_label", "new_label_name")
	if err != nil {
		return nil, err
	}
	if newName != "" {
		if _, err := escapePathSegment("update_label", "new_label_name", newName); err != nil {
			return nil, err
		}
	}
	color, err := extractOptionalString(inputs, "update_label", "color")
	if err != nil {
		return nil, err
	}
	desc, err := extractOptionalString(inputs, "update_label", "label_description")
	if err != nil {
		return nil, err
	}
	rawDesc, hasDesc := inputs["label_description"]

	reqBody := map[string]any{}
	if newName != "" {
		reqBody["new_name"] = newName
	}
	if color != "" {
		reqBody["color"] = color
	}
	if hasDesc && rawDesc != nil {
		reqBody["description"] = desc
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/labels/%s", apiBase, escapedOwner, escapedRepo, escapedName)
	result, err := p.doRESTRequest(ctx, client, http.MethodPatch, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("updating label: %w", err)
	}
	return actionOutput("update_label", result), nil
}

// ─── Delete Label ────────────────────────────────────────────────────────────

func (p *Provider) executeDeleteLabel(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	name := getStringInput(inputs, "label_name")
	if name == "" {
		return nil, requiredInputError("delete_label", "label_name", inputs, "")
	}

	escapedOwner, escapedRepo, err := escapeOwnerRepo("delete_label", owner, repo)
	if err != nil {
		return nil, err
	}
	escapedName, err := escapePathSegment("delete_label", "label_name", name)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/labels/%s", apiBase, escapedOwner, escapedRepo, escapedName)
	result, err := p.doRESTRequest(ctx, client, http.MethodDelete, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("deleting label: %w", err)
	}
	return actionOutput("delete_label", result), nil
}

// ─── Add Labels to Issue ─────────────────────────────────────────────────────

func (p *Provider) executeAddLabelsToIssue(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	number, ok := getIntInput(inputs, "number")
	if !ok || number == 0 {
		return nil, requiredInputError("add_labels_to_issue", "number", inputs, "")
	}
	labels := getStringSliceInput(inputs, "labels")
	if len(labels) == 0 {
		return nil, requiredInputError("add_labels_to_issue", "labels", inputs, "")
	}

	escapedOwner, escapedRepo, err := escapeOwnerRepo("add_labels_to_issue", owner, repo)
	if err != nil {
		return nil, err
	}

	reqBody := map[string]any{
		"labels": labels,
	}
	restURL := fmt.Sprintf("%s/repos/%s/%s/issues/%d/labels", apiBase, escapedOwner, escapedRepo, number)
	result, err := p.doRESTRequest(ctx, client, http.MethodPost, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("adding labels to issue: %w", err)
	}
	return actionOutput("add_labels_to_issue", result), nil
}

// ─── Remove Label from Issue ─────────────────────────────────────────────────

func (p *Provider) executeRemoveLabelFromIssue(ctx context.Context, client *httpc.Client, apiBase, owner, repo string, inputs map[string]any) (*sdkprovider.Output, error) {
	number, ok := getIntInput(inputs, "number")
	if !ok || number == 0 {
		return nil, requiredInputError("remove_label_from_issue", "number", inputs, "")
	}
	labelName := getStringInput(inputs, "label_name")
	if labelName == "" {
		return nil, requiredInputError("remove_label_from_issue", "label_name", inputs, "")
	}

	escapedOwner, escapedRepo, err := escapeOwnerRepo("remove_label_from_issue", owner, repo)
	if err != nil {
		return nil, err
	}
	escapedName, err := escapePathSegment("remove_label_from_issue", "label_name", labelName)
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/repos/%s/%s/issues/%d/labels/%s", apiBase, escapedOwner, escapedRepo, number, escapedName)
	result, err := p.doRESTRequest(ctx, client, http.MethodDelete, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("removing label from issue: %w", err)
	}
	return actionOutput("remove_label_from_issue", result), nil
}
