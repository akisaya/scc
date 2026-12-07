package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

type Account struct {
	Name          string `yaml:"name"`
	Endpoint      string `yaml:"endpoint"`
	Region        string `yaml:"region"`
	AccessKey     string `yaml:"access_key"`
	SecretKey     string `yaml:"secret_key"`
	PathStyle     bool   `yaml:"path_style"`
	DefaultBucket string `yaml:"default_bucket"`
}

type Config struct {
	Listen   string    `yaml:"listen"`
	Token    string    `yaml:"token"`
	Accounts []Account `yaml:"accounts"`

	path string
}

// Path is $SCC_CONFIG, else $XDG_CONFIG_HOME/scc/config.yaml, else ~/.config/scc/config.yaml.
func Path() string {
	if p := os.Getenv("SCC_CONFIG"); p != "" {
		return p
	}
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "config.yaml"
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "scc", "config.yaml")
}

func Load() (*Config, error) {
	p := Path()
	c := &Config{path: p, Listen: "127.0.0.1:8080"}
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", p, err)
	}
	c.path = p
	return c, nil
}

// Save writes the configuration atomically: the YAML goes to a temporary file
// in the same directory which then replaces the real one, so an interrupted
// write can never leave a truncated file behind.
func (c *Config) Save() error {
	b, err := yaml.Marshal(c)
	if err != nil {
		return err
	}
	target, err := saveTarget(c.path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		f.Close()
		os.Remove(tmp)
	}()
	if _, err := f.Write(b); err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// Rename keeps the old file intact until the new one is complete, and the
	// replacement always ends up 0600 whatever the previous mode was.
	return os.Rename(tmp, target)
}

// saveTarget returns the file that Save replaces. When the configuration path
// is a symlink, as with a config kept in a dotfiles repository, that is the
// file the link points to: renaming over the link itself would turn it into a
// plain file and leave the real one stale. A dangling link resolves to the
// missing file, which Save then creates, as writing through the link would.
func saveTarget(p string) (string, error) {
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && fi.Mode()&fs.ModeSymlink == 0) {
		return p, nil
	}
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(p)
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	// EvalSymlinks gives up on a dangling link; follow it one hop at a time.
	for range 40 {
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && fi.Mode()&fs.ModeSymlink == 0) {
			return p, nil
		}
		if err != nil {
			return "", err
		}
		link, err := os.Readlink(p)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(p), link)
		}
		p = link
	}
	return "", fmt.Errorf("%s: too many levels of symbolic links", p)
}

// ValidName checks that an account name is safe to use in CLI paths, URLs and
// the web UI's #/account/bucket/prefix route.
func ValidName(name string) error {
	if name == "" {
		return errors.New("account name must not be empty")
	}
	if len(name) > 64 {
		return fmt.Errorf("account name %q is longer than 64 characters", name)
	}
	if name == "." || name == ".." {
		return fmt.Errorf("account name %q is not allowed", name)
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '-', r == '_', r == '.':
		default:
			return fmt.Errorf("account name %q may only contain letters, digits, '-', '_' and '.'", name)
		}
	}
	return nil
}

// Raw returns the stored account without resolving env: references, so
// "accounts add" can update one field and save the others back unchanged.
func (c *Config) Raw(name string) (Account, bool) {
	for _, a := range c.Accounts {
		if a.Name == name {
			return a, true
		}
	}
	return Account{}, false
}

// Account returns a copy with env: indirections resolved, so secrets can stay
// out of the file. A reference to an unset variable is an error: silently
// treating it as empty would only surface later as a confusing auth failure.
func (c *Config) Account(name string) (*Account, error) {
	for _, a := range c.Accounts {
		if a.Name != name {
			continue
		}
		for _, field := range []struct {
			name string
			to   *string
		}{
			{"endpoint", &a.Endpoint},
			{"region", &a.Region},
			{"access_key", &a.AccessKey},
			{"secret_key", &a.SecretKey},
			{"default_bucket", &a.DefaultBucket},
		} {
			v, err := expand(*field.to)
			if err != nil {
				return nil, fmt.Errorf("account %q: %s: %w", name, field.name, err)
			}
			*field.to = v
		}
		return &a, nil
	}
	return nil, fmt.Errorf("account %q not found (see: scc accounts list)", name)
}

func (c *Config) Upsert(a Account) {
	for i := range c.Accounts {
		if c.Accounts[i].Name == a.Name {
			c.Accounts[i] = a
			return
		}
	}
	c.Accounts = append(c.Accounts, a)
}

// Exists reports whether an account with this name is already configured.
func (c *Config) Exists(name string) bool {
	for _, a := range c.Accounts {
		if a.Name == name {
			return true
		}
	}
	return false
}

// SetDefaultBucket points an account at bucket, or clears it when bucket is empty.
func (c *Config) SetDefaultBucket(name, bucket string) error {
	for i := range c.Accounts {
		if c.Accounts[i].Name == name {
			c.Accounts[i].DefaultBucket = bucket
			return nil
		}
	}
	return fmt.Errorf("account %q not found (see: scc accounts list)", name)
}

func (c *Config) Remove(name string) bool {
	for i := range c.Accounts {
		if c.Accounts[i].Name == name {
			c.Accounts = append(c.Accounts[:i], c.Accounts[i+1:]...)
			return true
		}
	}
	return false
}

// expand resolves an "env:NAME" reference against the environment.
func expand(s string) (string, error) {
	v, ok := strings.CutPrefix(s, "env:")
	if !ok {
		return s, nil
	}
	if v == "" {
		return "", errors.New(`"env:" needs a variable name`)
	}
	value, set := os.LookupEnv(v)
	if !set {
		return "", fmt.Errorf("environment variable %s is not set", v)
	}
	return value, nil
}
