package ship

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// Host is the code host the merge step talks to, bound to the job's
// repository. *forge.Repo is one.
type Host interface {
	FindPR(ctx context.Context, branch string) (*forge.PRRef, error)
	Comments(ctx context.Context, number int) ([]forge.Comment, error)
	PostComment(ctx context.Context, number int, body string) error
	EnsureLabel(ctx context.Context, name, color, description string) (forge.Label, error)
	AddLabels(ctx context.Context, number int, labels ...forge.Label) error
	RemoveLabel(ctx context.Context, number int, label forge.Label) error
}

// MergeOptions configures the merge step.
type MergeOptions struct {
	// Control is the control directory, where review.json, result.md and
	// ship.json live.
	Control string
	// Branch is the job's branch, whose pull request is merged.
	Branch string
	// AutoMerge is M_FACTORY_AUTO_MERGE: false leaves every pull request open.
	AutoMerge bool
	// WithoutReview merges with no review.json, for presets with no review
	// step. Otherwise a missing review leaves the pull request open.
	WithoutReview bool
	// RequireGate requires a valid merge-gate.json before auto-merging. When
	// false, a missing merge-gate.json is ignored for presets without a gate,
	// while a present merge-gate.json is always validated and enforced.
	RequireGate bool
	Host        Host
	Log         io.Writer
}

// Merge hands the job's pull request to the control plane, which waits for its
// checks and merges it when auto-merge is on, the review accepted the change
// and every check passed. The step writes what it found to ship.json and ends
// at once, so the runner's slot is free while CI runs. result.md says whether
// the pull request will merge or stays open, and why.
//
// A pull request that a person already merged or closed is recorded and not
// handed over. With no pull request, the step does nothing.
func Merge(ctx context.Context, options MergeOptions) error {
	if options.Log == nil {
		options.Log = io.Discard
	}
	pr, found, err := findPR(ctx, options)
	if err != nil {
		return err
	}
	if !found {
		// The publish step opened nothing, because the work needed no change.
		fmt.Fprintln(options.Log, "No pull request to merge")
		return nil
	}
	switch pr.State {
	case forge.StateMerged:
		fmt.Fprintf(options.Log, "Pull request #%d is already merged\n", pr.Number)
		return writeResult(options.Control, "Merged: "+pr.URL)
	case forge.StateClosed:
		fmt.Fprintf(options.Log, "Pull request #%d was closed without merging\n", pr.Number)
		return writeResult(options.Control, "Closed without merging: "+pr.URL)
	}
	request, gate, hasGate := shipRequest(options)
	request.Head = pr.Head
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if err := writeControlFileAtomic(filepath.Join(options.Control, protocol.ShipFile), body); err != nil {
		return err
	}
	reason := Blocker(options.AutoMerge, request)
	if hasGate {
		comment := FormatGateComment(gate, pr.Head, reason == "", reason)
		comments, err := options.Host.Comments(ctx, pr.Number)
		if err != nil {
			fmt.Fprintf(options.Log, "Could not read the comments on pull request #%d: %v\n", pr.Number, err)
		}
		if shouldCommentGate(prComments(comments), comment, pr.Head) {
			if err := options.Host.PostComment(ctx, pr.Number, comment); err != nil {
				fmt.Fprintf(options.Log, "Could not post merge gate comment on pull request #%d: %v\n", pr.Number, err)
			}
		} else {
			fmt.Fprintf(options.Log, "Pull request #%d already has a merge gate comment for this outcome; skipping duplicate comment\n", pr.Number)
		}
		applyGateLabel(ctx, options, pr, gate, reason == "")
	}
	if reason != "" {
		fmt.Fprintf(options.Log, "Pull request #%d stays open: %s. M-Factory still watches its checks.\n", pr.Number, reason)
		return writeResult(options.Control, fmt.Sprintf("Left open: %s. %s", strings.TrimRight(reason, ". "), pr.URL))
	}
	fmt.Fprintf(options.Log, "Pull request #%d merges once its checks pass. M-Factory waits for them, not this runner.\n", pr.Number)
	return writeResult(options.Control, "Merges once its checks pass: "+pr.URL)
}

