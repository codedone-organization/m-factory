package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	mfactorytemplates "github.com/codedone-organization/m-factory/controlplane/templates"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/configfile"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/spf13/cobra"
)

const (
	starterFactory  = "factory"
	runnerTokenFile = configfile.StateDir + "/runner.token"
	localRunnerName = "local"
	gitignoreFile   = ".gitignore"
	gitignoreEntry  = "/" + configfile.StateDir + "/"
)

var (
	initialFiles = []string{
		"config.yaml",
		"runner.yaml",
	}
	initHandlePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
)

type initOptions struct {
	repos    []string
	handle   string
	giteaURL string
	login    bool
}

func newInitCommand(options *commandOptions) *cobra.Command {
	var initOpts initOptions
	command := &cobra.Command{
		Use:   "init [directory]",
		Short: "Create the default M-Factory configuration in a directory, the current one by default",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			directory := "."
			if len(args) == 1 {
				directory = args[0]
			}
			validated, err := validateInitOptions(initOpts, command.Flags().Changed("handle"))
			if err != nil {
				return err
			}
			return initializeMFactory(command.Context(), directory, validated, options.stdout)
		},
	}
	command.Flags().StringVar(&initOpts.giteaURL, "gitea-url", "", "the Gitea instance jobs work on, such as https://gitea.example.com (default http://localhost:3000)")
	command.Flags().StringSliceVar(&initOpts.repos, "repo", nil, "Gitea repository to allow, as owner/name (repeatable)")
	command.Flags().StringVar(&initOpts.handle, "handle", "", "Gitea login of the runner account, which pushes and opens pull requests")
	command.Flags().BoolVar(&initOpts.login, "login", false, "configure runner.yaml with env: [] and login: true to use a local CLI login")
	return command
}

func validateInitOptions(opts initOptions, handleChanged bool) (initOptions, error) {
	cleaned := initOptions{login: opts.login}
	handle := strings.TrimSpace(opts.handle)
	if handleChanged || handle != "" {
		if !initHandlePattern.MatchString(handle) {
			return initOptions{}, fmt.Errorf("invalid --handle %q: expected a Gitea login", opts.handle)
		}
		cleaned.handle = handle
	}
	if raw := strings.TrimSpace(opts.giteaURL); raw != "" {
		parsed, err := forge.ParseURL(raw)
		if err != nil {
			return initOptions{}, fmt.Errorf("invalid --gitea-url: %w", err)
		}
		cleaned.giteaURL = parsed.String()
	}
	if len(opts.repos) > 0 {
		repos := make([]string, 0, len(opts.repos))
		for _, raw := range opts.repos {
			repo := strings.TrimSpace(raw)
			if !forge.ValidRepositoryName(repo) {
				return initOptions{}, fmt.Errorf("invalid --repo %q: expected owner/name", raw)
			}
			if slices.ContainsFunc(repos, func(existing string) bool { return strings.EqualFold(existing, repo) }) {
				continue
			}
			repos = append(repos, repo)
		}
		cleaned.repos = repos
	}
	return cleaned, nil
}

// initializeMFactory writes the configuration and factory, which belong in
// git, and the state directory, which does not.
func initializeMFactory(ctx context.Context, rawDirectory string, initOpts initOptions, output io.Writer) error {
	directory, err := filepath.Abs(rawDirectory)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", rawDirectory, err)
	}
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", directory, err)
	}
	if err := ensureDirectory(filepath.Join(directory, configfile.StateDir)); err != nil {
		return err
	}
	if err := ignoreStateDirectory(directory, output); err != nil {
		return err
	}

	keptFiles := map[string]bool{}
	for _, name := range initialFiles {
		body, err := mfactorytemplates.Files.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read default %s: %w", name, err)
		}
		body, err = customizeInitialFile(name, body, initOpts)
		if err != nil {
			return err
		}
		created, err := installFile(directory, name, body, output)
		if err != nil {
			return err
		}
		if !created {
			keptFiles[name] = true
		}
	}
	if err := installFactory(directory, output); err != nil {
		return err
	}
	if err := installRunnerToken(ctx, directory, output); err != nil {
		return err
	}
	if keptFiles["config.yaml"] && (initOpts.handle != "" || len(initOpts.repos) > 0 || initOpts.giteaURL != "") {
		fmt.Fprintln(output, "note: config.yaml already existed, so --gitea-url/--handle/--repo flags were not applied")
	}
	if keptFiles["runner.yaml"] && initOpts.login {
		fmt.Fprintln(output, "note: runner.yaml already existed, so --login was not applied")
	}
	fmt.Fprintf(output, "M-Factory configuration is ready in %s\n", directory)
	fmt.Fprintf(output, "Commit config.yaml, runner.yaml and factory/. %s/ holds the database and tokens and stays out of git.\n", configfile.StateDir)
	printInitNextSteps(output, rawDirectory, directory, initOpts, keptFiles)
	return nil
}

