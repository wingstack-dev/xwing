package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type Repository struct {
	Path          string           `yaml:"path" json:"path"`
	DefaultBranch string           `yaml:"default_branch,omitempty" json:"default_branch,omitempty"`
	Copy          CopyRule         `yaml:"copy,omitempty" json:"copy,omitempty"`
	Dependencies  []DependencyRule `yaml:"dependencies,omitempty" json:"dependencies,omitempty"`
}

// DependencyRule declares one package root that should have a real, worktree-local
// installation. The package-manager and runtime identities stay explicit so adding
// another adapter does not change persisted session data.
type DependencyRule struct {
	Path     string `yaml:"path" json:"path"`
	Manager  string `yaml:"manager,omitempty" json:"manager,omitempty"`
	Lockfile string `yaml:"lockfile,omitempty" json:"lockfile,omitempty"`
	Runtime  string `yaml:"runtime,omitempty" json:"runtime,omitempty"`
}

type CopyRule struct {
	Include []string `yaml:"include,omitempty" json:"include,omitempty"`
	Exclude []string `yaml:"exclude,omitempty" json:"exclude,omitempty"`
}

type Profile struct {
	Repositories []string `yaml:"repositories" json:"repositories"`
	Freshness    string   `yaml:"freshness,omitempty" json:"freshness,omitempty"`
	Copy         CopyRule `yaml:"copy,omitempty" json:"copy,omitempty"`
	Hooks        Hooks    `yaml:"hooks,omitempty" json:"hooks,omitempty"`
}

type Hooks struct {
	Enter   []string `yaml:"enter,omitempty" json:"enter,omitempty"`
	Refresh []string `yaml:"refresh,omitempty" json:"refresh,omitempty"`
	Archive []string `yaml:"archive,omitempty" json:"archive,omitempty"`
}

type Config struct {
	Repositories map[string]Repository `yaml:"repositories,omitempty" json:"repositories,omitempty"`
	Profiles     map[string]Profile    `yaml:"profiles,omitempty" json:"profiles,omitempty"`
	Copy         CopyRule              `yaml:"copy,omitempty" json:"copy,omitempty"`
	Finder       Finder                `yaml:"finder,omitempty" json:"finder,omitempty"`
	Trackers     map[string]Tracker    `yaml:"trackers,omitempty" json:"trackers,omitempty"`
	Owners       map[string]Owner      `yaml:"owners,omitempty" json:"owners,omitempty"`
	Links        Links                 `yaml:"links,omitempty" json:"links,omitempty"`
	Maintenance  Maintenance           `yaml:"maintenance,omitempty" json:"maintenance,omitempty"`
}

// Maintenance bounds the disk that xwing env maintain keeps in check. A zero
// field takes its default.
type Maintenance struct {
	// GoCacheMaxGB is the Go build cache size that triggers a trim (default 15).
	GoCacheMaxGB int `yaml:"go_cache_max_gb,omitempty" json:"go_cache_max_gb,omitempty"`
	// StorageMaxGB is the size of envs, archives and candidates that triggers reclaim (default 100).
	StorageMaxGB int `yaml:"storage_max_gb,omitempty" json:"storage_max_gb,omitempty"`
	// StorageProtectHours keeps storage modified this recently out of the storage reclaim (default 24).
	StorageProtectHours int `yaml:"storage_protect_hours,omitempty" json:"storage_protect_hours,omitempty"`
	// IdleDays is how long an environment is untouched before it is reported (default 7).
	IdleDays int `yaml:"idle_days,omitempty" json:"idle_days,omitempty"`
	// ArchiveAfterDays is how long an environment may go without activity
	// before gc archives it (default 14).
	ArchiveAfterDays int `yaml:"archive_after_days,omitempty" json:"archive_after_days,omitempty"`
	// DeleteArchiveAfterDays is how long an archive waits before gc deletes it
	// when clean and pushed (default 30).
	DeleteArchiveAfterDays int `yaml:"delete_archive_after_days,omitempty" json:"delete_archive_after_days,omitempty"`
	// IntervalHours spaces background runs and the timer (default 6).
	IntervalHours int `yaml:"interval_hours,omitempty" json:"interval_hours,omitempty"`
	// ContainerPrefixes names the Docker containers agents leave behind (default pg-, sw-pg-).
	ContainerPrefixes []string `yaml:"container_prefixes,omitempty" json:"container_prefixes,omitempty"`
	// FreeSpaceWarnGB warns on stderr before commands that add disk when
	// FreeSpacePath has less free space than this; zero disables the warning.
	FreeSpaceWarnGB int `yaml:"free_space_warn_gb,omitempty" json:"free_space_warn_gb,omitempty"`
	// FreeSpacePath is an absolute path on the filesystem the warning measures.
	FreeSpacePath string `yaml:"free_space_path,omitempty" json:"free_space_path,omitempty"`
	// DisposableIgnored names repository-relative directories, such as
	// .t3/caches, that this machine's tools regenerate. Archive and deletion
	// treat them as disposable when Git ignores them, they hold no tracked
	// path, symlink or repository, and no symlink leads to them.
	DisposableIgnored []string `yaml:"disposable_ignored,omitempty" json:"disposable_ignored,omitempty"`
}

