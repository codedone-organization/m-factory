package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/forge"
)

// docs is where the setup page sends people to read more.
const docs = "https://github.com/codedone-organization/m-factory/blob/main/docs/"

// runnerWindow is how recently a runner must have made contact to count as
// online. Runners poll every few seconds and send a heartbeat every 30.
const runnerWindow = 90 * time.Second

// SetupCheck is one line of the setup checklist.
type SetupCheck struct {
	Name     string `json:"name"`
	OK       bool   `json:"ok"`
	Required bool   `json:"required"`
	// Warning marks an optional check that warns about a problem, such as
	// out-of-date factory files, rather than an optional feature that is off.
	Warning bool   `json:"warning,omitempty"`
	Detail  string `json:"detail"`
	// Fix says what to do when the check fails.
	Fix string `json:"fix,omitempty"`
	// Link is a page that helps, such as the app's install page.
	Link string `json:"link,omitempty"`
}

// ProjectView is one repository M-Factory works on.
type ProjectView struct {
	Repo string `json:"repo"`
	// Forge is the code host the repository lives on: gitea or github.
	Forge forge.Kind `json:"forge"`
	// Source is config when the repository is listed in config.yaml, and app
	// when someone added it in the web app. Only app ones can be removed here.
	Source  string `json:"source"`
	AddedBy string `json:"added_by,omitempty"`
	// Problem says why jobs cannot work on the repository, such as an
	// unprotected default branch, if they can't.
	Problem string `json:"problem,omitempty"`
}

// Setup is the setup page: the checklist and the projects.
type Setup struct {
	Ready    bool          `json:"ready"`
	Checks   []SetupCheck  `json:"checks"`
	Projects []ProjectView `json:"projects"`
}

func (s *Server) setup(ctx context.Context, refresh bool) (Setup, error) {
	st := s.state()
	setup := Setup{Checks: []SetupCheck{}}
	// Each code host config.yaml sets up gets a check. A host that cannot
	// sign in fails its own check and leaves the other one working.
	mergers := map[forge.Kind]string{}
	for _, section := range st.config.Forges() {
		kind := section.ForgeKind()
		check := SetupCheck{Name: kind.Name(), Required: true, Link: forgeDocs(kind)}
		if err := section.CheckCredentials(); err != nil {
			check.Detail = "The control plane has no " + kind.TokenEnv() + "."
			check.Fix = "Set " + kind.TokenEnv() + " on the control plane to a token for the account that merges into protected branches, and restart it."
		} else if account, err := s.mergerAccount(ctx, kind, refresh); err != nil {
			check.Detail = "M-Factory cannot sign in to " + section.URL + ": " + err.Error()
			check.Fix = "Check " + string(kind) + ".url in config.yaml and the control plane's " + kind.TokenEnv() + "."
		} else {
			mergers[kind] = account.Login
			check.OK = true
			check.Detail = "Connected to " + section.URL + " as " + account.Login + ". Runners push as " + section.Handle + "."
		}
		setup.Checks = append(setup.Checks, check)
	}

	runners, _, err := s.store.Fleet(ctx)
	if err != nil {
		return setup, err
	}
	online := []string{}
	for _, runner := range runners {
		if s.now().Sub(runner.LastContact) < runnerWindow {
			online = append(online, runner.Name)
		}
	}
	runnerCheck := SetupCheck{Name: "Runner", Required: true, OK: len(online) > 0}
	runnerFix := "Start one with m-runner start, and check it with " + runnerCheckCommand(st.config) + "."
	switch {
	case len(online) > 0:
		runnerCheck.Detail = fmt.Sprintf("%s online.", strings.Join(online, ", "))
	case len(runners) > 0:
		runnerCheck.Detail = "No runner has made contact in the last 90 seconds."
		runnerCheck.Fix = runnerFix
	default:
		runnerCheck.Detail = "No runner has connected yet."
		runnerCheck.Fix = runnerFix
	}
	setup.Checks = append(setup.Checks, runnerCheck)
	if check, ok := s.harnessCheck(st.factory, runners); ok {
		setup.Checks = append(setup.Checks, check)
	}

	setup.Projects, err = s.projects(ctx, mergers, refresh)
	if err != nil {
		return setup, err
	}
	projects := SetupCheck{Name: "Projects", Required: true, OK: len(setup.Projects) > 0}
	broken := 0
	brokenOn := map[forge.Kind]bool{}
	for _, project := range setup.Projects {
		if project.Problem != "" {
			broken++
			brokenOn[project.Forge] = true
		}
	}
	switch {
	case len(setup.Projects) == 0:
		projects.Detail = "No repository is connected yet."
		projects.Fix = "Add one on the Projects page."
	case broken > 0:
		projects.OK = false
		projects.Detail = fmt.Sprintf("%d of %d repositories are not ready for jobs.", broken, len(setup.Projects))
		var fixes []string
		for _, kind := range forge.Kinds {
			if !brokenOn[kind] {
				continue
			}
			fixes = append(fixes, kind.ProtectionAdvice(st.config.ForgeSettings(kind).Handle))
			if projects.Link == "" {
				projects.Link = forgeDocs(kind) + "#protect-the-branches"
			}
		}
		projects.Fix = strings.Join(append(fixes, "The Projects page says what each one is missing."), " ")
	default:
		projects.Detail = fmt.Sprintf("%d connected.", len(setup.Projects))
	}
	setup.Checks = append(setup.Checks, projects)

	giteaIssues := SetupCheck{Name: "Gitea issues", OK: st.giteaIssues != nil}
	if st.giteaIssues != nil {
		label := st.config.GiteaIssues.EffectiveLabel()
		watched := watchedGiteaIssueRepos(st.config)
		repoWord := "repositories"
		if len(watched) == 1 {
			repoWord = "repository"
		}
		giteaIssues.Detail = fmt.Sprintf("On. Open issues labeled %q in %d watched %s start jobs.", label, len(watched), repoWord)
	} else {
		giteaIssues.Detail = "Off. This is optional."
		giteaIssues.Fix = "Add a gitea_issues section to config.yaml with allowed_users to start jobs from labeled Gitea issues."
		giteaIssues.Link = docs + "gitea-issues.md#set-it-up"
	}
	setup.Checks = append(setup.Checks, giteaIssues)

	setup.Ready = !slices.ContainsFunc(setup.Checks, func(check SetupCheck) bool { return check.Required && !check.OK })
	return setup, nil
}