func customizeInitialFile(name string, body []byte, opts initOptions) ([]byte, error) {
	switch name {
	case "config.yaml":
		return customizeInitConfig(body, opts)
	case "runner.yaml":
		return customizeInitRunner(body, opts)
	default:
		return body, nil
	}
}

func customizeInitConfig(body []byte, opts initOptions) ([]byte, error) {
	if opts.giteaURL != "" {
		target := []byte("\n  url: http://localhost:3000\n")
		if !bytes.Contains(body, target) {
			return nil, errors.New("customize config.yaml: default gitea.url placeholder not found")
		}
		body = bytes.Replace(body, target, []byte("\n  url: "+opts.giteaURL+"\n"), 1)
	}
	if opts.handle != "" {
		target := []byte("\n  handle: m-factory-bot\n")
		if !bytes.Contains(body, target) {
			return nil, errors.New("customize config.yaml: default gitea.handle placeholder not found")
		}
		body = bytes.Replace(body, target, []byte("\n  handle: "+opts.handle+"\n"), 1)
	}
	if len(opts.repos) > 0 {
		target := []byte("\n  repositories: []\n")
		if !bytes.Contains(body, target) {
			return nil, errors.New("customize config.yaml: default gitea.repositories placeholder not found")
		}
		body = bytes.Replace(body, target, []byte("\n  repositories: ["+strings.Join(opts.repos, ", ")+"]\n"), 1)
	}
	return body, nil
}

func customizeInitRunner(body []byte, opts initOptions) ([]byte, error) {
	if !opts.login {
		return body, nil
	}
	envTarget := []byte("\nenv: [ANTHROPIC_API_KEY]\n")
	if !bytes.Contains(body, envTarget) {
		return nil, errors.New("customize runner.yaml: default env placeholder not found")
	}
	body = bytes.Replace(body, envTarget, []byte("\nenv: []\n"), 1)
	loginTarget := []byte("\n# login: true\n")
	if !bytes.Contains(body, loginTarget) {
		return nil, errors.New("customize runner.yaml: default login placeholder not found")
	}
	body = bytes.Replace(body, loginTarget, []byte("\nlogin: true\n"), 1)
	return body, nil
}

func printInitNextSteps(output io.Writer, rawDirectory, directory string, opts initOptions, keptFiles map[string]bool) {
	fmt.Fprintln(output, "\nNext steps:")
	step := 1
	cwd, cwdErr := os.Getwd()
	sameDir := rawDirectory == "." || (cwdErr == nil && filepath.Clean(cwd) == filepath.Clean(directory))
	if !sameDir {
		target := rawDirectory
		if strings.ContainsAny(target, " \t'\"\\") {
			target = fmt.Sprintf("%q", target)
		}
		fmt.Fprintf(output, "  %d. Enter the configuration directory:\n       cd %s\n", step, target)
		step++
	}
	effectiveOpts := opts
	if keptFiles["config.yaml"] {
		effectiveOpts.handle = ""
		effectiveOpts.repos = nil
	}
	if keptFiles["runner.yaml"] {
		effectiveOpts.login = false
	}
	if note := initConfigStepNote(effectiveOpts); note != "" {
		fmt.Fprintf(output, "  %d. %s\n", step, note)
		step++
	}
	fmt.Fprintf(output, "  %d. Create an operator token to sign in:\n       m-factory token create \"$USER\"\n", step)
	step++
	fmt.Fprintf(output, "  %d. Start the control plane with the merging account's Gitea token:\n       GITEA_TOKEN=<merger token> m-factory start\n", step)
	step++
	fmt.Fprintf(output, "  %d. In another terminal, start the local runner with the runner account's token:\n       GITEA_TOKEN=<runner token> m-runner start\n", step)
}

func initConfigStepNote(opts initOptions) string {
	needHandle := opts.handle == ""
	needRepo := len(opts.repos) == 0
	needRunner := !opts.login

	var configPart string
	switch {
	case needHandle && needRepo:
		configPart = "Set gitea.handle and repositories in config.yaml"
	case needHandle:
		configPart = "Set gitea.handle in config.yaml"
	case needRepo:
		configPart = "Set gitea.repositories in config.yaml"
	}
	switch {
	case configPart != "" && needRunner:
		return configPart + ", and configure env (or set env: [] and login: true) in runner.yaml."
	case configPart != "":
		return configPart + "."
	case needRunner:
		return "Export ANTHROPIC_API_KEY for the runner, or set env: [] and login: true in runner.yaml to use a local CLI login."
	default:
		return ""
	}
}

