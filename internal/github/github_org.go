// Copyright 2025-2026 Oakwood Commons
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/oakwood-commons/httpc"
	sdkprovider "github.com/oakwood-commons/scafctl-plugin-sdk/provider"
)

const maxOrgCustomPropertyAllowedValues = 200

// orgRulesetsURL validates and builds the organization rulesets REST endpoint URL.
func orgRulesetsURL(operation, apiBase, owner string) (string, error) {
	escapedOwner, err := escapePathSegment(operation, "owner", strings.ToLower(strings.TrimSpace(owner)))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s/orgs/%s/rulesets", apiBase, escapedOwner), nil
}

// escapeOrgOwner validates and URL-escapes the organization login path segment.
func escapeOrgOwner(operation, owner string) (string, error) {
	return escapePathSegment(operation, "owner", strings.TrimSpace(owner))
}

// requireTrimmedPathSegment extracts a required non-empty string input, trims
// surrounding whitespace, and returns both the trimmed value and its escaped
// single REST path segment form.
func requireTrimmedPathSegment(inputs map[string]any, operation, key string) (string, string, error) {
	raw, exists := inputs[key]
	if !exists || raw == nil {
		return "", "", requiredInputError(operation, key, inputs, "")
	}
	s, ok := raw.(string)
	if !ok {
		return "", "", fmt.Errorf("%s: '%s' must be a string, got %T", operation, key, raw)
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return "", "", requiredInputError(operation, key, inputs, "")
	}
	escaped, err := escapePathSegment(operation, key, trimmed)
	if err != nil {
		return "", "", err
	}
	return trimmed, escaped, nil
}

// parsePositiveInt converts a numeric element to an integer >= 1.
func parsePositiveInt(v any) (int, bool) {
	val, ok := getIntInput(map[string]any{"v": v}, "v")
	if !ok || val < 1 {
		return 0, false
	}
	return val, true
}

// extractPositiveIntSlice validates an optional array of positive integers.
// The second return value reports whether the key was explicitly provided (non-nil).
func extractPositiveIntSlice(inputs map[string]any, operation, key string) ([]int, bool, error) {
	raw, exists := inputs[key]
	if !exists || raw == nil {
		return nil, false, nil
	}

	switch typed := raw.(type) {
	case []any:
		if len(typed) == 0 {
			return nil, true, fmt.Errorf("%s: '%s' must be a non-empty array of integers >= 1", operation, key)
		}
		out := make([]int, 0, len(typed))
		for i, item := range typed {
			val, ok := parsePositiveInt(item)
			if !ok {
				return nil, true, fmt.Errorf("%s: %s[%d] must be an integer >= 1", operation, key, i)
			}
			out = append(out, val)
		}
		return out, true, nil
	case []int:
		if len(typed) == 0 {
			return nil, true, fmt.Errorf("%s: '%s' must be a non-empty array of integers >= 1", operation, key)
		}
		out := make([]int, 0, len(typed))
		for i, val := range typed {
			if val < 1 {
				return nil, true, fmt.Errorf("%s: %s[%d] must be an integer >= 1", operation, key, i)
			}
			out = append(out, val)
		}
		return out, true, nil
	case []int64:
		if len(typed) == 0 {
			return nil, true, fmt.Errorf("%s: '%s' must be a non-empty array of integers >= 1", operation, key)
		}
		out := make([]int, 0, len(typed))
		for i, item := range typed {
			val, ok := parsePositiveInt(item)
			if !ok {
				return nil, true, fmt.Errorf("%s: %s[%d] must be an integer >= 1", operation, key, i)
			}
			out = append(out, val)
		}
		return out, true, nil
	case []float64:
		if len(typed) == 0 {
			return nil, true, fmt.Errorf("%s: '%s' must be a non-empty array of integers >= 1", operation, key)
		}
		out := make([]int, 0, len(typed))
		for i, item := range typed {
			val, ok := parsePositiveInt(item)
			if !ok {
				return nil, true, fmt.Errorf("%s: %s[%d] must be an integer >= 1", operation, key, i)
			}
			out = append(out, val)
		}
		return out, true, nil
	default:
		return nil, true, fmt.Errorf("%s: '%s' must be an array of integers, got %T", operation, key, raw)
	}
}

// ─── Organization Rulesets (REST) ────────────────────────────────────────────

func (p *Provider) executeListOrgRulesets(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := orgRulesetsURL("list_org_rulesets", apiBase, owner)
	if err != nil {
		return nil, err
	}
	return p.executeScopedListRulesets(ctx, client, "list_org_rulesets", baseURL, inputs)
}