// runnerCheckCommand is the m-runner check command for the code
// hosts config.yaml sets up.
func runnerCheckCommand(cfg config.Config) string {
	var commands []string
	for _, section := range cfg.Forges() {
		if section.ForgeKind() == forge.GitHub {
			command := "m-runner check --repo <owner/name> --forge github"
			if section.URL != forge.DefaultGitHubURL {
				command += " --url " + section.URL
			}
			commands = append(commands, command)
			continue
		}
		commands = append(commands, "m-runner check --repo <owner/name> --gitea-url "+section.URL)
	}
	return strings.Join(commands, ", or ")
}

// projects lists every connected repository with its code host, and asks the
// host whether each one's default branch keeps agents out. mergers are the
// control plane's account on each host that it can sign in to; a repository
// on a host without one is not checked.
func (s *Server) projects(ctx context.Context, mergers map[forge.Kind]string, refresh bool) ([]ProjectView, error) {
	connected, err := s.intake.ConnectedRepositories(ctx)
	if err != nil {
		return nil, err
	}
	added, err := s.store.Projects(ctx)
	if err != nil {
		return nil, err
	}
	views := []ProjectView{}
	listed := s.intake.ConfigRepositories()
	for _, repository := range connected {
		view := ProjectView{Repo: repository.Name, Forge: repository.Forge, Source: "config"}
		if !slices.ContainsFunc(listed, func(name string) bool { return strings.EqualFold(name, repository.Name) }) {
			view.Source = "app"
			for _, project := range added {
				if strings.EqualFold(project.Repo, repository.Name) {
					view.AddedBy = project.AddedBy
				}
			}
		}
		views = append(views, view)
	}
	var wait sync.WaitGroup
	for index := range views {
		merger := mergers[views[index].Forge]
		if merger == "" {
			continue
		}
		wait.Go(func() {
			access, err := s.repoAccess(ctx, views[index].Forge, views[index].Repo, refresh)
			if err != nil {
				views[index].Problem = "M-Factory could not read it from " + views[index].Forge.Name() + ": " + err.Error()
			} else if problem := accessProblem(access, merger); problem != "" && !s.state().config.ForgeSettings(views[index].Forge).SingleAccount {
				views[index].Problem = problem
			}
		})
	}
	wait.Wait()
	return views, nil
}

