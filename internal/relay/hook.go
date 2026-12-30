package relay

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/spool"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/wire"
)

// hookSendTimeout bounds the hook's post to the server. Hooks run
// asynchronously, so this bounds only how long the hook process lives.
// Tests that count posts without being about this bound lengthen it, so
// that a loaded machine cannot make them miss one.
var hookSendTimeout = 300 * time.Millisecond

// sessionStart is the hook event that starts the server when none runs.
const sessionStart = "SessionStart"

const hookUsage = `Usage: loadline hook

Forwards the Claude Code hook event on stdin to the Loadline server, and
prints nothing. Claude Code runs it: loadline install wires it in.
`

// RunHookCommand runs the hook command for this process. It passes over every
// argument but -h and --help, as a wrong one must not disturb the session.
func RunHookCommand(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		return console.PrintStdout(stdio, hookUsage)
	}
	paths, err := platform.Paths()
	if err != nil {
		return console.ExitOK
	}
	env := processEnv()
	// A fault in the config is the doctor's to report: a hook stays silent.
	cfg, _, _ := platform.LoadOrDefaults(paths.ConfigFile, env.Home)
	return RunHook(ctx, stdio.In, env, paths, cfg)
}

// RunHook forwards the Claude Code hook event on in to the server and
// returns 0, whatever happens. It writes nothing anywhere, since Claude Code
// reads what a hook prints, and every failure is silent, since a hook must
// not disturb the session it reports on.
//
// Only the allowlisted fields of the event, protocol.HookInput, leave the
// process. On SessionStart it starts the server if none answers. An event
// the server does not take is spooled, under the event ID it was sent with,
// for the server to drain later; one the server could never take, such as
// an event without a session, is dropped.
func RunHook(ctx context.Context, in io.Reader, env Env, paths config.Paths, cfg config.Config) int {
	input, err := protocol.ReadClaudeHookInput(in)
	if err != nil {
		return console.ExitOK
	}
	payload, err := json.Marshal(input)
	if err != nil {
		return console.ExitOK
	}
	envelope, err := newEnvelope(env, protocol.KindHook, payload)
	if err != nil {
		return console.ExitOK
	}
	if _, err := protocol.HookEvent(envelope, input); err != nil {
		return console.ExitOK
	}

	client := serverclient.Client{BaseURL: wire.BaseURL(cfg.Port), HealthTimeout: env.HealthTimeout}
	if input.HookEventName == sessionStart && !client.Healthy(ctx) {
		_ = env.Spawn(env.Exe, "serve")
	}

	queue := spool.Queue{Dir: paths.SpoolDir, MaxFiles: spool.DefaultMaxFiles}
	// A spooled copy carries no target: it goes to disk, and the target never
	// does, so a spooled prompt shows its tool and no target. The copy is made
	// only when there is something to spool, never on the send that succeeds.
	spoolCopy := func() {
		if spoolEnvelope, err := withoutTarget(envelope, input); err == nil {
			_ = queue.Put(spoolEnvelope)
		}
	}

	tok, err := token.Ensure(paths.TokenFile)
	if err != nil {
		spoolCopy()
		return console.ExitOK
	}
	client.Token = tok
	ctx, cancel := context.WithTimeout(ctx, hookSendTimeout)
	defer cancel()
	if err := client.Send(ctx, wire.HookPath, envelope); err != nil {
		spoolCopy()
	}
	return console.ExitOK
}

// withoutTarget returns a copy of envelope, under the same ID and time, whose
// payload carries no tool_target. The server keeps a target in memory only
// while a prompt waits; a spooled event is drained later, so its copy carries
// none, and the target reaches neither the spool nor the disk beneath it.
func withoutTarget(envelope protocol.Envelope, input protocol.HookInput) (protocol.Envelope, error) {
	input.ToolTarget = ""
	payload, err := json.Marshal(input)
	if err != nil {
		return protocol.Envelope{}, err
	}
	envelope.Payload = payload
	return envelope, nil
}