func (p *Provider) executeGetOrgRuleset(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := orgRulesetsURL("get_org_ruleset", apiBase, owner)
	if err != nil {
		return nil, err
	}
	return p.executeScopedGetRuleset(ctx, client, "get_org_ruleset", baseURL, inputs)
}

func (p *Provider) executeCreateOrgRuleset(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := orgRulesetsURL("create_org_ruleset", apiBase, owner)
	if err != nil {
		return nil, err
	}
	return p.executeScopedCreateRuleset(ctx, client, "create_org_ruleset", baseURL, inputs)
}

func (p *Provider) executeUpdateOrgRuleset(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := orgRulesetsURL("update_org_ruleset", apiBase, owner)
	if err != nil {
		return nil, err
	}
	return p.executeScopedUpdateRuleset(ctx, client, "update_org_ruleset", baseURL, inputs)
}

func (p *Provider) executeDeleteOrgRuleset(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := orgRulesetsURL("delete_org_ruleset", apiBase, owner)
	if err != nil {
		return nil, err
	}
	return p.executeScopedDeleteRuleset(ctx, client, "delete_org_ruleset", baseURL, inputs)
}

func (p *Provider) executeCreateOrUpdateOrgRuleset(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	baseURL, err := orgRulesetsURL("create_or_update_org_ruleset", apiBase, owner)
	if err != nil {
		return nil, err
	}
	return p.executeScopedCreateOrUpdateRuleset(ctx, client, "create_or_update_org_ruleset", baseURL, "Organization", inputs)
}

// ─── Organization Actions Variables (REST) ───────────────────────────────────

func (p *Provider) executeListOrgVariables(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	escapedOwner, err := escapeOrgOwner("list_org_variables", owner)
	if err != nil {
		return nil, err
	}
	perPage := getPerPage(inputs)
	restURL := fmt.Sprintf("%s/orgs/%s/actions/variables?per_page=%d", apiBase, escapedOwner, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("list_org_variables: %w", err)
	}
	return readOutput(result), nil
}

func (p *Provider) executeCreateOrUpdateOrgVariable(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "create_or_update_org_variable"

	escapedOwner, err := escapeOrgOwner(op, owner)
	if err != nil {
		return nil, err
	}
	varName, escapedVarName, err := requireTrimmedPathSegment(inputs, op, "variable_name")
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

	var vis string
	var visExplicit bool
	if rawVis, hasVis := inputs["variable_visibility"]; hasVis && rawVis != nil {
		rawVisStr, ok := rawVis.(string)
		if !ok {
			return nil, fmt.Errorf("%s: 'variable_visibility' must be a string, got %T", op, rawVis)
		}
		vis = strings.ToLower(strings.TrimSpace(rawVisStr))
		switch vis {
		case "all", "private", "selected":
			visExplicit = true
		default:
			return nil, fmt.Errorf("%s: invalid 'variable_visibility' %q: must be one of all, private, selected", op, rawVisStr)
		}
	}

	repoIDs, hasRepoIDs, err := extractPositiveIntSlice(inputs, op, "selected_repository_ids")
	if err != nil {
		return nil, err
	}
	if visExplicit && vis == "selected" && !hasRepoIDs {
		return nil, requiredInputError(op, "selected_repository_ids", inputs, "required when variable_visibility is 'selected'")
	}
	if hasRepoIDs && !visExplicit {
		return nil, fmt.Errorf("%s: 'selected_repository_ids' requires 'variable_visibility' to be \"selected\"", op)
	}
	if hasRepoIDs && vis != "selected" {
		return nil, fmt.Errorf("%s: 'selected_repository_ids' cannot be set when 'variable_visibility' is %q", op, vis)
	}

	patchBody := map[string]any{
		"name":  varName,
		"value": varValue,
	}
	if visExplicit {
		patchBody["visibility"] = vis
	}
	if len(repoIDs) > 0 {
		patchBody["selected_repository_ids"] = repoIDs
	}

	updateURL := fmt.Sprintf("%s/orgs/%s/actions/variables/%s", apiBase, escapedOwner, escapedVarName)
	_, err = p.doRESTRequest(ctx, client, http.MethodPatch, updateURL, patchBody)
	if err != nil {
		var re *restError
		if !errors.As(err, &re) || re.StatusCode != http.StatusNotFound {
			return nil, fmt.Errorf("%s: updating variable: %w", op, err)
		}

		createVis := "private"
		if visExplicit {
			createVis = vis
		}
		createBody := map[string]any{
			"name":       varName,
			"value":      varValue,
			"visibility": createVis,
		}
		if len(repoIDs) > 0 {
			createBody["selected_repository_ids"] = repoIDs
		}

		createURL := fmt.Sprintf("%s/orgs/%s/actions/variables", apiBase, escapedOwner)
		result, createErr := p.doRESTRequest(ctx, client, http.MethodPost, createURL, createBody)
		if createErr != nil {
			return nil, fmt.Errorf("%s: creating variable: %w", op, createErr)
		}
		if m, isMap := result.(map[string]any); isMap && len(m) == 0 {
			result = map[string]any{"created": true}
		}
		return actionOutput(op, result), nil
	}

	return actionOutput(op, map[string]any{"updated": true}), nil
}

