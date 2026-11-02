// Package external is the adapter for bridges: programs in any language
// that translate the reference protocol (adapter/canonical/wire, version
// wire.ProtocolVersion) to a service rteval has no adapter for. rteval
// launches one bridge process per session and speaks JSON lines over its
// stdin and stdout; the bridge's stderr is kept as bridge.log in the run's
// artifact. See docs/external-adapter.md.
//
//	my-agent:
//	  adapter: external
//	  command: ["python3", "bridges/my_agent.py"]
//	  capabilities: [audio.input, audio.output, agent.realtime]
//	  config:
//	    api_key: ${MY_KEY}          # given to the bridge in session.start
package external

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/tendant/rteval/adapter/canonical"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/fault"
)

// Name is the adapter identifier used in targets files.
const Name = "external"

// LogFile is the bridge's stderr, in the run's artifact directory.
const LogFile = "bridge.log"

// HandshakeTimeout bounds how long a bridge may take to answer
// session.start.
var HandshakeTimeout = 15 * time.Second

// Adapter implements session.Adapter and session.TargetCapabilities.
type Adapter struct{}

// Name implements session.Adapter.
func (Adapter) Name() string { return Name }

// Capabilities implements session.Adapter: none of its own; a target
// declares what its bridge offers.
func (Adapter) Capabilities() capability.Set { return capability.Set{} }

// CapabilitiesFor implements session.TargetCapabilities.
func (Adapter) CapabilitiesFor(cfg target.Config) capability.Set {
	return capability.NewSet(cfg.Capabilities...)
}

// Open implements session.Adapter: launch the bridge and handshake.
func (a Adapter) Open(ctx context.Context, cfg target.Config, rec *timeline.Recorder) (session.Session, error) {
	s, _, err := a.open(ctx, cfg, rec)
	if err != nil {
		return nil, err
	}
	return s, nil
}

func (Adapter) open(ctx context.Context, cfg target.Config, rec *timeline.Recorder) (*canonical.Session, *stdioLink, error) {
	if len(cfg.Command) == 0 {
		return nil, nil, fmt.Errorf("external: target %s: command is required", cfg.Name)
	}
	if len(cfg.Capabilities) == 0 {
		return nil, nil, fmt.Errorf("external: target %s: capabilities are required (what the bridge offers)", cfg.Name)
	}
	format, err := canonical.FormatFrom(cfg)
	if err != nil {
		return nil, nil, fmt.Errorf("external: %w", err)
	}
	var logFile *os.File
	if dir := session.LogDirFromContext(ctx); dir != "" {
		if logFile, err = os.OpenFile(filepath.Join(dir, LogFile), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err != nil {
			return nil, nil, fmt.Errorf("external: %w", err)
		}
	}
	cmd := exec.Command(cfg.Command[0], cfg.Command[1:]...)
	cmd.Env = os.Environ()
	link, err := launch(cmd, logFile, fault.FromContext(ctx))
	if err != nil {
		if logFile != nil {
			logFile.Close()
		}
		return nil, nil, fmt.Errorf("external: start bridge for %s (%s): %w", cfg.Name, cfg.Command[0], err)
	}
	hctx, cancel := context.WithTimeout(ctx, HandshakeTimeout)
	defer cancel()
	s, err := canonical.Start(hctx, link, rec, canonical.StartOptions{
		Format: format, Tools: session.ToolsFromContext(ctx), Config: cfg.Config,
		RequireProtocol: true, Declared: capability.NewSet(cfg.Capabilities...),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("external: bridge for %s: %w%s", cfg.Name, err, link.stderrTail())
	}
	return s, link, nil
}
