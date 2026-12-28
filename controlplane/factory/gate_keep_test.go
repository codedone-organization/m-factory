package factory

import (
	"slices"
	"strings"
	"testing"
)

func TestGateKeepNamesControlFilesForTheCheckpoint(t *testing.T) {
	files := map[string]string{
		"presets/bdd.yaml": `description: Keeps the checksum.
steps:
  - name: checkout
    run: checkout.sh
  - name: spec
    run: spec.sh
  - name: approve
    gate:
      message: Approve?
      details: scenarios.md
      keep: [bdd-checksum, bdd-commit]
  - name: develop
    run: develop.sh
`,
		"presets/bdd-child.yaml": `extends: bdd
steps:
  - name: approve
    gate:
      keep: [bdd-checksum]
`,
	}
	loaded, err := Load(writeFiles(t, files))
	if err != nil {
		t.Fatal(err)
	}
	if gate := loaded.Presets["bdd"].Steps[2].Gate; gate == nil || !slices.Equal(gate.Keep, []string{"bdd-checksum", "bdd-commit"}) {
		t.Fatalf("gate = %+v", gate)
	}
	if gate := loaded.Presets["bdd-child"].Steps[2].Gate; gate == nil || !slices.Equal(gate.Keep, []string{"bdd-checksum"}) || gate.Details != "scenarios.md" {
		t.Fatalf("child gate = %+v", gate)
	}

	for _, tc := range []struct{ name, keep, want string }{
		{"path traversal", "      keep: [../secret]\n", "invalid gate keep filename"},
		{"not a list", "      keep: bdd-checksum\n", "gate keep must be a list of filenames"},
		{"not strings", "      keep: [[a]]\n", "gate keep must be a list of filenames"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pipeline := "description: Bad.\nsteps:\n  - name: checkout\n    run: true\n  - name: approve\n    gate:\n      message: Go?\n" + tc.keep + "  - name: develop\n    run: true\n"
			if _, err := Load(writeFiles(t, map[string]string{"presets/default.yaml": pipeline})); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Load() err = %v, want %q", err, tc.want)
			}
		})
	}
}