// WithDefaults fills every unset field.
func (m Maintenance) WithDefaults() Maintenance {
	if m.GoCacheMaxGB <= 0 {
		m.GoCacheMaxGB = 15
	}
	if m.StorageMaxGB <= 0 {
		m.StorageMaxGB = 100
	}
	if m.StorageProtectHours <= 0 {
		m.StorageProtectHours = 24
	}
	if m.IdleDays <= 0 {
		m.IdleDays = 7
	}
	if m.ArchiveAfterDays <= 0 {
		m.ArchiveAfterDays = 14
	}
	if m.DeleteArchiveAfterDays <= 0 {
		m.DeleteArchiveAfterDays = 30
	}
	if m.IntervalHours <= 0 {
		m.IntervalHours = 6
	}
	if len(m.ContainerPrefixes) == 0 {
		m.ContainerPrefixes = []string{"pg-", "sw-pg-"}
	}
	return m
}

type Finder struct {
	TimeFormat string `yaml:"time_format,omitempty" json:"time_format,omitempty"`
}

type Links struct {
	DefaultHost string `yaml:"default_host,omitempty" json:"default_host,omitempty"`
}

func Path() string {
	if path := os.Getenv("XWING_CONFIG"); path != "" {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".xwing", "config.yaml")
	}
	return filepath.Join(home, ".xwing", "config.yaml")
}

func Load() (Config, error) {
	cfg := Config{Repositories: map[string]Repository{}, Profiles: map[string]Profile{}, Finder: Finder{TimeFormat: "relative"}, Links: Links{DefaultHost: "https://github.com"}}
	data, err := os.ReadFile(Path())
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		if strings.Contains(err.Error(), "field tickets not found in type config.Links") {
			return cfg, fmt.Errorf("links.tickets was removed; move each prefix to trackers.<PREFIX> with kind and link (see docs/migrations/tracker-owner-config.md)")
		}
		return cfg, fmt.Errorf("read %s: %w", Path(), err)
	}
	if cfg.Repositories == nil {
		cfg.Repositories = map[string]Repository{}
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]Profile{}
	}
	if err := cfg.ValidateWorkflow(); err != nil {
		return cfg, err
	}
	if cfg.Links.DefaultHost == "" {
		cfg.Links.DefaultHost = "https://github.com"
	}
	if cfg.Finder.TimeFormat == "" {
		cfg.Finder.TimeFormat = "relative"
	}
	if cfg.Finder.TimeFormat != "relative" && cfg.Finder.TimeFormat != "absolute" {
		return cfg, fmt.Errorf("read %s: finder.time_format must be relative or absolute", Path())
	}
	return cfg, nil
}

func Save(cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(Path()), 0o755); err != nil {
		return err
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(Path(), data, 0o644)
}

func (c Config) ResolveRepository(name string) (string, Repository, error) {
	repo, ok := c.Repositories[name]
	if !ok {
		return name, Repository{}, nil
	}
	path, err := expandHome(repo.Path)
	if err != nil {
		return "", Repository{}, err
	}
	repo.Path = path
	return path, repo, nil
}

func expandHome(path string) (string, error) {
	if path != "~" && len(path) < 2 || len(path) >= 2 && path[:2] != "~/" {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if path == "~" {
		return home, nil
	}
	return filepath.Join(home, path[2:]), nil
}
