// Package daemon runs one Loadline server, from taking its port to closing its
// history. It writes to its log and never to a terminal: what its caller has to
// say, Serve returns.
package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dsj7419/loadline/internal/accounts"
	"github.com/dsj7419/loadline/internal/browser"
	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/demo"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/logfile"
	"github.com/dsj7419/loadline/internal/loopback"
	"github.com/dsj7419/loadline/internal/poll"
	"github.com/dsj7419/loadline/internal/projectmap"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/server"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/spool"
	"github.com/dsj7419/loadline/internal/timer"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/web"
	"github.com/dsj7419/loadline/internal/wire"
)

const (
	// shutdownTimeout bounds a graceful shutdown, together with the wait for
	// the workers and the writing of the history that follow it. Closing the
	// database after that has a limit of its own, and whoever waits for this
	// server allows it serverlock.ReleaseWithin for all of it.
	shutdownTimeout = 5 * time.Second
	// workersTimeout bounds the wait for the workers, from when they are told
	// to stop. A healthy one takes up to some 2 s, as claudecli waits for the
	// output of a claude it has killed. One that takes longer most likely hangs
	// in a call to the system, which nothing can end. The time that is left of
	// shutdownTimeout is for the history.
	workersTimeout = 3 * time.Second
	// drainEvery spaces the drains of the spool after the one at startup.
	drainEvery = 10 * time.Second
	// keepAway is how long the open sessions of a dir that cannot be looked at
	// stay as they are without a sign of any. Its drive may never come back.
	keepAway = day
	// idleCheckEvery spaces the checks for a live session that decide when
	// the server has been idle long enough to exit.
	idleCheckEvery = 15 * time.Second

	// shutdownTimedOutMessage is the message of the log record that says a
	// graceful shutdown ran out of time.
	shutdownTimedOutMessage = "graceful shutdown timed out"

	logName = "loadline.log"
	// logMaxBytes and logKeep bound the server's log: it rotates at 5 MB
	// and keeps the two files before the current one.
	logMaxBytes = 5 << 20
	logKeep     = 2
)

// Options is what Serve needs beyond the config file.
type Options struct {
	Paths config.Paths
	// Version is the release of this Loadline, which the server gives to
	// whoever asks what it is.
	Version string
	// Home is the user's home directory, which holds Claude Code's default
	// config dir.
	Home string
	// Platform gives the port when the config names none, and the folder that
	// the check of the data directory trusts.
	Platform config.Platform
	// Port is the port to listen on. Zero means the configured one.
	Port int
	// NoOpen is the --no-open flag: the server does not open the dashboard
	// as it starts.
	NoOpen bool
	// Demo serves a made-up machine instead of this one: claude never runs,
	// the spool is left alone, and the ingest routes refuse every event, so
	// that the hooks keep theirs for the real server. A demo never takes a
	// port that is already in use.
	Demo bool

	// What follows is for tests to set. Package cli leaves it out, and the
	// server then uses what each names.

	// Runner runs claude. Nil means the claude binary the config names, or
	// the one on PATH.
	Runner claudecli.Runner
	// Clock reads the time. Nil means time.Now.
	Clock func() time.Time
	// Ticker schedules all the server's deferred work: polls, probes,
	// drains, idle checks, the wait before opening the dashboard and the
	// tracker's publishing. Nil means wall-clock timers.
	Ticker tracker.Ticker
	// HealthTimeout bounds the check, when the port is taken, that a
	// Loadline server answers there. Zero means serverclient.PatientTimeout.
	HealthTimeout time.Duration
	// Ready, when set, is called with the address the server listens on
	// once it is serving.
	Ready func(addr string)
	// Open opens the dashboard's URL in a browser. Nil means browser.Open.
	Open func(url string, b browser.Browser) error
	// BootTime returns when the machine started, which tells whether the
	// dashboard was opened earlier this boot. Nil means bootTime.
	BootTime func() (time.Time, error)
	// secure makes the data directory private. Nil means datadir.Secure, which
	// nothing on disk makes drop events and then fail on demand where the log may
	// still be written.
	secure func(dir, trustFrom string) (droppedSpoolEvents int, err error)
	// listen listens on port of the loopback interface. Nil means
	// loopback.Listen, whose listeners don't fail on demand.
	listen func(ctx context.Context, port int) (net.Listener, error)
	// acquire takes the history's lock. Nil means serverlock.Acquire. No file
	// system at hand refuses locks.
	acquire func(ctx context.Context, path string, wait time.Duration, after timer.AfterFunc) (*serverlock.Lock, error)
	// removeAside removes the binaries earlier upgrades moved aside in dataDir.
	// Nil means selfinstall.RemoveAside, which nothing on disk makes fail on
	// demand.
	removeAside func(dataDir string) ([]string, error)
	// physicalPath returns the path a session's folder really has, with every
	// link on the way followed. Nil means fspath.FinalPath.
	physicalPath func(path string) (string, error)
	// beforeHistoryClose, when set, is called as the server shuts down,
	// just before it writes what the history still holds and closes it.
	beforeHistoryClose func()
}

