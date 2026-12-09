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
	doc  *yaml.Node // the file as it was read, so saving keeps its comments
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
	var doc yaml.Node
	if yaml.Unmarshal(b, &doc) == nil && doc.Kind == yaml.DocumentNode {
		c.doc = &doc
	}
	c.path = p
	return c, nil
}

// Save writes the configuration back. The new content goes to a temporary file
// that then replaces the old one, so a crash or a full disk never leaves a
// truncated file, and "scc web", which reads the file on every request, never
// sees a half-written one. A symlinked file (a dotfiles checkout) is written
// where the link points. Comments in a hand-edited file stay with the keys and
// accounts they were written next to.
func (c *Config) Save() error {
	target := c.path
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := c.marshal()
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".scc-config-*.tmp") // created 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

func (c *Config) marshal() ([]byte, error) {
	var fresh yaml.Node
	if err := fresh.Encode(c); err != nil {
		return nil, err
	}
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{&fresh}}
	if c.doc != nil && len(c.doc.Content) == 1 {
		doc.HeadComment, doc.LineComment, doc.FootComment = c.doc.HeadComment, c.doc.LineComment, c.doc.FootComment
		keepComments(c.doc.Content[0], &fresh)
	}
	return yaml.Marshal(doc)
}

// keepComments copies the comments of the file as read onto the same keys in
// the new content. Accounts are matched by name, so removing one account
// keeps the comments of the others in place.
func keepComments(old, fresh *yaml.Node) {
	if old == nil || old.Kind != fresh.Kind {
		return
	}
	fresh.HeadComment, fresh.LineComment, fresh.FootComment = old.HeadComment, old.LineComment, old.FootComment
	switch fresh.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(fresh.Content); i += 2 {
			if j := mapKey(old, fresh.Content[i].Value); j >= 0 {
				keepComments(old.Content[j], fresh.Content[i])
				keepComments(old.Content[j+1], fresh.Content[i+1])
			}
		}
	case yaml.SequenceNode:
		for i, item := range fresh.Content {
			if name := mapValue(item, "name"); name != "" {
				for _, o := range old.Content {
					if mapValue(o, "name") == name {
						keepComments(o, item)
						break
					}
				}
			} else if i < len(old.Content) {
				keepComments(old.Content[i], item)
			}
		}
	}
}

// mapKey returns the index of key's node in a mapping, or -1.
func mapKey(m *yaml.Node, key string) int {
	if m.Kind != yaml.MappingNode {
		return -1
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func mapValue(m *yaml.Node, key string) string {
	if i := mapKey(m, key); i >= 0 {
		return m.Content[i+1].Value
	}
	return ""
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
	// A leading '-' would make every reference ("scc ls -acct://...") look like
	// a flag, so the account could only be used after a "--" terminator.
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("account name %q must not start with '-'", name)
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
// "account add" can update one field and save the others back unchanged.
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
	return nil, fmt.Errorf("account %q not found (see: scc account list)", name)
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
	return fmt.Errorf("account %q not found (see: scc account list)", name)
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

// Server returns the listen address and token with env: references resolved,
// as every account field is. The file keeps the references; only the values
// in use are resolved. A token that names a variable that is set but empty is
// an error rather than "no token": that would quietly turn authentication off.
func (c *Config) Server() (listen, token string, err error) {
	if listen, err = expand(c.Listen); err != nil {
		return "", "", fmt.Errorf("listen: %w", err)
	}
	if token, err = expand(c.Token); err != nil {
		return "", "", fmt.Errorf("token: %w", err)
	}
	if token == "" && strings.HasPrefix(c.Token, "env:") {
		return "", "", fmt.Errorf("token: environment variable %s is empty; an empty token would turn authentication off", strings.TrimPrefix(c.Token, "env:"))
	}
	return listen, token, nil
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