// shipRequest is what the step found: the review's verdict, the merge gate's
// judgment when present, or why the pull request must stay open.
func shipRequest(options MergeOptions) (protocol.Ship, Gate, bool) {
	request := protocol.Ship{WithoutReview: options.WithoutReview}
	if !options.AutoMerge {
		request.Hold = "auto-merge is off"
	}
	review, err := ReadReview(options.Control)
	switch {
	case errors.Is(err, ErrNoReview) && options.WithoutReview:
	case err != nil:
		if request.Hold == "" {
			request.Hold = err.Error()
		}
	default:
		request.Verdict = review.Verdict
		if request.Hold == "" {
			request.Hold = mergeBlocker(review)
		}
	}
	gate, gateErr := ReadGate(options.Control)
	switch {
	case errors.Is(gateErr, ErrNoGate) && !options.RequireGate:
		return request, Gate{}, false
	case gateErr != nil:
		if request.Hold == "" {
			request.Hold = gateErr.Error()
		}
		return request, Gate{}, false
	default:
		request.MergeGateDecision = gate.Decision
		request.MergeGateRisk = gate.Risk
		request.MergeGateReason = gate.Reason
		if blocker := gateBlocker(gate); blocker != "" && request.Hold == "" {
			request.Hold = blocker
		}
		return request, gate, true
	}
}

// Blocker says why a pull request must stay open, or "" when it may merge
// once its checks pass. It needs auto-merge on and an accepted review, or no
// review at all in a preset without one. The control plane asks it again with
// its own gitea.auto_merge, so no step can merge what the settings forbid.
func Blocker(autoMerge bool, request protocol.Ship) string {
	if !autoMerge {
		return "auto-merge is off"
	}
	if request.Hold != "" {
		return request.Hold
	}
	if request.MergeGateDecision != "" || request.MergeGateRisk != "" {
		if blocker := gateBlocker(Gate{
			Decision: request.MergeGateDecision,
			Risk:     request.MergeGateRisk,
			Reason:   request.MergeGateReason,
		}); blocker != "" {
			return blocker
		}
	}
	switch {
	case request.Verdict == Accepted:
		return ""
	case request.Verdict == "" && request.WithoutReview:
		return ""
	case request.Verdict == "":
		return ErrNoReview.Error()
	default:
		return mergeBlocker(Review{Verdict: request.Verdict})
	}
}

// findPR finds the pull request on the job's branch, in whatever state.
func findPR(ctx context.Context, options MergeOptions) (*forge.PRRef, bool, error) {
	pr, err := options.Host.FindPR(ctx, options.Branch)
	if err != nil {
		return nil, false, fmt.Errorf("find the pull request: %w", err)
	}
	return pr, pr != nil, nil
}

func prComments(comments []forge.Comment) []prComment {
	found := make([]prComment, len(comments))
	for i, comment := range comments {
		found[i] = prComment{Body: comment.Body}
	}
	return found
}

func writeResult(control, text string) error {
	return writeControlFileAtomic(filepath.Join(control, "result.md"), []byte(text+"\n"))
}

// applyGateLabel attaches the current merge-gate outcome label to the pull
// request on a best-effort basis, creating the label if it does not yet exist
// and removing any stale merge-gate outcome labels from earlier runs.
func applyGateLabel(ctx context.Context, options MergeOptions, pr *forge.PRRef, gate Gate, willAutoMerge bool) {
	name, color, description := GateLabel(gate, willAutoMerge, options.AutoMerge)
	hasTarget := false
	var stale []forge.Label
	for _, existing := range pr.Labels {
		if existing.Name == name {
			hasTarget = true
		} else if isGateLabel(existing.Name) {
			stale = append(stale, existing)
		}
	}
	if !hasTarget {
		label, err := options.Host.EnsureLabel(ctx, name, color, description)
		if err != nil {
			fmt.Fprintf(options.Log, "Could not create merge gate label %q: %v\n", name, err)
		} else if err := options.Host.AddLabels(ctx, pr.Number, label); err != nil {
			fmt.Fprintf(options.Log, "Could not label pull request #%d with %q: %v\n", pr.Number, name, err)
		}
	}
	for _, old := range stale {
		if err := options.Host.RemoveLabel(ctx, pr.Number, old); err != nil {
			fmt.Fprintf(options.Log, "Could not remove stale merge gate label %q from pull request #%d: %v\n", old.Name, pr.Number, err)
		}
	}
}
