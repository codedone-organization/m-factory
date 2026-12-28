package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/sources"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// errReloadInvalid marks a reload failure caused by invalid configuration or
// factory files, which maps to HTTP 400.
var errReloadInvalid = errors.New("invalid reload")

// ReloadResult reports what a live reload applied and which differing settings
// require a control plane restart to take effect.
type ReloadResult struct {
	Changed       []string `json:"changed"`
	RestartNeeded []string `json:"restart_needed,omitempty"`
}

func invalidReload(err error) error {
	return fmt.Errorf("%w: %w", errReloadInvalid, err)
}

func (s *Server) reload(w http.ResponseWriter, r *http.Request, tokenName string) {
	result, err := s.Reload(r.Context())
	if err != nil {
		if errors.Is(err, errReloadInvalid) {
			writeError(w, http.StatusBadRequest, errors.New(strings.TrimPrefix(err.Error(), errReloadInvalid.Error()+": ")))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	switch {
	case len(result.Changed) > 0:
		fmt.Fprintf(s.log, "m-factory: %s reloaded configuration (%s)\n", tokenName, strings.Join(result.Changed, "; "))
	case len(result.RestartNeeded) > 0:
		fmt.Fprintf(s.log, "m-factory: %s reloaded configuration (restart required for %s)\n", tokenName, strings.Join(result.RestartNeeded, ", "))
	default:
		fmt.Fprintf(s.log, "m-factory: %s reloaded configuration (no changes)\n", tokenName)
	}
	writeJSON(w, http.StatusOK, result)
}

// Reload re-reads config.yaml and the factory directory and applies every
// reloadable change atomically. If anything in the new config or factory is
// invalid, nothing changes and an error is returned. Settings that need a
// restart are reported in ReloadResult.RestartNeeded and are not applied.
func (s *Server) Reload(ctx context.Context) (ReloadResult, error) {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	prev := s.state()
	if prev.config.Path() == "" {
		return ReloadResult{}, invalidReload(errors.New("control plane was not started from a configuration file"))
	}

	nextConfig, err := config.LoadConfig(prev.config.Path())
	if err != nil {
		return ReloadResult{}, invalidReload(err)
	}
	if err := checkForges(nextConfig); err != nil {
		return ReloadResult{}, invalidReload(err)
	}

	restartNeeded := restartSettingsDiff(prev.config, nextConfig)
	effectiveConfig := nextConfig
	effectiveConfig.Server.Listen = prev.config.Server.Listen
	effectiveConfig.Server.PublicURL = prev.config.Server.PublicURL
	effectiveConfig.Server.TrustedProxyHops = prev.config.Server.TrustedProxyHops
	effectiveConfig.Server.Database = prev.config.Server.Database
	effectiveConfig.Server.TLSCert = prev.config.Server.TLSCert
	effectiveConfig.Server.TLSKey = prev.config.Server.TLSKey
	effectiveConfig.Auth = prev.config.Auth
	effectiveConfig.Notify = prev.config.Notify
	// A code host's address, CA and token reach its client, which only a
	// restart replaces. A host set up or removed also waits for a restart.
	for _, kind := range forge.Kinds {
		before, after := prev.config.ForgeSettings(kind), effectiveConfig.ForgeSettings(kind)
		if before.Configured() != after.Configured() {
			after = before
		} else {
			after.URL, after.CAFile, after.Token = before.URL, before.CAFile, before.Token
		}
		effectiveConfig.SetForgeSettings(kind, after)
	}

	nextFactory, err := factory.Load(effectiveConfig.Server.Factory)
	if err != nil {
		return ReloadResult{}, invalidReload(fmt.Errorf("load factory: %w", err))
	}
	if err := nextFactory.Validate(effectiveConfig.Server.EffectiveDefaultPipeline(), effectiveConfig.Repositories()); err != nil {
		return ReloadResult{}, invalidReload(err)
	}

	candidateIntake := &sources.Intake{Store: s.store, Repositories: effectiveConfig.Repositories()}
	candidateIntake.SetForges(repositoryForges(effectiveConfig))
	nextGiteaIssues, err := giteaIssuesPoller(effectiveConfig, nextFactory, s.clients[forge.Gitea], candidateIntake, s.store, s.log)
	if err != nil {
		return ReloadResult{}, invalidReload(err)
	}
	if nextGiteaIssues != nil {
		nextGiteaIssues.Intake = s.intake
	}

	var queuedTickets []tickets.Ticket
	if s.store != nil {
		queuedTickets, err = s.store.QueuedTickets(ctx)
		if err != nil {
			return ReloadResult{}, fmt.Errorf("list queued jobs: %w", err)
		}
	}

	changed := diffReload(prev.config, prev.factory, effectiveConfig, nextFactory)
	giteaIssuesChanged := giteaIssuesPollerChanged(prev.config, prev.giteaIssues != nil, effectiveConfig, nextGiteaIssues != nil)

	s.engine.Reload(
		queuedTickets,
		nextFactory,
		effectiveConfig.Server.RunDeadline(),
		engineForges(effectiveConfig),
		nil,
	)
	s.intake.Update(
		effectiveConfig.Server.EffectiveDefaultPipeline(),
		effectiveConfig.Repositories(),
		nextFactory.Preset,
	)
	s.intake.SetForges(repositoryForges(effectiveConfig))
	s.schedule.SetAutomations(nextFactory.Automations)

	nextPresets := presetViews(nextFactory)
	s.mu.Lock()
	s.config = effectiveConfig
	s.factory = nextFactory
	s.presets = nextPresets
	if giteaIssuesChanged {
		s.giteaIssues = nextGiteaIssues
	}
	s.forgeCache.clear()
	s.mu.Unlock()

	if giteaIssuesChanged {
		s.notifyGiteaIssues()
	}

	return ReloadResult{
		Changed:       changed,
		RestartNeeded: restartNeeded,
	}, nil
}

func restartSettingsDiff(prev, next config.Config) []string {
	var needed []string
	if next.Server.Listen != prev.Server.Listen {
		needed = append(needed, "server.listen")
	}
	if next.Server.PublicURL != prev.Server.PublicURL {
		needed = append(needed, "server.public_url")
	}
	if next.Server.TrustedProxyHops != prev.Server.TrustedProxyHops {
		needed = append(needed, "server.trusted_proxy_hops")
	}
	if next.Server.Database != prev.Server.Database {
		needed = append(needed, "server.database")
	}
	if next.Server.TLSCert != prev.Server.TLSCert {
		needed = append(needed, "server.tls_cert")
	}
	if next.Server.TLSKey != prev.Server.TLSKey {
		needed = append(needed, "server.tls_key")
	}
	if authRestartDiff(prev.Auth, next.Auth) {
		needed = append(needed, "auth")
	}
	if next.Notify.Webhook != prev.Notify.Webhook {
		needed = append(needed, "notify.webhook")
	}
	for _, kind := range forge.Kinds {
		before, after := prev.ForgeSettings(kind), next.ForgeSettings(kind)
		switch {
		case before.Configured() != after.Configured():
			needed = append(needed, string(kind))
		default:
			if after.URL != before.URL {
				needed = append(needed, string(kind)+".url")
			}
			if after.CAFile != before.CAFile {
				needed = append(needed, string(kind)+".ca_file")
			}
		}
	}
	return needed
}

func authRestartDiff(prev, next config.Auth) bool {
	if prev.TokenSigninEnabled() != next.TokenSigninEnabled() {
		return true
	}
	if prev.AllowTokenOnlyPublic != next.AllowTokenOnlyPublic {
		return true
	}
	if prev.BootstrapAdmin != next.BootstrapAdmin {
		return true
	}
	if prev.Gitea.Enabled != next.Gitea.Enabled {
		return true
	}
	if (prev.DisableTokenSignin == nil) != (next.DisableTokenSignin == nil) {
		return true
	}
	if prev.DisableTokenSignin != nil && *prev.DisableTokenSignin != *next.DisableTokenSignin {
		return true
	}
	return false
}

func diffReload(prevCfg config.Config, prevFac *factory.Factory, nextCfg config.Config, nextFac *factory.Factory) []string {
	changed := []string{}
	if nextCfg.Server.Factory != prevCfg.Server.Factory {
		changed = append(changed, "server.factory")
	}
	if nextCfg.Server.EffectiveDefaultPipeline() != prevCfg.Server.EffectiveDefaultPipeline() {
		changed = append(changed, fmt.Sprintf("server.default_pipeline: %s -> %s", prevCfg.Server.EffectiveDefaultPipeline(), nextCfg.Server.EffectiveDefaultPipeline()))
	}
	if nextCfg.Server.DefaultRepository != prevCfg.Server.DefaultRepository {
		changed = append(changed, fmt.Sprintf("server.default_repository: %q -> %q", prevCfg.Server.DefaultRepository, nextCfg.Server.DefaultRepository))
	}
	if prevCfg.Server.EffectiveLanguage() != nextCfg.Server.EffectiveLanguage() {
		changed = append(changed, fmt.Sprintf("server.language: %s -> %s", prevCfg.Server.EffectiveLanguage(), nextCfg.Server.EffectiveLanguage()))
	}
	if nextCfg.Server.RunDeadline() != prevCfg.Server.RunDeadline() {
		changed = append(changed, fmt.Sprintf("server.run_timeout: %s -> %s", prevCfg.Server.RunDeadline(), nextCfg.Server.RunDeadline()))
	}
	if nextCfg.Server.EffectiveRetentionDays() != prevCfg.Server.EffectiveRetentionDays() {
		changed = append(changed, fmt.Sprintf("server.retention_days: %d -> %d", prevCfg.Server.EffectiveRetentionDays(), nextCfg.Server.EffectiveRetentionDays()))
	}
	if nextCfg.Server.EffectiveCheckpointRetentionDays() != prevCfg.Server.EffectiveCheckpointRetentionDays() {
		changed = append(changed, fmt.Sprintf("server.checkpoint_retention_days: %d -> %d", prevCfg.Server.EffectiveCheckpointRetentionDays(), nextCfg.Server.EffectiveCheckpointRetentionDays()))
	}
	if nextCfg.Server.EffectiveArchiveAfterDays() != prevCfg.Server.EffectiveArchiveAfterDays() {
		changed = append(changed, fmt.Sprintf("server.archive_after_days: %d -> %d", prevCfg.Server.EffectiveArchiveAfterDays(), nextCfg.Server.EffectiveArchiveAfterDays()))
	}
	if nextCfg.AI != prevCfg.AI {
		changed = append(changed, fmt.Sprintf("ai: %s %s -> %s %s", aiHarnessSetting(prevCfg.AI), prevCfg.AI.Model, aiHarnessSetting(nextCfg.AI), nextCfg.AI.Model))
	}
	for _, kind := range forge.Kinds {
		before, after := prevCfg.ForgeSettings(kind), nextCfg.ForgeSettings(kind)
		if !before.Configured() && !after.Configured() {
			continue
		}
		section := string(kind)
		if after.Handle != before.Handle {
			changed = append(changed, fmt.Sprintf("%s.handle: %s -> %s", section, before.Handle, after.Handle))
		}
		if after.AutoMerges() != before.AutoMerges() {
			changed = append(changed, fmt.Sprintf("%s.auto_merge: %s -> %s", section, strconv.FormatBool(before.AutoMerges()), strconv.FormatBool(after.AutoMerges())))
		}
		if after.StewardRetryLimit() != before.StewardRetryLimit() {
			changed = append(changed, fmt.Sprintf("%s.steward_retries: %d -> %d", section, before.StewardRetryLimit(), after.StewardRetryLimit()))
		}
		if after.SingleAccount != before.SingleAccount {
			changed = append(changed, fmt.Sprintf("%s.single_account: %s -> %s", section, strconv.FormatBool(before.SingleAccount), strconv.FormatBool(after.SingleAccount)))
		}
		if repoDiff := diffRepositories(section, before.Repositories, after.Repositories); repoDiff != "" {
			changed = append(changed, repoDiff)
		}
	}
	if giteaIssuesDiff := diffGiteaIssues(prevCfg, nextCfg); giteaIssuesDiff != "" {
		changed = append(changed, giteaIssuesDiff)
	}
	changed = append(changed, diffFactory(prevFac, nextFac)...)
	return changed
}

func diffRepositories(section string, prev, next []string) string {
	prevSet := make(map[string]bool, len(prev))
	for _, repo := range prev {
		prevSet[repo] = true
	}
	nextSet := make(map[string]bool, len(next))
	for _, repo := range next {
		nextSet[repo] = true
	}
	var added, removed []string
	for repo := range nextSet {
		if !prevSet[repo] {
			added = append(added, repo)
		}
	}
	for repo := range prevSet {
		if !nextSet[repo] {
			removed = append(removed, repo)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	var parts []string
	if len(added) > 0 {
		parts = append(parts, "added "+strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		parts = append(parts, "removed "+strings.Join(removed, ", "))
	}
	if len(parts) == 0 {
		return ""
	}
	return section + ".repositories: " + strings.Join(parts, "; ")
}

func effectiveGiteaIssuesPreset(cfg config.Config) string {
	if p := cfg.GiteaIssues.EffectivePipeline(); p != "" {
		return p
	}
	return cfg.Server.EffectiveDefaultPipeline()
}

func effectiveGiteaIssuesRepositories(cfg config.Config) []string {
	if len(cfg.GiteaIssues.Repositories) > 0 {
		return cfg.GiteaIssues.Repositories
	}
	return cfg.Gitea.Repositories
}

func giteaIssuesPollerChanged(prevCfg config.Config, prevActive bool, nextCfg config.Config, nextActive bool) bool {
	if prevActive != nextActive {
		return true
	}
	if !nextActive {
		return false
	}
	prev, next := prevCfg.GiteaIssues, nextCfg.GiteaIssues
	return prev.EffectiveLabel() != next.EffectiveLabel() ||
		prev.InProgressLabel != next.InProgressLabel ||
		!slices.Equal(prev.AllowedUsers, next.AllowedUsers) ||
		effectiveGiteaIssuesPreset(prevCfg) != effectiveGiteaIssuesPreset(nextCfg) ||
		!slices.Equal(effectiveGiteaIssuesRepositories(prevCfg), effectiveGiteaIssuesRepositories(nextCfg)) ||
		prev.PollInterval() != next.PollInterval() ||
		prev.EffectiveMaxJobsPerHour() != next.EffectiveMaxJobsPerHour()
}

func diffGiteaIssues(prevCfg, nextCfg config.Config) string {
	prevOn, nextOn := prevCfg.GiteaIssues.Enabled(), nextCfg.GiteaIssues.Enabled()
	switch {
	case !prevOn && !nextOn:
		return ""
	case !prevOn && nextOn:
		return "gitea_issues: enabled"
	case prevOn && !nextOn:
		return "gitea_issues: disabled"
	}
	prev, next := prevCfg.GiteaIssues, nextCfg.GiteaIssues
	var fields []string
	if prev.EffectiveLabel() != next.EffectiveLabel() {
		fields = append(fields, "label")
	}
	if prev.InProgressLabel != next.InProgressLabel {
		fields = append(fields, "in_progress_label")
	}
	if !slices.Equal(prev.AllowedUsers, next.AllowedUsers) {
		fields = append(fields, "allowed_users")
	}
	if !slices.Equal(prev.Repositories, next.Repositories) {
		fields = append(fields, "repositories")
	}
	if prev.EffectivePipeline() != next.EffectivePipeline() {
		fields = append(fields, "pipeline")
	}
	if prev.PollInterval() != next.PollInterval() {
		fields = append(fields, "poll_seconds")
	}
	if prev.EffectiveMaxJobsPerHour() != next.EffectiveMaxJobsPerHour() {
		fields = append(fields, "max_jobs_per_hour")
	}
	if len(fields) == 0 {
		return ""
	}
	return "gitea_issues: updated (" + strings.Join(fields, ", ") + ")"
}

func diffFactory(prev, next *factory.Factory) []string {
	var changed []string
	if prev == nil {
		prev = &factory.Factory{}
	}
	if next == nil {
		next = &factory.Factory{}
	}

	if prevLayout, nextLayout := prev.EffectiveLayout(), next.EffectiveLayout(); prevLayout != factory.LayoutNone && nextLayout != factory.LayoutNone && prevLayout != nextLayout {
		changed = append(changed, fmt.Sprintf("factory layout: %s -> %s", prevLayout, nextLayout))
	}
	if prev.Name != next.Name {
		changed = append(changed, "factory name updated")
	}
	if prev.Description != next.Description {
		changed = append(changed, "factory description updated")
	}
	if prev.EffectiveLanguage() != next.EffectiveLanguage() {
		changed = append(changed, fmt.Sprintf("factory language: %s -> %s", prev.EffectiveLanguage(), next.EffectiveLanguage()))
	}

	for _, name := range sortedUnionKeys(prev.Presets, next.Presets) {
		oldPreset, hadOld := prev.Presets[name]
		newPreset, hasNew := next.Presets[name]
		switch {
		case !hadOld && hasNew:
			changed = append(changed, "pipeline added: "+name)
		case hadOld && !hasNew:
			changed = append(changed, "pipeline removed: "+name)
		case !presetsEqual(oldPreset, newPreset):
			changed = append(changed, "pipeline updated: "+name)
		}
	}

	for _, name := range sortedUnionKeys(prev.Agents, next.Agents) {
		oldAgent, hadOld := prev.Agents[name]
		newAgent, hasNew := next.Agents[name]
		fileKey := "agents/" + name + ".md"
		switch {
		case !hadOld && hasNew:
			changed = append(changed, "agent added: "+name)
		case hadOld && !hasNew:
			changed = append(changed, "agent removed: "+name)
		case oldAgent != newAgent || prev.Files[fileKey] != next.Files[fileKey]:
			changed = append(changed, "agent updated: "+name)
		}
	}

	for _, kind := range []struct{ prefix, label string }{
		{"prompts/", "prompt"},
		{"scripts/", "script"},
	} {
		prevFiles := filterPrefix(prev.Files, kind.prefix)
		nextFiles := filterPrefix(next.Files, kind.prefix)
		for _, name := range sortedUnionKeys(prevFiles, nextFiles) {
			oldBody, hadOld := prevFiles[name]
			newBody, hasNew := nextFiles[name]
			switch {
			case !hadOld && hasNew:
				changed = append(changed, kind.label+" added: "+name)
			case hadOld && !hasNew:
				changed = append(changed, kind.label+" removed: "+name)
			case oldBody != newBody:
				changed = append(changed, kind.label+" updated: "+name)
			}
		}
	}

	prevAutomations := indexAutomations(prev.Automations)
	nextAutomations := indexAutomations(next.Automations)
	for _, name := range sortedUnionKeys(prevAutomations, nextAutomations) {
		oldAuto, hadOld := prevAutomations[name]
		newAuto, hasNew := nextAutomations[name]
		switch {
		case !hadOld && hasNew:
			changed = append(changed, "automation added: "+name)
		case hadOld && !hasNew:
			changed = append(changed, "automation removed: "+name)
		case !automationsEqual(oldAuto, newAuto):
			changed = append(changed, "automation updated: "+name)
		}
	}

	return changed
}

func inputsEqual(a, b factory.Input) bool {
	if a.Description != b.Description {
		return false
	}
	if (a.Default == nil) != (b.Default == nil) {
		return false
	}
	return a.Default == nil || *a.Default == *b.Default
}

func gatesEqual(a, b *protocol.Gate) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if a == nil {
		return true
	}
	return a.Message == b.Message && a.TimeoutMillis == b.TimeoutMillis && a.Details == b.Details &&
		a.Questions == b.Questions && a.AnswerStep == b.AnswerStep && slices.Equal(a.Keep, b.Keep)
}

func triggersEqual(a, b *protocol.Trigger) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	return a == nil || (a.Preset == b.Preset && maps.Equal(a.Vars, b.Vars))
}

func triggerSpecsEqual(a, b factory.TriggerSpec) bool {
	return a.Preset == b.Preset && maps.Equal(a.Vars, b.Vars)
}

func stepsEqual(a, b protocol.Step) bool {
	return a.Name == b.Name &&
		a.Run == b.Run &&
		gatesEqual(a.Gate, b.Gate) &&
		triggersEqual(a.Trigger, b.Trigger) &&
		a.TimeoutMillis == b.TimeoutMillis &&
		a.IdleTimeoutMillis == b.IdleTimeoutMillis &&
		a.Harness == b.Harness &&
		a.Model == b.Model
}

func presetsEqual(a, b factory.Preset) bool {
	return a.Name == b.Name &&
		a.Description == b.Description &&
		slices.Equal(a.Usage, b.Usage) &&
		a.Extends == b.Extends &&
		a.Timeout == b.Timeout &&
		a.Harness == b.Harness &&
		a.Model == b.Model &&
		slices.Equal(a.RunsOn, b.RunsOn) &&
		maps.EqualFunc(a.Inputs, b.Inputs, inputsEqual) &&
		slices.EqualFunc(a.OnMerge, b.OnMerge, triggerSpecsEqual) &&
		slices.EqualFunc(a.Steps, b.Steps, stepsEqual)
}

func automationsEqual(a, b factory.Automation) bool {
	if a.Name != b.Name || a.Repo != b.Repo || a.BaseBranch != b.BaseBranch || a.Preset != b.Preset || a.Harness != b.Harness || a.Model != b.Model || a.Prompt != b.Prompt || !slices.Equal(a.RunsOn, b.RunsOn) || !maps.Equal(a.Vars, b.Vars) {
		return false
	}
	if (a.Cron == nil) != (b.Cron == nil) {
		return false
	}
	if a.Cron == nil {
		return true
	}
	return a.Cron.Expression() == b.Cron.Expression() && a.Cron.Timezone() == b.Cron.Timezone()
}

func indexAutomations(list []factory.Automation) map[string]factory.Automation {
	indexed := make(map[string]factory.Automation, len(list))
	for _, item := range list {
		indexed[item.Name] = item
	}
	return indexed
}

func filterPrefix(files map[string]string, prefix string) map[string]string {
	filtered := map[string]string{}
	for path, body := range files {
		if name, ok := strings.CutPrefix(path, prefix); ok {
			filtered[name] = body
		}
	}
	return filtered
}

func sortedUnionKeys[V any](a, b map[string]V) []string {
	seen := make(map[string]bool, len(a)+len(b))
	for key := range a {
		seen[key] = true
	}
	for key := range b {
		seen[key] = true
	}
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// aiHarnessSetting is ai.harness as configured: "auto" when the chat picks the
// first installed harness itself.
func aiHarnessSetting(ai config.AI) string {
	if ai.Harness == "" {
		return "auto"
	}
	return ai.Harness
}