// ErrAlreadyServing says that another Loadline server, or a demo, already has
// the port, so this one left it alone. It is no failure: binding the port is
// what keeps to one server per machine. Serve returns it for a caller that says
// so to whoever typed the command, as serve does.
var ErrAlreadyServing = errors.New("another Loadline server already serves the port")

// Serve runs the server until ctx ends, it is asked to stop or no session
// has been live for the configured idle time, then shuts it down gracefully.
// It returns why the server could not start, or why it could no longer serve,
// and ErrAlreadyServing when another loadline already serves the port: binding
// the port is what keeps to one server per machine. A server that has stopped
// answering may still be writing the history, so once it has the port, a server
// waits for that one to close it, up to serverlock.ReleaseWithin, before it
// opens the history itself. It makes the data directory private to the user
// each time it starts. It logs what it returns as well, as far as it can, and
// whatever else the server has to say goes to its log alone.
func Serve(ctx context.Context, o Options) error {
	failToStart := func(err error) error {
		logStartFailure(o.Paths.DataDir, o.Platform.TrustFrom, err)
		return err
	}
	cfg, err := o.Platform.Load(o.Paths.ConfigFile, o.Home)
	if err != nil {
		return failToStart(err)
	}
	// Load has checked that the projects make a map.
	projects, err := cfg.ProjectMap(o.Home)
	if err != nil {
		return failToStart(err)
	}
	port := cfg.Port
	if o.Port != 0 {
		if err := config.ValidatePort(o.Port); err != nil {
			return failToStart(err)
		}
		port = o.Port
	}
	// Before the token is read, which a list of its own may keep from the
	// user, and the log and the history are written there.
	relaxed, err := secureServedDataDir(o)
	if err != nil {
		return failToStart(err)
	}
	listen := o.listen
	if listen == nil {
		listen = loopback.Listen
	}
	listener, err := listen(ctx, port)
	if err != nil {
		served, refusal := listenRefusal(ctx, port, o, err)
		if refusal != nil {
			return failToStart(refusal)
		}
		if served {
			return ErrAlreadyServing
		}
		return nil
	}
	// lockless is why the history goes without its lock, on a file system
	// that takes none, and unrecorded why the lock's file does not name
	// this server.
	var lockless, unrecorded error
	if !o.Demo {
		// A demo holds no history. Released last, once the log has closed
		// too, so that the next server opens neither while this one has it.
		lock, err := lockHistory(ctx, o, port)
		if lock != nil {
			defer func() { _ = lock.Release() }()
		}
		switch {
		case ctx.Err() != nil:
			// Stopped while it waited: the history is the next server's,
			// whether this one got the lock or not.
			_ = listener.Close()
			return nil
		case errors.Is(err, serverlock.ErrUnsupported):
			// Servers ran there before they took the lock.
			lockless = err
		case err != nil:
			_ = listener.Close()
			return failToStart(err)
		default:
			unrecorded = lock.Record(serverlock.Holder{Port: port, PID: os.Getpid(), PortGiven: o.Port != 0})
		}
		if err := MayStart(ctx, o.Paths, o.Version); err != nil {
			_ = listener.Close()
			return failToStart(err)
		}
	}
	// Read once the history and the port are ours, so a token rotate that swaps
	// the token under the history lock has finished first. A demo holds no lock
	// and reads it here too.
	tok, err := token.Ensure(o.Paths.TokenFile)
	if err != nil {
		_ = listener.Close()
		return failToStart(err)
	}
	// Opened only once the port and the history are ours, so that one
	// server at a time writes the log.
	logs, err := logfile.Open(filepath.Join(o.Paths.DataDir, logName), logMaxBytes, logKeep)
	if err != nil {
		_ = listener.Close()
		return err
	}
	defer func() { _ = logs.Close() }()

	log := slog.New(slog.NewTextHandler(logs, nil))
	if relaxed != nil {
		log.Warn("data directory check relaxed for the demo", "problem", relaxed)
	}
	if lockless != nil {
		log.Warn("the data directory's file system takes no lock: a server that starts as another stops "+
			"may read the history before that one has written all of it", "err", lockless)
	}
	if unrecorded != nil {
		log.Warn("could not record this server in the lock's file: a server that cannot start beside it "+
			"cannot name it, and install cannot find it on another port", "err", unrecorded)
	}
	if !o.Demo {
		// A demo serves a made-up machine and leaves the real one's files
		// alone.
		removeAsideAndLog(log, o)
	}
	s := newInstance(ctx, o, cfg, projects, port, tok, log)
	return s.run(ctx, listener)
}

