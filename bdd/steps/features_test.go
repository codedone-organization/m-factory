package steps

// The BDD scenarios in ../features/*.feature run here with godog. Each
// scenario is a subtest of its own, so steps get the scenario's *testing.T
// (temporary directories, cleanup) and a failing step fails exactly that
// scenario.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	gherkin "github.com/cucumber/gherkin/go/v42"
	"github.com/cucumber/godog"
	messages "github.com/cucumber/messages/go/v34"
)

func TestFeatures(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("..", "features", "*.feature"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no features: %v", err)
	}
	sort.Strings(paths)
	for _, path := range paths {
		t.Run(strings.TrimSuffix(filepath.Base(path), ".feature"), func(t *testing.T) {
			for _, scenario := range scenarioLines(t, path) {
				t.Run(scenario.name, func(t *testing.T) {
					runScenario(t, scenarioFile(t, path, scenario.drop), scenario.line)
				})
			}
		})
	}
}

// scenario is one runnable scenario of a feature file: a Scenario, or one
// Examples row of a Scenario Outline. line is the scenario's line, which godog
// filters on, and drop the other rows of an outline's examples, which the
// file it runs leaves out so that only this row runs.
type scenario struct {
	name string
	line int64
	drop map[int64]bool
}

func scenarioLines(t *testing.T, path string) []scenario {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	document, err := gherkin.ParseGherkinDocument(bytes.NewReader(body), (&messages.Incrementing{}).NewId)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var found []scenario
	add := func(definition *messages.Scenario) {
		if len(definition.Examples) == 0 {
			found = append(found, scenario{definition.Name, definition.Location.Line, nil})
			return
		}
		var rows []*messages.TableRow
		for _, examples := range definition.Examples {
			rows = append(rows, examples.TableBody...)
		}
		for _, row := range rows {
			cells := make([]string, len(row.Cells))
			for index, cell := range row.Cells {
				cells[index] = cell.Value
			}
			drop := map[int64]bool{}
			for _, other := range rows {
				if other != row {
					drop[other.Location.Line] = true
				}
			}
			found = append(found, scenario{definition.Name + " [" + strings.Join(cells, "|") + "]", definition.Location.Line, drop})
		}
	}
	for _, child := range document.Feature.Children {
		if child.Scenario != nil {
			add(child.Scenario)
		}
		if child.Rule != nil {
			for _, ruleChild := range child.Rule.Children {
				if ruleChild.Scenario != nil {
					add(ruleChild.Scenario)
				}
			}
		}
	}
	return found
}

// scenarioFile is the feature file to run: path itself, or a copy without the
// lines in drop, which keeps every other line where it was.
func scenarioFile(t *testing.T, path string, drop map[int64]bool) string {
	t.Helper()
	if len(drop) == 0 {
		return path
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(body), "\n")
	for index := range lines {
		if drop[int64(index+1)] {
			lines[index] = ""
		}
	}
	copied := filepath.Join(t.TempDir(), filepath.Base(path))
	writeFile(t, copied, strings.Join(lines, "\n"), 0o600)
	return copied
}

// runScenario runs the one scenario at path:line in this goroutine, so a
// step's t.Fatal ends the scenario's subtest.
func runScenario(t *testing.T, path string, line int64) {
	location := fmt.Sprintf("%s:%d", path, line)
	world := &world{t: t}
	ran := 0
	var output bytes.Buffer
	suite := godog.TestSuite{
		Name: location,
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			ctx.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
				ran++
				return ctx, nil
			})
			world.register(ctx)
		},
		Options: &godog.Options{
			Format:   "progress",
			Output:   &output,
			Paths:    []string{location},
			Strict:   true,
			NoColors: true,
		},
	}
	if status := suite.Run(); status != 0 {
		t.Fatalf("scenario %s failed (godog status %d):\n%s", location, status, output.String())
	}
	if ran != 1 {
		t.Fatalf("%s ran %d scenarios, want exactly 1", location, ran)
	}
}
