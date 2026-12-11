// Package target loads target configuration (design §9). Targets are
// independent of scenarios; credentials come from the environment.
package target

import (
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/tendant/rteval/core/capability"
)

// Config describes one target.
type Config struct {
	Name      string            `yaml:"-" json:"name"`
	Adapter   string            `yaml:"adapter" json:"adapter"`
	Transport string            `yaml:"transport,omitempty" json:"transport,omitempty"`
	Endpoint  string            `yaml:"endpoint,omitempty" json:"endpoint,omitempty"`
	Config    map[string]string `yaml:"config,omitempty" json:"config,omitempty"`
	// Paid marks a target that bills per use. Runs are free by default:
	// the CLI refuses paid targets unless explicitly allowed.
	Paid bool `yaml:"paid,omitempty" json:"paid,omitempty"`
	// Command launches a bridge process per session (adapter "external").
	// It is taken literally, without ${VAR} expansion, because it is saved
	// in every artifact: secrets belong in config, which is redacted.
	Command []string `yaml:"command,omitempty" json:"command,omitempty"`
	// Capabilities are what the target offers when the adapter cannot know
	// it statically (adapter "external": whatever the bridge supports).
	Capabilities []capability.Capability `yaml:"capabilities,omitempty" json:"capabilities,omitempty"`
	// Unset lists the ${VAR} references in endpoint and config that have
	// no default and are not set: an API key not yet put in .env.
	Unset []string `yaml:"-" json:"-"`
}

// File is the on-disk targets document.
type File struct {
	Targets map[string]Config `yaml:"targets"`
}

// Load parses a targets file and expands ${VAR} and ${VAR:-default}
// references from the environment in endpoint and config values. Unset
// variables without a default expand to "".
func Load(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(b, os.LookupEnv)
}

// Parse parses a targets document; lookup resolves ${VAR}.
func Parse(b []byte, lookup func(string) (string, bool)) (*File, error) {
	var f File
	if err := yaml.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("targets: %w", err)
	}
	if len(f.Targets) == 0 {
		return nil, fmt.Errorf("targets: no targets defined")
	}
	var unset []string
	expand := func(s string) string {
		return os.Expand(s, func(k string) string {
			name, def, hasDef := strings.Cut(k, ":-")
			v, ok := lookup(name)
			if (!ok || v == "") && hasDef {
				return def
			}
			if v == "" && !slices.Contains(unset, name) {
				unset = append(unset, name)
			}
			return v
		})
	}
	for name, c := range f.Targets {
		if c.Adapter == "" {
			return nil, fmt.Errorf("targets: %s: adapter is required", name)
		}
		c.Name = name
		for _, cp := range c.Capabilities {
			if !capability.Known.Has(cp) {
				return nil, fmt.Errorf("targets: %s: unknown capability %q", name, cp)
			}
		}
		unset = nil
		c.Endpoint = expand(c.Endpoint)
		for k, v := range c.Config {
			c.Config[k] = expand(v)
		}
		sort.Strings(unset)
		c.Unset = unset
		f.Targets[name] = c
	}
	return &f, nil
}

// Get returns a named target.
func (f *File) Get(name string) (Config, error) {
	c, ok := f.Targets[name]
	if !ok {
		return Config{}, fmt.Errorf("targets: unknown target %q (have %v)", name, f.Names())
	}
	if len(c.Unset) > 0 {
		return Config{}, fmt.Errorf("target %s needs %s, which is not set: add it to .env in this directory (see .env.example) or to the environment",
			name, strings.Join(c.Unset, " and "))
	}
	return c, nil
}

// Names returns target names in lexical order.
func (f *File) Names() []string {
	out := make([]string, 0, len(f.Targets))
	for n := range f.Targets {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