// lockHistory takes the lock that keeps the history to one server, waiting
// up to serverlock.ReleaseWithin for the server before to let go of it, on
// o's timers, or until ctx ends. The holder of a lock still held after that
// is named for a server that was to serve port.
func lockHistory(ctx context.Context, o Options, port int) (*serverlock.Lock, error) {
	var after timer.AfterFunc
	if o.Ticker != nil {
		after = o.Ticker.AfterFunc
	}
	acquire := o.acquire
	if acquire == nil {
		acquire = serverlock.Acquire
	}
	lock, err := acquire(ctx, o.Paths.ServerLock, serverlock.ReleaseWithin, after)
	if errors.Is(err, serverlock.ErrHeld) {
		return nil, historyHeldError(o.Paths.ServerLock, port)
	}
	return lock, err
}

// historyHeldError says which server holds the history's lock at lockPath,
// as it recorded itself, and what ends it, for a server that was to serve
// port. One that serves another port, as after the port changed in the
// config, holds it for as long as a session keeps it busy. One recorded on
// port no longer answers there, since this server has the port: it is
// stopping.
func historyHeldError(lockPath string, port int) error {
	holder, known := serverlock.ReadHolder(lockPath)
	switch {
	case !known:
		return errors.New("another Loadline server holds the data directory; if you changed port in the config, " +
			"or started a server with serve --port, stop that one with loadline stop --port <its port>")
	case holder.Port == port:
		return fmt.Errorf("the Loadline server stopping on port %d (process %d) still holds the data directory; "+
			"try again once it has exited", holder.Port, holder.PID)
	default:
		return fmt.Errorf("the Loadline server on port %d (process %d) holds the data directory; stop it with loadline stop --port %d",
			holder.Port, holder.PID, holder.Port)
	}
}