func (p *Provider) executeDeleteOrgVariable(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "delete_org_variable"

	escapedOwner, err := escapeOrgOwner(op, owner)
	if err != nil {
		return nil, err
	}
	_, escapedVarName, err := requireTrimmedPathSegment(inputs, op, "variable_name")
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/orgs/%s/actions/variables/%s", apiBase, escapedOwner, escapedVarName)
	result, err := p.doRESTRequest(ctx, client, http.MethodDelete, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return actionOutput(op, result), nil
}

// ─── Organization Actions Secrets Metadata (REST) ────────────────────────────

func (p *Provider) executeListOrgSecrets(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "list_org_secrets"

	escapedOwner, err := escapeOrgOwner(op, owner)
	if err != nil {
		return nil, err
	}
	perPage := getPerPage(inputs)
	restURL := fmt.Sprintf("%s/orgs/%s/actions/secrets?per_page=%d", apiBase, escapedOwner, perPage)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return readOutput(sanitizeOrgSecretsResult(result)), nil
}

// sanitizeOrgSecretsResult defensively strips any value or encrypted_value fields
// from secret metadata records so list_org_secrets never surfaces secret material.
func sanitizeOrgSecretsResult(result any) any {
	root, ok := result.(map[string]any)
	if !ok {
		return result
	}
	rawSecrets, hasSecrets := root["secrets"]
	if !hasSecrets {
		return result
	}
	items, ok := rawSecrets.([]any)
	if !ok {
		return result
	}

	rootCopy := make(map[string]any, len(root))
	for k, v := range root {
		rootCopy[k] = v
	}
	sanitized := make([]any, 0, len(items))
	for _, item := range items {
		secretMap, isMap := item.(map[string]any)
		if !isMap || secretMap == nil {
			sanitized = append(sanitized, item)
			continue
		}
		entryCopy := make(map[string]any, len(secretMap))
		for k, v := range secretMap {
			if k == "value" || k == "encrypted_value" {
				continue
			}
			entryCopy[k] = v
		}
		sanitized = append(sanitized, entryCopy)
	}
	rootCopy["secrets"] = sanitized
	return rootCopy
}

// ─── Organization Custom Property Definitions (REST) ─────────────────────────

func (p *Provider) executeListOrgCustomProperties(ctx context.Context, client *httpc.Client, apiBase, owner string) (*sdkprovider.Output, error) {
	const op = "list_org_custom_properties"

	escapedOwner, err := escapeOrgOwner(op, owner)
	if err != nil {
		return nil, err
	}
	restURL := fmt.Sprintf("%s/orgs/%s/properties/schema", apiBase, escapedOwner)
	result, err := p.doRESTRequest(ctx, client, http.MethodGet, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return readOutput(result), nil
}

func (p *Provider) executeCreateOrUpdateOrgCustomProperty(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "create_or_update_org_custom_property"

	escapedOwner, err := escapeOrgOwner(op, owner)
	if err != nil {
		return nil, err
	}
	_, escapedPropName, err := requireTrimmedPathSegment(inputs, op, "property_name")
	if err != nil {
		return nil, err
	}

	rawValType, hasValType := inputs["value_type"]
	if !hasValType || rawValType == nil {
		return nil, requiredInputError(op, "value_type", inputs, "")
	}
	valTypeStr, ok := rawValType.(string)
	if !ok {
		return nil, fmt.Errorf("%s: 'value_type' must be a string, got %T", op, rawValType)
	}
	valType := strings.ToLower(strings.TrimSpace(valTypeStr))
	if valType == "" {
		return nil, requiredInputError(op, "value_type", inputs, "")
	}
	switch valType {
	case "string", "single_select", "multi_select", "true_false", "url":
	default:
		return nil, fmt.Errorf("%s: invalid 'value_type' %q: must be one of string, single_select, multi_select, true_false, url", op, valTypeStr)
	}

	reqBody := map[string]any{
		"value_type": valType,
	}

	if reqVal, hasReq, err := extractOptionalBool(inputs, op, "required"); err != nil {
		return nil, err
	} else if hasReq {
		reqBody["required"] = reqVal
	}

	if rawDesc, hasDesc := inputs["description"]; hasDesc && rawDesc != nil {
		desc, err := extractOptionalString(inputs, op, "description")
		if err != nil {
			return nil, err
		}
		reqBody["description"] = desc
	}

	var allowedValues []string
	if rawAllowed, hasAllowed := inputs["allowed_values"]; hasAllowed && rawAllowed != nil {
		allowedValues, err = extractStrictStringSlice(inputs, op, "allowed_values")
		if err != nil {
			return nil, err
		}
		if len(allowedValues) == 0 {
			return nil, fmt.Errorf("%s: 'allowed_values' must be a non-empty array of strings", op)
		}
		if len(allowedValues) > maxOrgCustomPropertyAllowedValues {
			return nil, fmt.Errorf("%s: 'allowed_values' must have at most %d items, got %d", op, maxOrgCustomPropertyAllowedValues, len(allowedValues))
		}
		if valType != "single_select" && valType != "multi_select" {
			return nil, fmt.Errorf("%s: 'allowed_values' is only allowed when 'value_type' is single_select or multi_select, got %q", op, valType)
		}
		reqBody["allowed_values"] = allowedValues
	} else if valType == "single_select" || valType == "multi_select" {
		return nil, requiredInputError(op, "allowed_values", inputs, "required when value_type is '"+valType+"'")
	}

	if rawDefault, hasDefault := inputs["default_value"]; hasDefault {
		if rawDefault == nil {
			reqBody["default_value"] = nil
		} else if valType == "multi_select" {
			defaultSlice, sliceErr := extractStrictStringSlice(inputs, op, "default_value")
			if sliceErr != nil {
				return nil, sliceErr
			}
			if len(defaultSlice) == 0 {
				return nil, fmt.Errorf("%s: 'default_value' must be a non-empty array of strings", op)
			}
			for _, v := range defaultSlice {
				if !slices.Contains(allowedValues, v) {
					return nil, fmt.Errorf("%s: 'default_value' entry %q must be one of 'allowed_values'", op, v)
				}
			}
			reqBody["default_value"] = defaultSlice
		} else {
			defaultStr, ok := rawDefault.(string)
			if !ok {
				return nil, fmt.Errorf("%s: 'default_value' must be a string when 'value_type' is %q, got %T", op, valType, rawDefault)
			}
			trimmedDefault := strings.TrimSpace(defaultStr)
			if trimmedDefault == "" {
				return nil, fmt.Errorf("%s: 'default_value' must be a non-empty string", op)
			}
			switch valType {
			case "true_false":
				if trimmedDefault != "true" && trimmedDefault != "false" {
					return nil, fmt.Errorf("%s: 'default_value' for value_type \"true_false\" must be \"true\" or \"false\", got %q", op, defaultStr)
				}
				defaultStr = trimmedDefault
			case "single_select":
				if !slices.Contains(allowedValues, trimmedDefault) {
					return nil, fmt.Errorf("%s: 'default_value' %q must be one of 'allowed_values'", op, defaultStr)
				}
				defaultStr = trimmedDefault
			}
			reqBody["default_value"] = defaultStr
		}
	}

	if rawEditable, hasEditable := inputs["values_editable_by"]; hasEditable && rawEditable != nil {
		editableStr, ok := rawEditable.(string)
		if !ok {
			return nil, fmt.Errorf("%s: 'values_editable_by' must be a string, got %T", op, rawEditable)
		}
		editable := strings.ToLower(strings.TrimSpace(editableStr))
		switch editable {
		case "org_actors", "org_and_repo_actors":
			reqBody["values_editable_by"] = editable
		default:
			return nil, fmt.Errorf("%s: invalid 'values_editable_by' %q: must be one of org_actors, org_and_repo_actors", op, editableStr)
		}
	}

	restURL := fmt.Sprintf("%s/orgs/%s/properties/schema/%s", apiBase, escapedOwner, escapedPropName)
	result, err := p.doRESTRequest(ctx, client, http.MethodPut, restURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return actionOutput(op, result), nil
}

func (p *Provider) executeDeleteOrgCustomProperty(ctx context.Context, client *httpc.Client, apiBase, owner string, inputs map[string]any) (*sdkprovider.Output, error) {
	const op = "delete_org_custom_property"

	escapedOwner, err := escapeOrgOwner(op, owner)
	if err != nil {
		return nil, err
	}
	_, escapedPropName, err := requireTrimmedPathSegment(inputs, op, "property_name")
	if err != nil {
		return nil, err
	}

	restURL := fmt.Sprintf("%s/orgs/%s/properties/schema/%s", apiBase, escapedOwner, escapedPropName)
	result, err := p.doRESTRequest(ctx, client, http.MethodDelete, restURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", op, err)
	}
	return actionOutput(op, result), nil
}