// ignoreStateDirectory adds the state directory to .gitignore, so the database
// and tokens are never committed with the configuration.
func ignoreStateDirectory(directory string, output io.Writer) error {
	path := filepath.Join(directory, gitignoreFile)
	body, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read %s: %w", gitignoreFile, err)
	}
	for _, line := range strings.Split(string(body), "\n") {
		switch strings.TrimSpace(line) {
		case gitignoreEntry, strings.TrimPrefix(gitignoreEntry, "/"), strings.Trim(gitignoreEntry, "/"), "/" + configfile.StateDir:
			return nil
		}
	}
	if len(body) > 0 && !strings.HasSuffix(string(body), "\n") {
		body = append(body, '\n')
	}
	body = append(body, gitignoreEntry+"\n"...)
	if err := os.WriteFile(path, body, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", gitignoreFile, err)
	}
	fmt.Fprintf(output, "added %s to %s\n", gitignoreEntry, gitignoreFile)
	return nil
}

// installFactory copies the starter factory without replacing the team's files
// and records the shipped file hashes in factory/manifest.yaml.
func installFactory(directory string, output io.Writer) error {
	factoryDir := filepath.Join(directory, starterFactory)
	if err := ensureDirectory(factoryDir); err != nil {
		return err
	}
	starterFiles, err := factory.StarterFiles(factoryDir)
	if err != nil {
		return err
	}
	for _, rel := range slices.Sorted(maps.Keys(starterFiles)) {
		if err := ensureSubdirectory(factoryDir, path.Dir(rel)); err != nil {
			return err
		}
		installRel := starterFactory + "/" + rel
		if _, err := installFile(directory, installRel, starterFiles[rel], output); err != nil {
			return err
		}
		// Scripts are executable, so they can be run by hand too.
		if strings.HasPrefix(rel, "scripts/") {
			if err := os.Chmod(filepath.Join(directory, filepath.FromSlash(installRel)), 0o700); err != nil {
				return err
			}
		}
	}
	written, err := factory.InitManifest(factoryDir)
	if err != nil {
		return err
	}
	if written {
		fmt.Fprintf(output, "created %s/%s\n", starterFactory, factory.ManifestName)
	}
	return nil
}

// installRunnerToken makes the token the local runner starts with. A token named
// local whose file was lost can never be read again, so it is replaced.
func installRunnerToken(ctx context.Context, directory string, output io.Writer) error {
	path := filepath.Join(directory, runnerTokenFile)
	if _, err := os.Lstat(path); err == nil {
		fmt.Fprintf(output, "kept %s\n", runnerTokenFile)
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("inspect existing %s: %w", runnerTokenFile, err)
	}
	mFactoryConfig, err := config.LoadConfig(filepath.Join(directory, "config.yaml"))
	if err != nil {
		return err
	}
	store, err := tickets.Open(mFactoryConfig.Server.Database)
	if err != nil {
		return err
	}
	defer store.Close()
	token, err := store.CreateToken(ctx, localRunnerName, tickets.RoleRunner)
	if errors.Is(err, tickets.ErrTokenExists) {
		if err = store.RevokeToken(ctx, localRunnerName); err == nil {
			token, err = store.CreateToken(ctx, localRunnerName, tickets.RoleRunner)
		}
	}
	if err != nil {
		return fmt.Errorf("create runner token: %w", err)
	}
	_, err = installFile(directory, runnerTokenFile, []byte(token+"\n"), output)
	return err
}

func installFile(root, name string, body []byte, output io.Writer) (bool, error) {
	path := filepath.Join(root, filepath.FromSlash(name))
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		info, statErr := os.Lstat(path)
		if statErr != nil {
			return false, fmt.Errorf("inspect existing %s: %w", name, statErr)
		}
		if !info.Mode().IsRegular() {
			return false, fmt.Errorf("%s already exists and is not a regular file", name)
		}
		fmt.Fprintf(output, "kept %s\n", name)
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("create %s: %w", name, err)
	}
	written, writeErr := file.Write(body)
	if writeErr == nil && written != len(body) {
		writeErr = io.ErrShortWrite
	}
	if closeErr := file.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = os.Remove(path)
		return false, fmt.Errorf("write %s: %w", name, writeErr)
	}
	fmt.Fprintf(output, "created %s\n", name)
	return true, nil
}

func ensureSubdirectory(root, relDir string) error {
	if relDir == "" || relDir == "." {
		return nil
	}
	current := root
	for _, part := range strings.Split(relDir, "/") {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		if err := ensureDirectory(current); err != nil {
			return err
		}
	}
	return nil
}

func ensureDirectory(path string) error {
	err := os.Mkdir(path, 0o700)
	if err == nil {
		return nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create directory %s: %w", path, err)
	}
	info, statErr := os.Lstat(path)
	if statErr != nil {
		return fmt.Errorf("inspect existing directory %s: %w", path, statErr)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s already exists and is not a directory", path)
	}
	return nil
}