// removeAsideAndLog removes the binaries earlier upgrades moved aside in o's
// data directory that nothing runs any more, and logs which went. One that still
// runs, such as that of a previous server still shutting down, goes on a
// later start. What fails is a warning in the log: it never keeps the server
// from starting.
func removeAsideAndLog(log *slog.Logger, o Options) {
	removeAside := o.removeAside
	if removeAside == nil {
		removeAside = selfinstall.RemoveAside
	}
	removed, err := removeAside(o.Paths.DataDir)
	for _, path := range removed {
		log.Info("removed a binary an earlier upgrade replaced", "path", path)
	}
	if err != nil {
		log.Warn("could not remove the binaries earlier upgrades replaced", "err", err)
	}
}

// secureServedDataDir prepares the data directory as datadir.Secure does.
// A demo holds no real data, takes no events, installs no binary, and no
// hook runs anything from its data directory, so for a demo the check that
// nobody else can move the directory aside only reports, as relaxed, what it
// would refuse, for the log: the directory is still made private, with
// nothing in it but Loadline's own files and no link among them.
//
// It logs the events that were dropped itself, since the server may yet fail or
// give way to another one. The log of a directory that it secured is safe to write,
// even where what is left of a moved spool has usersAlone say no.
func secureServedDataDir(o Options) (relaxed, err error) {
	dir, trustFrom := o.Paths.DataDir, o.Platform.TrustFrom
	if !o.Demo {
		secure := o.secure
		if secure == nil {
			secure = datadir.Secure
		}
		dropped, err := secure(dir, trustFrom)
		if dropped > 0 && (err == nil || usersAlone(dir, trustFrom)) {
			appendToLog(dir, func(log *slog.Logger) {
				log.Warn("the spool let other users of the computer write to it, so it was made anew and waiting hook events were dropped",
					"dropped", dropped)
			})
		}
		return nil, err
	}
	if err := datadir.Make(dir); err != nil {
		return nil, err
	}
	return datadir.Verify(dir, trustFrom), nil
}

// listenRefusal says what came of a listen that failed: a refusal, in the words
// that a command gives, or nothing about a port that a loadline already serves,
// which is no failure: two sessions that start together each start a server, and
// the one that loses the race leaves quietly. So does one that finds a server
// that holds the port and the history's lock, but answers nothing, as it starts,
// stops or is too busy to. And so does one that takes its port from the
// config, and finds nothing answering there, while the server from before that
// port changed holds the history: the port may be another such spare's, which
// answers nothing while it waits for the history, and none starts until install
// has moved that server. Another program that says nothing looks the same, and
// goes unnamed until then. One that answers is no spare, and is named. One
// given its port, with serve --port, says that another program has it. A
// demo is not one of them, and says why it cannot start.
//
// served tells that a Loadline server, or a demo, is what has the port, which
// is no other program's, so that a caller with someone to tell can say so. A
// spare whose server from before a port change holds the history elsewhere is
// no served port: what has the port is a spare, or another program that says
// nothing.
//
// What holds the port is given serverclient.PatientTimeout to answer: a
// development server may take that long over its first page. A Loadline
// server that runs answers at once, so this holds up no server that finds one
// there.
func listenRefusal(ctx context.Context, port int, o Options, err error) (served bool, refusal error) {
	client := serverclient.Client{BaseURL: wire.BaseURL(port), HealthTimeout: cmp.Or(o.HealthTimeout, serverclient.PatientTimeout)}
	// answered tells of client's health check below.
	ctx, answered := serverclient.NoteAnswer(ctx)
	history := serverctl.History{LockPath: o.Paths.ServerLock, Acquire: o.acquire}
	switch {
	case loopback.Denied(err):
		return false, fmt.Errorf("port %d %s; pass --port to use another", port, loopback.DeniedReason)
	case !loopback.InUse(err):
		return false, fmt.Errorf("listen on port %d: %w", port, err)
	case o.Demo:
		return false, fmt.Errorf("port %d is in use (a Loadline server may be running); pass --port to run the demo elsewhere", port)
	case client.Healthy(ctx), history.HeldFor(port): //nolint:contextcheck // it asks for the lock without waiting
		return true, nil
	case o.Port == 0 && !answered() && history.HeldSincePortChange(port): //nolint:contextcheck // it asks for the lock without waiting
		return false, nil
	default:
		return false, fmt.Errorf("port %d is in use by another program", port)
	}
}

