package server

import (
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// triggerView describes a downstream pipeline trigger on /api/v1/pipelines and /api/v1/presets.
type triggerView struct {
	Pipeline string            `json:"pipeline"`
	Preset   string            `json:"preset"`
	Vars     map[string]string `json:"vars,omitempty"`
}

// presetView is what the New job form and Settings show of a pipeline: its name,
// what it does, any inheritance or model overrides, where it is defined, and
// its steps in order.
type presetView struct {
	Name          string                   `json:"name"`
	Description   string                   `json:"description"`
	Usage         []string                 `json:"usage"`
	Source        string                   `json:"source,omitempty"`
	Extends       string                   `json:"extends,omitempty"`
	Harness       string                   `json:"harness,omitempty"`
	Model         string                   `json:"model,omitempty"`
	RunsOn        []string                 `json:"runs_on,omitempty"`
	TimeoutMillis int64                    `json:"timeout_millis,omitempty"`
	Inputs        map[string]factory.Input `json:"inputs,omitempty"`
	OnMerge       []triggerView            `json:"on_merge,omitempty"`
	Steps         []presetStepView         `json:"steps"`
}

// presetStepView is one step on /api/v1/pipelines and /api/v1/presets: its command, any referenced
// factory scripts, timeouts, and the resolved agents it runs.
type presetStepView struct {
	Name              string               `json:"name"`
	Run               string               `json:"run,omitempty"`
	Gate              *protocol.Gate       `json:"gate,omitempty"`
	Trigger           *triggerView         `json:"trigger,omitempty"`
	Scripts           []factory.StepScript `json:"scripts,omitempty"`
	TimeoutMillis     int64                `json:"timeout_millis,omitempty"`
	IdleTimeoutMillis int64                `json:"idle_timeout_millis,omitempty"`
	Agents            []protocol.Agent     `json:"agents"`
}

func presetStepViews(loaded *factory.Factory, preset factory.Preset) []presetStepView {
	steps := make([]presetStepView, 0, len(preset.Steps))
	for _, step := range preset.Steps {
		effective := preset.EffectiveStep(step)
		var trigger *triggerView
		if effective.Trigger != nil {
			trigger = &triggerView{
				Pipeline: effective.Trigger.Preset,
				Preset:   effective.Trigger.Preset,
				Vars:     maps.Clone(effective.Trigger.Vars),
			}
		}
		steps = append(steps, presetStepView{
			Name:              step.Name,
			Run:               strings.TrimRight(step.Run, "\n"),
			Gate:              effective.Gate,
			Trigger:           trigger,
			Scripts:           loaded.StepScripts(effective),
			TimeoutMillis:     step.TimeoutMillis,
			IdleTimeoutMillis: step.IdleTimeoutMillis,
			Agents:            loaded.StepAgents(effective),
		})
	}
	return steps
}

func presetViews(loaded *factory.Factory) []presetView {
	views := make([]presetView, 0, len(loaded.Presets))
	for name, preset := range loaded.Presets {
		var inputs map[string]factory.Input
		if len(preset.Inputs) > 0 {
			inputs = make(map[string]factory.Input, len(preset.Inputs))
			for inputName, spec := range preset.Inputs {
				copied := factory.Input{Description: spec.Description}
				if spec.Default != nil {
					val := *spec.Default
					copied.Default = &val
				}
				inputs[inputName] = copied
			}
		}
		var onMerge []triggerView
		if len(preset.OnMerge) > 0 {
			onMerge = make([]triggerView, len(preset.OnMerge))
			for i, spec := range preset.OnMerge {
				copied := triggerView{Pipeline: spec.Preset, Preset: spec.Preset}
				if len(spec.Vars) > 0 {
					copied.Vars = maps.Clone(spec.Vars)
				}
				onMerge[i] = copied
			}
		}
		var source string
		if rel := loaded.PipelineSource(name); rel != "" {
			source = "factory/" + rel
		}
		views = append(views, presetView{
			Name:          name,
			Description:   preset.Description,
			Usage:         presetUsage(preset),
			Source:        source,
			Extends:       preset.Extends,
			Harness:       preset.Harness,
			Model:         preset.Model,
			RunsOn:        slices.Clone(preset.RunsOn),
			TimeoutMillis: preset.Timeout.Milliseconds(),
			Inputs:        inputs,
			OnMerge:       onMerge,
			Steps:         presetStepViews(loaded, preset),
		})
	}
	sort.Slice(views, func(a, b int) bool { return views[a].Name < views[b].Name })
	return views
}

// presetUsage lists what a pipeline may be used for, always spelled out so the
// UI never has to guess what an empty list means.
func presetUsage(preset factory.Preset) []string {
	usage := make([]string, 0, 2)
	if preset.AllowsJobs() {
		usage = append(usage, factory.UsageJob)
	}
	if preset.AllowsAutomations() {
		usage = append(usage, factory.UsageAutomation)
	}
	return usage
}

func (s *Server) listPresets(w http.ResponseWriter, _ *http.Request, _ string) {
	st := s.state()
	body := map[string]any{
		"pipelines": st.presets,
		"presets":   st.presets,
		"default":   st.config.Server.EffectiveDefaultPipeline(),
	}
	writeJSON(w, http.StatusOK, body)
}