func (s *Server) getSetup(w http.ResponseWriter, r *http.Request, _ string) {
	setup, err := s.setup(r.Context(), refreshRequested(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, setup)
}

func (s *Server) addProject(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request struct {
		Repo string `json:"repo"`
		// Forge is the code host the repository lives on: gitea or github.
		// Empty means the only one set up, or Gitea when both are.
		Forge string `json:"forge"`
	}
	if !decodeJSON(w, r, 4<<10, &request) {
		return
	}
	cfg := s.state().config
	kind, err := projectForge(cfg, request.Forge)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	repository := repositoryName(request.Repo, cfg.ForgeSettings(kind).URL)
	if !forge.ValidRepositoryName(repository) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("%q is not a repository name like owner/name", request.Repo))
		return
	}
	connected, err := s.intake.ConnectedRepositories(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	for _, existing := range connected {
		if strings.EqualFold(existing.Name, repository) && existing.Forge != kind {
			writeError(w, http.StatusConflict, fmt.Errorf("%s is already connected on %s; a repository name must be unique across code hosts", existing.Name, existing.Forge.Name()))
			return
		}
	}
	client, err := s.client(kind)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if _, err := client.Repository(r.Context(), repository); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("cannot read %s on %s: %w", repository, kind.Name(), err))
		return
	}
	if err := s.store.AddProject(r.Context(), repository, string(kind), tokenName); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.forgeCache.invalidateRepo(repository)
	s.getSetup(w, r, tokenName)
}

// projectForge is the code host a project is added on: the one named, which
// must be set up, or the only one set up, or Gitea.
func projectForge(cfg config.Config, named string) (forge.Kind, error) {
	if strings.TrimSpace(named) == "" {
		if forges := cfg.Forges(); len(forges) == 1 {
			return forges[0].ForgeKind(), nil
		}
		return forge.DefaultKind, nil
	}
	kind, err := forge.ParseKind(named)
	if err != nil {
		return "", err
	}
	if !cfg.ForgeSettings(kind).Configured() {
		return "", fmt.Errorf("%s is not set up in config.yaml; add its %s: section first", kind.Name(), kind)
	}
	return kind, nil
}

// repositoryName reads owner/name out of what a person typed: the name itself,
// or the repository's web or clone URL on the code host.
func repositoryName(typed, hostURL string) string {
	name := strings.TrimSpace(typed)
	if base := strings.TrimRight(hostURL, "/"); base != "" {
		name = strings.TrimPrefix(name, base+"/")
	}
	return strings.TrimSuffix(strings.TrimSuffix(name, "/"), ".git")
}

var errConfigProject = errors.New("this repository is listed in config.yaml; remove it there")

func (s *Server) removeProject(w http.ResponseWriter, r *http.Request, tokenName string) {
	repository := r.PathValue("owner") + "/" + r.PathValue("name")
	if slices.ContainsFunc(s.intake.ConfigRepositories(), func(listed string) bool { return strings.EqualFold(listed, repository) }) {
		writeError(w, http.StatusConflict, errConfigProject)
		return
	}
	removed, err := s.store.RemoveProject(r.Context(), repository)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, fmt.Errorf("%s is not a project", repository))
		return
	}
	s.forgeCache.invalidateRepo(repository)
	s.getSetup(w, r, tokenName)
}

// harnessCheck says whether an online runner has the harnesses each preset's
// agents need. A runner that did not report harnesses, such as a Kubernetes
// runner, may have any of them. There is no check while no runner is online.
func (s *Server) harnessCheck(loaded *factory.Factory, runners []tickets.Runner) (SetupCheck, bool) {
	online := s.onlineRunners(runners)
	if len(online) == 0 || loaded == nil {
		return SetupCheck{}, false
	}
	check := SetupCheck{Name: "Agents", OK: true, Detail: "Every pipeline can run on an online runner."}
	names := make([]string, 0, len(loaded.Presets))
	for name := range loaded.Presets {
		names = append(names, name)
	}
	sort.Strings(names)
	var stuck []string
	var missingHarness, missingLabel bool
	for _, name := range names {
		preset := loaded.Presets[name]
		needs := loaded.Needs(preset)
		missingH, missingL := missingRequirements(online, needs, preset.RunsOn)
		if len(missingH) > 0 || len(missingL) > 0 {
			var parts []string
			if len(missingH) > 0 {
				missingHarness = true
				parts = append(parts, strings.Join(needs, " and "))
			}
			if len(missingL) > 0 {
				missingLabel = true
				word := "label"
				if len(preset.RunsOn) > 1 {
					word = "labels"
				}
				parts = append(parts, word+" "+strings.Join(preset.RunsOn, " and "))
			}
			stuck = append(stuck, fmt.Sprintf("%s needs %s", name, strings.Join(parts, " and ")))
		}
	}
	if len(stuck) > 0 {
		check.OK = false
		check.Detail = "No online runner can run these pipelines, so their jobs wait: " + strings.Join(stuck, "; ") + "."
		switch {
		case missingHarness && missingLabel:
			check.Fix = "Install the missing harness or add the missing labels in runner.yaml and restart the runner, or update the pipelines' agents and runs_on."
		case missingLabel:
			check.Fix = "Add the missing labels in runner.yaml and restart the runner, or update the pipelines' runs_on."
		default:
			check.Fix = "Install the missing harness on a runner and restart it, or change the pipelines' agents."
		}
		check.Link = docs + "runners.md"
	}
	return check, true
}