// instance is one running server and the work it runs beside its routes.
type instance struct {
	opts      Options
	port      int
	idleAfter time.Duration
	clock     func() time.Time
	after     timer.AfterFunc
	log       *slog.Logger
	failures  *failureLog
	opener    dashboardOpener
	// stopAsked is closed once a request has asked the server to stop.
	stopAsked chan struct{}

	tracker *tracker.Tracker
	srv     *server.Server
	spool   spool.Queue
	// configured holds the config dirs of the accounts the config names.
	// configured, dropped, poller and prober are nil in demo mode.
	configured []domain.ConfigDir
	dropped    *droppedDirs
	poller     *poll.Poller
	prober     *accounts.Prober
	// history is nil in demo mode, when its database cannot be opened, and
	// once it could not be restored.
	history *history
}

func newInstance(ctx context.Context, o Options, cfg config.Config, projects *projectmap.Map, port int, token []byte, log *slog.Logger) *instance {
	clock := o.Clock
	if clock == nil {
		clock = time.Now
	}
	var after timer.AfterFunc
	if o.Ticker != nil {
		after = o.Ticker.AfterFunc
	}
	s := &instance{
		opts:      o,
		port:      port,
		idleAfter: time.Duration(cfg.IdleExitMinutes) * time.Minute,
		clock:     clock,
		after:     after,
		log:       log,
		failures:  newFailureLog(log, clock),
		opener:    newDashboardOpener(o, cfg),
		stopAsked: make(chan struct{}),
		spool:     spool.Queue{Dir: o.Paths.SpoolDir, MaxFiles: spool.DefaultMaxFiles},
	}

	trackerCfg := tracker.Config{
		Alerts: domain.AlertConfig{
			WeeklyPct:     cfg.Alerts.WeeklyPct,
			ContextPct:    cfg.Alerts.ContextPct,
			NeedsYouAfter: time.Duration(cfg.Alerts.NeedsYouSeconds) * time.Second,
		},
		Ticker: o.Ticker,
		Log:    log,
	}
	deps := server.Deps{
		Token: token, Port: port, Static: web.FS(), Version: o.Version, Clock: clock, Log: log, Demo: o.Demo,
		// A request repeated while the server stops changes nothing.
		Stop: sync.OnceFunc(func() { close(s.stopAsked) }),
	}
	if o.Demo {
		trackerCfg.Accounts = demo.AccountConfigs(clock())
		// The demo's patterns are constants, and a test builds the map from
		// them, so New never fails here.
		trackerCfg.Projects, _ = projectmap.New(demo.Projects())
		s.tracker = tracker.New(clock, trackerCfg, tracker.NopRecorder{})
		seedDemo(s.tracker, clock())
		deps.State = s.tracker
		s.srv = server.New(deps)
		return s
	}

	defaultDir := config.ResolveConfigDir("", o.Home)
	dirs, configs := accountConfigs(cfg.Accounts, o.Home)
	s.configured = dirs
	startDirs := slices.Concat(dirs, []domain.ConfigDir{defaultDir})
	trackerCfg.Accounts, trackerCfg.Projects = configs, projects
	if len(cfg.Projects) > 0 {
		// Otherwise no folder belongs to an account, whatever its path, and
		// looking one up would only bother its drive.
		trackerCfg.PhysicalPath = o.physicalPath
		if trackerCfg.PhysicalPath == nil {
			trackerCfg.PhysicalPath = fspath.FinalPath
		}
	}
	// Credit estimates count no further back than the history keeps, which
	// is all a restart gives back.
	trackerCfg.CreditDays = cfg.RetentionDays
	s.history = s.openHistory(ctx, cfg.RetentionDays)
	// It records nothing until the history is restored.
	s.tracker = tracker.New(clock, trackerCfg, tracker.NopRecorder{})

	runner := o.Runner
	if runner == nil {
		runner = claudecli.NewExec(cfg, o.Home)
	}
	client := claudecli.Client{R: runner}
	s.dropped = newDroppedDirs()
	s.poller = &poll.Poller{
		List:      s.listSessions(client),
		Sink:      pollSink{Tracker: s.tracker, start: startDirs, dropped: s.dropped},
		Fast:      poll.DefaultFast,
		Slow:      poll.DefaultSlow,
		Debounce:  poll.DefaultDebounce,
		Clock:     clock,
		AfterFunc: after,
	}
	s.prober = &accounts.Prober{
		Status:    s.probeAccount(client),
		Set:       s.tracker.SetAccount,
		Label:     func(dir domain.ConfigDir) string { return configs[dir].Label },
		Every:     accounts.DefaultEvery,
		Clock:     clock,
		AfterFunc: after,
	}
	for _, dir := range startDirs {
		s.prober.Observe(dir)
	}

	deps.State, deps.Kick, deps.OnDir = s.tracker, s.poller.Kick, s.noteDir
	deps.HoldIngest = true
	s.srv = server.New(deps)
	s.poller.OnPoll = s.srv.NotePoll
	return s
}

