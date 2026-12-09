package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/tendant/rteval"
	"github.com/tendant/rteval/core/target"
)

// The built-in files (rteval.Bundle) are unpacked once per bundle content
// to the user's cache directory, so scenarios keep their relative fixture
// paths and every loader reads ordinary files. A path given on the
// command line always wins: a built-in is used only when the path does
// not exist.

var (
	builtinOnce sync.Once
	builtinPath string
	builtinErr  error
)

// builtinDir returns the directory holding the unpacked built-ins,
// unpacking them on first use.
func builtinDir() (string, error) {
	builtinOnce.Do(func() { builtinPath, builtinErr = unpackBuiltins() })
	return builtinPath, builtinErr
}

// cacheBase is rteval's cache directory: $RTEVAL_CACHE, else rteval in
// the user's cache directory.
func cacheBase() (string, error) {
	if base := os.Getenv("RTEVAL_CACHE"); base != "" {
		return base, nil
	}
	c, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(c, "rteval"), nil
}

func unpackBuiltins() (string, error) {
	files, sum, err := bundleFiles()
	if err != nil {
		return "", err
	}
	base, err := cacheBase()
	if err != nil {
		return "", fmt.Errorf("built-ins: %w", err)
	}
	dir := filepath.Join(base, "bundle-"+sum)
	if _, err := os.Stat(filepath.Join(dir, ".complete")); err == nil {
		return dir, nil
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return "", fmt.Errorf("built-ins: %w", err)
	}
	tmp, err := os.MkdirTemp(base, ".unpack-")
	if err != nil {
		return "", fmt.Errorf("built-ins: %w", err)
	}
	defer os.RemoveAll(tmp)
	for _, f := range files {
		b, err := rteval.Bundle.ReadFile(f)
		if err != nil {
			return "", err
		}
		dst := filepath.Join(tmp, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, ".complete"), nil, 0o644); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dir); err != nil {
		// Another rteval unpacked the same bundle first.
		if _, serr := os.Stat(filepath.Join(dir, ".complete")); serr == nil {
			return dir, nil
		}
		return "", fmt.Errorf("built-ins: %w", err)
	}
	return dir, nil
}

// bundleFiles lists the bundle's files in order and hashes their paths and
// contents, which names the cache directory.
func bundleFiles() ([]string, string, error) {
	var files []string
	err := fs.WalkDir(rteval.Bundle, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		return nil, "", err
	}
	sort.Strings(files)
	h := sha256.New()
	for _, f := range files {
		b, err := rteval.Bundle.ReadFile(f)
		if err != nil {
			return nil, "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", f, len(b))
		h.Write(b)
	}
	return files, hex.EncodeToString(h.Sum(nil))[:12], nil
}

// Kinds of input a built-in name can stand for.
const (
	kindScenario  = "scenario"
	kindBenchmark = "benchmark"
	kindProfile   = "profile"
)

// resolve returns arg if it exists on disk; otherwise the built-in it
// names, if any (noting the substitution on stderr); otherwise arg, so
// the caller reports the missing file as before.
//
// Built-in names: a repository path ("scenarios/golden",
// "benchmarks/voice-agent-full.yaml"); a benchmark or profile by name
// ("voice-agent-full"); a scenario directory ("golden", "turn-taking") or
// a scenario by name ("barge-in-basic").
func resolve(arg, kind string) string {
	if _, err := os.Stat(arg); err == nil {
		return arg
	}
	dir, err := builtinDir()
	if err != nil {
		return arg
	}
	name := strings.TrimSuffix(filepath.ToSlash(arg), "/")
	cands := []string{name}
	stem := strings.TrimSuffix(name, ".yaml")
	switch kind {
	case kindBenchmark:
		cands = append(cands, "benchmarks/"+stem+".yaml")
	case kindProfile:
		cands = append(cands, "profiles/"+stem+".yaml")
	case kindScenario:
		cands = append(cands, "scenarios/"+name, "fixtures/"+name)
		for _, pat := range []string{"scenarios/*/" + stem + ".yaml", "scenarios/*/*/" + stem + ".yaml"} {
			m, _ := filepath.Glob(filepath.Join(dir, filepath.FromSlash(pat)))
			for _, f := range m {
				rel, _ := filepath.Rel(dir, f)
				cands = append(cands, filepath.ToSlash(rel))
			}
		}
	}
	for _, c := range cands {
		p := filepath.Join(dir, filepath.FromSlash(c))
		if _, err := os.Stat(p); err == nil {
			fmt.Fprintf(os.Stderr, "rteval: %s: using the built-in %s\n", arg, c)
			return p
		}
	}
	return arg
}

// defaultTargets is the targets flag's default.
const defaultTargets = "targets.yaml"

// loadTargets loads the targets file. Without one in the working
// directory the default falls back to the built-in example, which names
// the mocks and the real services this repository was tested against.
func loadTargets(path string) (*target.File, error) {
	if path == defaultTargets {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			if dir, err := builtinDir(); err == nil {
				fmt.Fprintln(os.Stderr, "rteval: no targets.yaml here; using the built-in one (rteval init writes a copy to edit)")
				path = filepath.Join(dir, defaultTargets)
			}
		}
	}
	return target.Load(path)
}

// loadDotEnv sets variables from a .env file in the working directory, the
// place API keys are kept, without overriding ones already set. Lines are
// KEY=VALUE, optionally prefixed with "export"; # starts a comment line;
// one pair of surrounding quotes is removed.
func loadDotEnv(path string) error {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	return parseDotEnv(f, func(k, v string) {
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, v)
		}
	})
}

func parseDotEnv(r io.Reader, set func(k, v string)) error {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		if k != "" {
			set(k, v)
		}
	}
	return sc.Err()
}
