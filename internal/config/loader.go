package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/fileutil"
)

const (
	// UserConfigDir is the directory under $HOME for user-level config.
	UserConfigDir = ".squadai"

	// UserConfigFile is the filename for user-level config.
	UserConfigFile = "config.json"

	// ProjectConfigDir is the directory in a project root for project/policy config.
	ProjectConfigDir = ".squadai"

	// ProjectConfigFile is the filename for project-level config.
	ProjectConfigFile = "project.json"

	// PolicyConfigFile is the filename for team policy.
	PolicyConfigFile = "policy.json"
)

// UserConfigPath returns the full path to the user config file.
func UserConfigPath(homeDir string) string {
	return filepath.Join(homeDir, UserConfigDir, UserConfigFile)
}

// ProjectConfigPath returns the full path to the project config file.
func ProjectConfigPath(projectDir string) string {
	return filepath.Join(projectDir, ProjectConfigDir, ProjectConfigFile)
}

// PolicyConfigPath returns the full path to the policy config file.
func PolicyConfigPath(projectDir string) string {
	return filepath.Join(projectDir, ProjectConfigDir, PolicyConfigFile)
}

// LoadUser reads and parses the user config from ~/.squadai/config.json.
// Returns domain.ErrConfigNotFound if the file does not exist.
func LoadUser(homeDir string) (*domain.UserConfig, error) {
	path := UserConfigPath(homeDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, domain.ErrConfigNotFound
		}
		return nil, err
	}

	var cfg domain.UserConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, &domain.ValidationError{
			Source: path,
			Issues: []string{err.Error()},
		}
	}

	// Auto-migrate deprecated "hybrid" mode to "team" or "personal"
	// based on whether a project-level policy exists. Best-effort: if
	// no working dir or no policy, falls back to "personal".
	if cfg.Mode == "hybrid" {
		if cwd, err := os.Getwd(); err == nil {
			cfg.Mode = ResolveHybridMode(cfg.Mode, cwd)
		} else {
			cfg.Mode = domain.ModePersonal
		}
	}

	return &cfg, nil
}

// LoadProject reads and parses .squadai/project.json.
// Returns domain.ErrConfigNotFound if the file does not exist.
func LoadProject(projectDir string) (*domain.ProjectConfig, error) {
	path := ProjectConfigPath(projectDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, domain.ErrConfigNotFound
		}
		return nil, err
	}

	var cfg domain.ProjectConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, &domain.ValidationError{
			Source: path,
			Issues: []string{err.Error()},
		}
	}

	values := []string{string(cfg.Methodology), string(cfg.Preset), cfg.Context.DefaultProfile, cfg.Rules.TeamStandardsFile, cfg.Meta.Language}
	for _, p := range cfg.Plugins {
		values = append(values, p.Package)
	}
	for _, p := range cfg.Models.Profiles {
		values = slices.AppendSeq(values, maps.Values(p.Adapters))
	}
	if err := refuseControlCharacters(path, data, values...); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// SaveProject writes cfg back to <projectDir>/.squadai/project.json atomically.
func SaveProject(projectDir string, cfg *domain.ProjectConfig) error {
	path := ProjectConfigPath(projectDir)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal project config: %w", err)
	}
	if _, err := fileutil.WriteAtomic(path, append(data, '\n'), 0644); err != nil {
		return fmt.Errorf("write project config: %w", err)
	}
	return nil
}

// LoadPolicy reads and parses .squadai/policy.json.
// Returns domain.ErrConfigNotFound if the file does not exist.
func LoadPolicy(projectDir string) (*domain.PolicyConfig, error) {
	path := PolicyConfigPath(projectDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, domain.ErrConfigNotFound
		}
		return nil, err
	}

	var cfg domain.PolicyConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, &domain.ValidationError{
			Source: path,
			Issues: []string{err.Error()},
		}
	}

	values := []string{string(cfg.Mode), cfg.Required.Rules.TeamStandardsFile}
	for _, p := range cfg.Required.Plugins {
		values = append(values, p.Package)
	}
	if err := refuseControlCharacters(path, data, values...); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// WriteJSON writes a value as indented JSON to path, creating parent dirs.
func WriteJSON(path string, v interface{}) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}

	_, err = fileutil.WriteAtomic(path, append(data, '\n'), 0644)
	return err
}

// refuseControlCharacters returns an error when a JSON object key in data, or one
// of values, contains a control character. Commands print these as they are and
// the file can come from a cloned repository, so a line break in one could pass
// for SquadAI's own output. Other values may span lines, as prompts do.
func refuseControlCharacters(path string, data []byte, values ...string) error {
	names := values
	dec := json.NewDecoder(bytes.NewReader(data))
	// Decoding into a map would drop the first of two equal keys, whose
	// content the typed config keeps.
	var collectKeys func() error
	collectKeys = func() error {
		open, err := dec.Token()
		if err != nil || (open != json.Delim('{') && open != json.Delim('[')) {
			return err
		}
		for dec.More() {
			if open == json.Delim('{') {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				names = append(names, key.(string))
			}
			if err := collectKeys(); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	if err := collectKeys(); err != nil {
		return err
	}
	for _, name := range names {
		if strings.ContainsFunc(name, unicode.IsControl) {
			return fmt.Errorf("%w: %s: %q contains a control character", domain.ErrInvalidConfig, path, name)
		}
	}
	return nil
}