// accountConfigs returns the config dir of each account the config names, in
// its order, and what it says of them, keyed by those dirs.
func accountConfigs(settings []config.AccountSetting, home string) ([]domain.ConfigDir, map[domain.ConfigDir]domain.AccountConfig) {
	var dirs []domain.ConfigDir
	configs := make(map[domain.ConfigDir]domain.AccountConfig, len(settings))
	for _, account := range settings {
		dir := account.Dir(home)
		dirs = append(dirs, dir)
		var credits []domain.CreditGrant
		for _, grant := range account.Credits {
			credits = append(credits, domain.CreditGrant{USD: grant.USD, AddedAt: grant.AddedAt})
		}
		configs[dir] = domain.AccountConfig{
			Label:     account.Label,
			Purpose:   account.Purpose,
			Plan:      account.Plan,
			BudgetUSD: account.DailyBudgetUSD,
			Credits:   credits,
		}
	}
	return dirs, configs
}

// seedDemo fills the tracker with the demo scenario as of now.
func seedDemo(t *tracker.Tracker, now time.Time) {
	accounts, events, requests := demo.Scenario(now)
	for _, a := range accounts {
		t.SetAccount(a)
	}
	for _, e := range events {
		t.Apply(e)
	}
	for _, r := range requests {
		t.RecordAPI(r)
	}
}

// noteDir notes the config dir an event named: a dropped one is polled again,
// and a new one is probed.
func (s *instance) noteDir(dir domain.ConfigDir) {
	s.dropped.named(dir)
	s.prober.Observe(dir)
}

func (s *instance) listSessions(client claudecli.Client) func(context.Context, domain.ConfigDir, time.Time) ([]domain.Poll, error) {
	return func(ctx context.Context, dir domain.ConfigDir, at time.Time) ([]domain.Poll, error) {
		if err := checkDir(dir); err != nil {
			gone, message := errors.Is(err, errNoDir), "config dir cannot be looked at; claude is not run for it"
			if gone {
				message = "config dir not found; claude is not run for it"
			}
			s.failures.note(message, string(dir), err)
			// With none of its sessions open, the dir is neither polled nor
			// probed again until an event names it. One that may come back is
			// polled while a lost one is shown, as that brings it back.
			if !s.tracker.HasOpenIn(dir) && (gone || !s.tracker.HasLostIn(dir)) {
				s.dropped.drop(dir)
				s.prober.Forget(dir)
			}
			if gone || s.tracker.OpenUnseenFor(dir, keepAway) {
				// claude would list no session in a dir that is gone, once it had
				// created it.
				return nil, nil
			}
			return nil, err
		}
		polls, err := client.Agents(ctx, dir, at)
		if err != nil && ctx.Err() == nil {
			s.failures.note("poll failed", string(dir), err)
		}
		return polls, err
	}
}

