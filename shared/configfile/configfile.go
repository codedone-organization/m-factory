// Package configfile reads M-Factory's YAML files: config.yaml on the control
// plane and runner.yaml on a runner share how a file is found, decoded and
// checked, and the names both sides use.
package configfile

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	maxConfigBytes = 1 << 20
	// StateDir holds what M-Factory writes at run time, next to the
	// configuration. It is kept out of git.
	StateDir = ".m-factory"
)

// The variables that hold a code host's token.
const (
	// GiteaTokenEnv and GitHubTokenEnv hold a code host's token: on the
	// control plane, the account that merges; on a runner, the account steps
	// push and open pull requests as.
	GiteaTokenEnv  = "GITEA_TOKEN"
	GitHubTokenEnv = "GITHUB_TOKEN"
)

// DecodeFile rejects keys the target does not define and names each one, so an
// old configuration fails at startup with the key to remove.
func DecodeFile(path string, target any) error {
	if filepath.Ext(path) == ".toml" {
		return tomlError(path)
	}
	body, err := ReadBoundedFile(path, maxConfigBytes)
	if err != nil {
		return fmt.Errorf("read config %q: %w", path, err)
	}
	return DecodeStrict(path, body, target)
}

// tomlError says how to move a file from before M-Factory read YAML.
func tomlError(path string) error {
	return fmt.Errorf("%s is TOML, and M-Factory now reads YAML. Rewrite it as %s", path, strings.TrimSuffix(path, ".toml")+".yaml")
}

var unknownField = regexp.MustCompile(`^line (\d+): field (\S+) not found in type`)

// removedKeyHints say what replaced a key M-Factory no longer reads.
var removedKeyHints = map[string]string{
	"app": "M-Factory uses no GitHub App; runners use their own GITEA_TOKEN or GITHUB_TOKEN",
}

// DecodeStrict decodes one YAML document and names any key the target does not
// define.
func DecodeStrict(path string, body []byte, target any) error {
	decoder := yaml.NewDecoder(bytes.NewReader(body))
	decoder.KnownFields(true)
	err := decoder.Decode(target)
	if errors.Is(err, io.EOF) {
		return nil
	}
	var typeError *yaml.TypeError
	if errors.As(err, &typeError) {
		problems := make([]string, 0, len(typeError.Errors))
		for _, problem := range typeError.Errors {
			if match := unknownField.FindStringSubmatch(problem); match != nil {
				problem = fmt.Sprintf("unknown key %s on line %s", match[2], match[1])
				if hint := removedKeyHints[match[2]]; hint != "" {
					problem += " (" + hint + ")"
				}
			}
			problems = append(problems, problem)
		}
		return fmt.Errorf("parse config %q: %s", path, strings.Join(problems, "; "))
	}
	if err != nil {
		return fmt.Errorf("parse config %q: %w", path, err)
	}
	var extra any
	if !errors.Is(decoder.Decode(&extra), io.EOF) {
		return fmt.Errorf("parse config %q: only one YAML document is allowed", path)
	}
	return nil
}

// ResolvePath expands a leading ~ and makes path absolute, relative to base
// when it is relative and base is set.
func ResolvePath(path, base string) (string, error) {
	path, err := expandHome(path)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) && base != "" {
		path = filepath.Join(base, path)
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.Clean(absPath), nil
}

// DefaultPath is the named file in the current directory. M-Factory runs
// from the directory that holds its configuration, usually a git repository.
func DefaultPath(name string) (string, error) {
	path, err := filepath.Abs(name)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", name, err)
	}
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		old := strings.TrimSuffix(path, ".yaml") + ".toml"
		if _, err := os.Stat(old); err == nil {
			return "", tomlError(old)
		}
		return "", missingConfigError(name, filepath.Dir(path))
	}
	return path, nil
}

func missingConfigError(name, directory string) error {
	message := fmt.Sprintf("no %s in %s. Run M-Factory from the directory that holds its configuration, create one there with m-factory init, or pass --config", name, directory)
	if home, err := os.UserHomeDir(); err == nil {
		old := filepath.Join(home, ".m-factory", strings.TrimSuffix(name, ".yaml")+".toml")
		if _, err := os.Stat(old); err == nil {
			message += fmt.Sprintf(". Older versions kept it in %s; move its files here and rewrite them as YAML", filepath.Dir(old))
		}
	}
	return errors.New(message)
}

func expandHome(path string) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find user home directory: %w", err)
		}
		if path == "~" {
			return home, nil
		}
		return filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(path, "~/"))), nil
	}
	return path, nil
}

// ReadBoundedFile reads the file at path, which must hold at most limit bytes.
func ReadBoundedFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	return body, nil
}

var runnerLabelPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// NormalizeLabels trims, lowercases, validates, deduplicates, and sorts runner
// or runs_on labels. Empty input returns nil.
func NormalizeLabels(labels []string) ([]string, error) {
	if len(labels) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(labels))
	normalized := make([]string, 0, len(labels))
	for _, raw := range labels {
		label := strings.ToLower(strings.TrimSpace(raw))
		if !runnerLabelPattern.MatchString(label) {
			return nil, fmt.Errorf("invalid label %q: must start with a letter or digit and contain only letters, digits, dots, hyphens and underscores", raw)
		}
		if _, ok := seen[label]; ok {
			continue
		}
		seen[label] = struct{}{}
		normalized = append(normalized, label)
	}
	slices.Sort(normalized)
	return normalized, nil
}
