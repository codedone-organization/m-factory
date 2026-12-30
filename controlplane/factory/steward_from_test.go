package factory

import (
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/shared/protocol"
)

func TestStewardFromMustBeAWorkStepAfterCheckoutWithNoGateAfterIt(t *testing.T) {
	steps := []protocol.Step{
		{Name: "checkout", Run: "checkout.sh"},
		{Name: "spec", Run: "spec.sh"},
		{Name: "approve", Gate: &protocol.Gate{Message: "Approve?"}},
		{Name: "develop", Run: "develop.sh"},
		{Name: "start", Trigger: &protocol.Trigger{Preset: "other"}},
		{Name: "publish", Run: "publish.sh"},
	}
	for name, want := range map[string]string{
		"":         "",
		"develop":  "",
		"publish":  "",
		"missing":  "no step",
		"checkout": "after checkout",
		"spec":     "cannot wait for a person",
		"approve":  "cannot wait for a person",
		"start":    "is a trigger",
	} {
		err := validateStewardFrom(name, steps)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("steward_from %q: err = %v, want %q", name, err, want)
		}
	}
}