func (s *instance) probeAccount(client claudecli.Client) func(context.Context, domain.ConfigDir) (claudecli.AuthStatus, error) {
	return func(ctx context.Context, dir domain.ConfigDir) (claudecli.AuthStatus, error) {
		if err := checkDir(dir); err != nil {
			// The poll of dir logs it: every dir that is probed is polled too.
			return claudecli.AuthStatus{}, err
		}
		status, err := client.AuthStatus(ctx, dir)
		if err != nil && ctx.Err() == nil {
			s.failures.note("probe failed", string(dir), err)
		}
		return status, err
	}
}

// run serves on listener and runs the poller, prober, spool drain and idle
// watch beside it, until ctx ends, a request asks it to stop, the server has
// been idle long enough or the listener fails. Then it shuts everything
// down, waits for it, and returns why serving failed, if it did. A worker that
// has not ended within workersTimeout is left behind: it can wake up once the
// history and the log are closed and another server has them.
func (s *instance) run(ctx context.Context, listener net.Listener) error {
	s.log.Info("loadline started", "version", s.opts.Version, "port", s.port, "dataDir", s.opts.Paths.DataDir, "demo", s.opts.Demo)

	// Every request's context ends with the shutdown, so an open event
	// stream lets the shutdown finish instead of holding it to its timeout.
	requests, endRequests := context.WithCancel(context.WithoutCancel(ctx))
	defer endRequests()
	httpServer := newHTTPServer(requests, s.srv.Handler(), s.log)
	httpServer.RegisterOnShutdown(endRequests)
	served := make(chan error, 1)
	go func() { served <- httpServer.Serve(listener) }()
	// Restart recovery begins with what the history kept. It waits until
	// the server is serving, so that a loadline that lost the race for the
	// port finds this one healthy, and ingest waits for it: an event applied
	// first would replace the session it restores. The hooks spool what is
	// refused meanwhile, for the drain below.
	s.history = s.history.restore(ctx, s.tracker)
	// A server stopped by now takes nothing in. Its restore may have been cut
	// short, which leaves it without a history to keep an event in. The hooks
	// spool what it refuses, for the next server.
	if ctx.Err() == nil {
		// The configured accounts are listed from the start, not from the
		// first poll of their dirs, which a missing dir or a failing claude may
		// never bring. Added after the restore, which keeps nothing of an
		// account the tracker already knows.
		s.tracker.AddAccounts(s.configured)
		s.srv.OpenIngest()
	}
	if s.opts.Ready != nil {
		s.opts.Ready(listener.Addr().String())
	}

	work, stopWork := context.WithCancel(ctx)
	defer stopWork()
	var background workers
	idle := make(chan struct{})
	if !s.opts.Demo {
		// Restart recovery: what the hooks spooled while no server ran goes
		// in before the first poll, which would otherwise find those
		// sessions missing, and which confirms what it applied.
		s.drain(work)
		background.start("listing the sessions", func() { s.poller.Run(work) })
		background.start("looking up the accounts", func() { s.prober.Run(work) })
		background.start("reading spooled events", func() { s.drainEvery(work) })
		background.start("deleting old history", func() { s.history.pruneEvery(work) })
	}
	background.start("opening the dashboard", func() { s.openDashboard(work) })
	if s.idleAfter > 0 {
		background.start("checking whether the server is idle", func() {
			if waitIdle(work, s.tracker.HasLive, s.idleAfter, s.clock, s.after) {
				close(idle)
			}
		})
	}

	var serveErr error
	select {
	case <-ctx.Done():
		s.log.Info("loadline stopping", "reason", "stop requested")
	case <-s.stopAsked:
		// The graceful shutdown below waits for the stop request's own
		// answer before the tracker and the history close.
		s.log.Info("loadline stopping", "reason", "asked to stop")
	case <-idle:
		s.log.Info("loadline stopping", "reason", "idle", "idleFor", s.idleAfter)
	case serveErr = <-served:
		s.log.Error("loadline stopping", "reason", "serving failed", "err", serveErr)
	}

	stopWork()
	giveUp := make(chan struct{})
	stopGivingUp := s.after.Start(workersTimeout, func() { close(giveUp) })
	defer stopGivingUp()
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := httpServer.Shutdown(shutdown); err != nil {
		s.log.Warn(shutdownTimedOutMessage, "err", err)
		_ = httpServer.Close()
	}
	if serveErr == nil {
		if err := <-served; !errors.Is(err, http.ErrServerClosed) {
			s.log.Error("serving failed", "err", err)
		}
	}
	if unfinished := background.wait(giveUp); len(unfinished) > 0 {
		s.log.Warn("gave up waiting for work that has not ended; a folder or drive that does not answer can hold it up",
			"work", strings.Join(unfinished, ", "))
	}
	s.tracker.Close()
	if s.opts.beforeHistoryClose != nil {
		s.opts.beforeHistoryClose()
	}
	s.history.close(shutdown)
	s.log.Info("loadline stopped")
	if serveErr != nil {
		return fmt.Errorf("the server stopped, since serving on port %d failed: %w", s.port, serveErr)
	}
	return nil
}

