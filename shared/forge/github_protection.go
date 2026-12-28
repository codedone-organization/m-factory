package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// GitHub branch protection comes in two kinds, and M-Factory reads both:
//
//   - Classic branch protection. Its details need repository admin, which no
//     M-Factory account should have, so M-Factory reads what GitHub shows
//     every reader: the ref's update rule from the GraphQL API, whose
//     viewerCanPush says whether push restrictions let this account push or
//     merge.
//   - Rulesets. The rules that apply to a branch, and whether this account
//     may bypass each ruleset (current_user_can_bypass), are readable with
//     read access.
//
// An account is locked out of a branch when classic push restrictions leave
// it out, or an active ruleset restricts updates (or, for direct pushes only,
// requires a pull request) and the account may never bypass it. Anything
// else, including a ruleset whose bypass GitHub does not report, leaves it
// able to push.

// githubRule is one rule that applies to a branch.
type githubRule struct {
	Type      string `json:"type"`
	RulesetID int64  `json:"ruleset_id"`
}

// githubAccess fills access from the branch's classic protection and rulesets.
func (h *githubHost) githubAccess(ctx context.Context, repository string, access Access, repo Repository, info Branch) (Access, error) {
	push := repo.Permissions.Push || repo.Permissions.Maintain || repo.Permissions.Admin
	rules, err := h.branchRules(ctx, repository, access.Branch)
	if err != nil {
		return access, protectionError(err, "rules for branch "+access.Branch)
	}
	bypass := map[int64]string{}
	var updateBlocked, pushBlocked bool
	for _, rule := range rules {
		if rule.Type != "update" && rule.Type != "pull_request" {
			continue
		}
		answer, seen := bypass[rule.RulesetID]
		if !seen {
			if answer, err = h.rulesetBypass(ctx, repository, rule.RulesetID); err != nil {
				return access, protectionError(err, fmt.Sprintf("ruleset %d", rule.RulesetID))
			}
			bypass[rule.RulesetID] = answer
		}
		if answer != "never" {
			continue
		}
		pushBlocked = true
		if rule.Type == "update" {
			updateBlocked = true
		}
	}
	classicBlocked := false
	if info.Protected {
		canPush, ruled, err := h.viewerCanPush(ctx, repository, access.Branch)
		if err != nil {
			return access, protectionError(err, "branch protection of "+access.Branch)
		}
		classicBlocked = ruled && !canPush
	}
	access.Protected = info.Protected || len(rules) > 0
	access.CanMerge = push && !classicBlocked && !updateBlocked
	access.CanPush = access.CanMerge && !pushBlocked
	return access, nil
}

// protectionError says which protection setting the token could not read and
// what it needs, so the check fails closed with a reason.
func protectionError(err error, what string) error {
	var failure *Error
	if errors.As(err, &failure) && (failure.Status == http.StatusForbidden || failure.Status == http.StatusNotFound || failure.Status == http.StatusUnauthorized) {
		copied := *failure
		copied.Detail = fmt.Sprintf("cannot read the %s (%s); the token needs read access to the repository's metadata and administration settings", what, failure.Detail)
		return &copied
	}
	return err
}

// planLacksProtection is GitHub's 403 for a feature the repository's plan does
// not have, such as rulesets or branch protection on a private repository of
// a free organization: "Upgrade to GitHub Pro or make this repository public
// to enable this feature."
func planLacksProtection(err error) bool {
	var failure *Error
	return errors.As(err, &failure) && failure.Status == http.StatusForbidden &&
		strings.Contains(failure.Detail, "Upgrade to GitHub") && strings.Contains(failure.Detail, "to enable this feature")
}

// branchRules lists the active ruleset rules that apply to branch.
func (h *githubHost) branchRules(ctx context.Context, repository, branch string) ([]githubRule, error) {
	var rules []githubRule
	for page := 1; ; page++ {
		var found []githubRule
		query := h.paged(url.Values{}, page)
		header, err := h.do(ctx, "read branch rules", http.MethodGet, repoPath(repository)+"/rules/branches/"+url.PathEscape(branch), query, nil, &found)
		if planLacksProtection(err) {
			// A private repository on a free plan cannot have rulesets, so
			// none applies: that is an answer, not a failure to read.
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rules = append(rules, found...)
		if !hasNextPage(header) {
			return rules, nil
		}
	}
}

// rulesetBypass is whether the token's account may bypass a ruleset: always,
// pull_requests_only or never, or "" when GitHub does not say.
func (h *githubHost) rulesetBypass(ctx context.Context, repository string, id int64) (string, error) {
	var ruleset struct {
		Enforcement          string `json:"enforcement"`
		CurrentUserCanBypass string `json:"current_user_can_bypass"`
	}
	if _, err := h.do(ctx, "read ruleset", http.MethodGet, fmt.Sprintf("%s/rulesets/%d", repoPath(repository), id), nil, nil, &ruleset); err != nil {
		return "", err
	}
	if ruleset.Enforcement != "" && ruleset.Enforcement != "active" {
		// An evaluate-only ruleset blocks nothing.
		return "always", nil
	}
	return ruleset.CurrentUserCanBypass, nil
}

const refUpdateRuleQuery = `query($owner: String!, $name: String!, $ref: String!) {
  repository(owner: $owner, name: $name) { ref(qualifiedName: $ref) { refUpdateRule { viewerCanPush } } }
}`

// viewerCanPush asks GitHub whether classic branch protection lets the
// token's account push to branch (which covers merging pull requests into
// it). ruled is false when no classic rule applies.
func (h *githubHost) viewerCanPush(ctx context.Context, repository, branch string) (canPush, ruled bool, err error) {
	owner, name, _ := strings.Cut(repository, "/")
	body := map[string]any{"query": refUpdateRuleQuery, "variables": map[string]string{"owner": owner, "name": name, "ref": "refs/heads/" + branch}}
	var answer struct {
		Data struct {
			Repository *struct {
				Ref *struct {
					RefUpdateRule *struct {
						ViewerCanPush bool `json:"viewerCanPush"`
					} `json:"refUpdateRule"`
				} `json:"ref"`
			} `json:"repository"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if _, err := h.send(ctx, "read branch protection", http.MethodPost, h.graphql, body, &answer); err != nil {
		return false, false, err
	}
	if len(answer.Errors) > 0 {
		return false, false, h.failure(ErrorRequest, "read branch protection", http.StatusForbidden, h.sanitize(answer.Errors[0].Message), nil)
	}
	if answer.Data.Repository == nil || answer.Data.Repository.Ref == nil {
		return false, false, h.failure(ErrorMalformed, "read branch protection", 0, "GitHub did not return the branch "+branch, nil)
	}
	rule := answer.Data.Repository.Ref.RefUpdateRule
	if rule == nil {
		return true, false, nil
	}
	return rule.ViewerCanPush, true, nil
}
