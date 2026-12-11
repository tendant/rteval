// Package rteval bundles what a run needs besides the binary: the
// scenarios, benchmarks, fixtures, load profiles, the bridges, the CI
// workflow and the example targets file, so an installed rteval works
// without a clone of the repository.
// The CLI unpacks them to a cache directory on first use (cmd/rteval,
// builtin.go), keeping the layout so scenarios' relative fixture paths
// resolve as in the repository.
package rteval

import "embed"

// Bundle holds the built-in files under their repository paths.
//
//go:embed targets.yaml
//go:embed benchmarks/*.yaml
//go:embed profiles/*.yaml
//go:embed scenarios/*/*.yaml scenarios/*/*/*.yaml
//go:embed fixtures/*.wav fixtures/*.txt
//go:embed bridges/*.py
//go:embed ci/*.yml
var Bundle embed.FS