// newHTTPServer returns the server for handler. Its limits bound what a
// slow or stalled client can hold; an event stream sets a write deadline of
// its own for each write. Every request's context derives from base.
func newHTTPServer(base context.Context, handler http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		BaseContext:       func(net.Listener) context.Context { return base },
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// drain applies the hook events the spool holds and returns how many. An
// event that can never be applied is set aside, so that it cannot hold up
// the ones after it. Once ctx has ended the drain stops, and what is left
// waits for the next one.
func (s *instance) drain(ctx context.Context) int {
	undeliverable := 0
	drained, err := s.spool.Drain(func(env protocol.Envelope) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.srv.ApplySpooledHook(env); err != nil {
			undeliverable++
			return fmt.Errorf("%w: %w", spool.ErrUndeliverable, err)
		}
		return nil
	})
	if drained > 0 || undeliverable > 0 {
		s.log.Info("spool drained", "events", drained, "setAside", undeliverable)
	}
	if err != nil && ctx.Err() == nil {
		s.failures.note("spool drain failed", s.spool.Dir, err)
	}
	return drained
}

// drainEvery drains the spool every drainEvery until ctx ends, and asks for
// a poll to confirm what each drain applied: a hook that found the server
// busy or not yet listening spools its event.
func (s *instance) drainEvery(ctx context.Context) {
	for s.after.Sleep(ctx, drainEvery) {
		if s.drain(ctx) > 0 {
			s.poller.Kick()
		}
	}
}

// waitIdle reports true once no session has been live for idleAfter, as
// checks every idleCheckEvery see it, or false when ctx ends first. The
// span starts at the first check that finds no live session, so the server
// never leaves earlier than idleAfter after the last one it saw.
func waitIdle(ctx context.Context, live func() bool, idleAfter time.Duration, clock func() time.Time, after timer.AfterFunc) bool {
	var idleSince time.Time
	for {
		switch now := clock(); {
		case live():
			idleSince = time.Time{}
		case idleSince.IsZero():
			idleSince = now
		case now.Sub(idleSince) >= idleAfter:
			return true
		}
		if !after.Sleep(ctx, idleCheckEvery) {
			return false
		}
	}
}

// pollSink is the tracker as the poller sees it: the dirs of the accounts
// it knows, and the dirs known from the start, before any event named them,
// less the dropped ones.
type pollSink struct {
	*tracker.Tracker
	start   []domain.ConfigDir
	dropped *droppedDirs
}

func (s pollSink) KnownDirs() []domain.ConfigDir {
	dirs := append(s.Tracker.KnownDirs(), s.start...)
	slices.Sort(dirs)
	return s.dropped.known(slices.Compact(dirs))
}
