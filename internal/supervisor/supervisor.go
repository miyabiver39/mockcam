// Package supervisor runs one FFmpeg subprocess per stream profile, restarts
// it when it dies, and hot-reloads individual profiles on configuration
// changes without disturbing the others.
package supervisor

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"mockcam/internal/config"
	"mockcam/internal/frames"
)

// CommandFactory creates the process for one FFmpeg invocation. It exists so
// tests can substitute a harmless helper process for the real binary.
type CommandFactory func(ctx context.Context, name string, args ...string) *exec.Cmd

// Option customises a Supervisor.
type Option func(*Supervisor)

// WithCommandFactory overrides how worker processes are spawned.
func WithCommandFactory(f CommandFactory) Option {
	return func(s *Supervisor) { s.newCommand = f }
}

// WithBinary overrides the FFmpeg executable name/path.
func WithBinary(name string) Option {
	return func(s *Supervisor) { s.binary = name }
}

// WithFrameSink enables the MJPEG preview side output and delivers every
// decoded JPEG frame to sink (normally a *frames.Store).
func WithFrameSink(sink frames.Sink) Option {
	return func(s *Supervisor) {
		s.frameSink = sink
		s.preview = DefaultPreview()
	}
}

// WithPreview overrides the preview side-output settings.
func WithPreview(p PreviewOptions) Option {
	return func(s *Supervisor) { s.preview = p }
}

// WithFeatures declares what the installed FFmpeg supports.
func WithFeatures(features Features) Option {
	return func(s *Supervisor) { s.features = features }
}

// WithView supplies the current virtual PTZ view. Workers apply it to the
// picture when they start and again whenever SyncPTZ is called.
func WithView(view func() View) Option {
	return func(s *Supervisor) { s.view = view }
}

// WithTimings overrides the restart/stop delays (mainly to speed up tests).
func WithTimings(restartDelay, startFailDelay, stopGrace, killGrace time.Duration) Option {
	return func(s *Supervisor) {
		s.restartDelay = restartDelay
		s.startFailDelay = startFailDelay
		s.stopGrace = stopGrace
		s.killGrace = killGrace
	}
}

// WorkerStatus is a read-only view of one worker for diagnostics.
type WorkerStatus struct {
	Token    string `json:"token"`
	Running  bool   `json:"running"`
	Restarts int    `json:"restarts"`
	PID      int    `json:"pid,omitempty"`
	// Failing reports that FFmpeg exited and has not stayed up since.
	Failing bool `json:"failing"`
	// LastError is the tail of FFmpeg's output from the latest crash.
	LastError string `json:"last_error,omitempty"`
}

type profileWorker struct {
	token   string
	profile config.ProfileConfig
	cancel  context.CancelFunc
	done    chan struct{}

	mu       sync.Mutex
	proc     *os.Process // set only after a successful Start, guarded by mu
	stopping bool
	restarts int
	started  time.Time
	overlay  string // overlay the worker was started with
	lastErr  string

	ptzDirty chan struct{}
}

// stableAfter is how long a process must run before a previous crash stops
// counting against its profile.
const stableAfter = 5 * time.Second

// Supervisor manages FFmpeg subprocesses for all configured profiles.
type Supervisor struct {
	cfgMgr     *config.Manager
	newCommand CommandFactory
	binary     string
	frameSink  frames.Sink
	preview    PreviewOptions
	view       func() View
	features   Features

	restartDelay   time.Duration
	startFailDelay time.Duration
	stopGrace      time.Duration
	killGrace      time.Duration

	mu      sync.Mutex
	workers map[string]*profileWorker
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	pending map[string]bool // deferred refreshes, guarded by mu
}

// NewSupervisor creates a Supervisor. Without options it spawns "ffmpeg"
// from PATH with production timings.
func NewSupervisor(cfgMgr *config.Manager, opts ...Option) *Supervisor {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Supervisor{
		cfgMgr:         cfgMgr,
		newCommand:     exec.CommandContext,
		binary:         "ffmpeg",
		restartDelay:   1 * time.Second,
		startFailDelay: 2 * time.Second,
		stopGrace:      300 * time.Millisecond,
		killGrace:      500 * time.Millisecond,
		workers:        make(map[string]*profileWorker),
		ctx:            ctx,
		cancel:         cancel,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Start launches FFmpeg workers for all configured profiles.
func (s *Supervisor) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg := s.cfgMgr.Get()
	for _, p := range cfg.Profiles {
		s.startWorkerLocked(p, cfg.Server.RTSPPort, cfg.Server.HTTPPort)
	}
	return nil
}

func (s *Supervisor) startWorkerLocked(profile config.ProfileConfig, rtspPort, httpPort int) {
	workerCtx, workerCancel := context.WithCancel(s.ctx)
	w := &profileWorker{
		token:   profile.Token,
		profile: profile,
		cancel:  workerCancel,
		done:    make(chan struct{}),
		started: time.Now(),
		overlay: s.overlaySignature(),

		ptzDirty: make(chan struct{}, 1),
	}
	s.workers[profile.Token] = w

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer close(w.done)
		s.runWorkerLoop(workerCtx, w, rtspPort, httpPort)
	}()
}

// runWorkerLoop keeps one FFmpeg process alive until the worker is stopped.
func (s *Supervisor) runWorkerLoop(ctx context.Context, w *profileWorker, rtspPort, httpPort int) {
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return
		}

		w.mu.Lock()
		if w.stopping {
			w.mu.Unlock()
			return
		}
		if attempt > 0 {
			w.restarts++
		}
		w.mu.Unlock()

		// The command is built and started outside the lock: cmd.Start writes
		// cmd.Process, so the handle is only published (under mu) afterwards.
		preview := s.preview
		preview.Enabled = preview.Enabled && s.frameSink != nil
		view := s.currentView()
		view.Features = s.features
		view.Overlay = s.overlayFor(w.token)
		args := BuildFFmpegArgsWith(w.profile, rtspPort, httpPort, preview, view)
		cmd := s.newCommand(ctx, s.binary, args...)
		if cmd.Cancel != nil {
			cmd.Cancel = func() error { return killProcessTree(cmd.Process) }
		}
		stderrBuf := &tailBuffer{limit: 4096}
		cmd.Stdout = nil
		if preview.Enabled {
			// exec copies stdout into the splitter and Wait() waits for the copy,
			// so every frame emitted before exit is delivered.
			cmd.Stdout = frames.NewSplitter(w.token, s.frameSink)
		}
		cmd.Stderr = stderrBuf
		var stdin io.WriteCloser
		if view.Enabled {
			var err error
			if stdin, err = cmd.StdinPipe(); err != nil {
				log.Printf("[supervisor] PTZ control unavailable for profile '%s': %v", w.token, err)
			}
		}

		log.Printf("[supervisor] Starting FFmpeg for profile '%s'...", w.token)
		if err := cmd.Start(); err != nil {
			log.Printf("[supervisor] Failed to start FFmpeg for profile '%s': %v", w.token, err)
			if !sleepCtx(ctx, s.startFailDelay) {
				return
			}
			continue
		}

		w.mu.Lock()
		w.proc = cmd.Process
		w.started = time.Now()
		stopRequested := w.stopping
		w.mu.Unlock()
		if stopRequested {
			// A stop raced with the start: terminate the fresh process ourselves.
			_ = killProcessTree(cmd.Process)
		}

		exited := make(chan struct{})
		if stdin != nil {
			width, height := outputSize(w.profile)
			go s.driveView(w, stdin, ptzParams(view, width, height), width, height, exited)
		}

		waitErr := cmd.Wait()
		close(exited)

		w.mu.Lock()
		stopping := w.stopping
		w.proc = nil
		if !stopping && ctx.Err() == nil {
			w.lastErr = stderrBuf.lastLines(6)
			if w.lastErr == "" {
				w.lastErr = exitDescription(waitErr)
			}
			if s.features.NoAV1RTP && strings.EqualFold(w.profile.Video.Codec, "AV1") {
				w.lastErr = "AV1 over RTSP needs FFmpeg 8 or newer; the installed version is older.\n" + w.lastErr
			}
		}
		w.mu.Unlock()
		if stopping || ctx.Err() != nil {
			return
		}

		log.Printf("[supervisor] FFmpeg exited for profile '%s' (%v): %s, restarting...",
			w.token, exitDescription(waitErr), tailOf(stderrBuf.lastLines(6), 500))
		if !sleepCtx(ctx, s.restartDelay) {
			return
		}
	}
}

func (s *Supervisor) currentView() View {
	if s.view == nil {
		return View{}
	}
	return s.view()
}

// SyncPTZ tells every worker that the PTZ position changed. It never blocks.
func (s *Supervisor) SyncPTZ() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.workers {
		select {
		case w.ptzDirty <- struct{}{}:
		default:
		}
	}
}

// ptzCommandInterval limits how often commands are written. FFmpeg handles
// one interactive command per 100 ms, so anything faster would queue up.
const ptzCommandInterval = 500 * time.Millisecond

// driveView forwards PTZ changes to a running FFmpeg through its interactive
// filter-command interface on stdin.
func (s *Supervisor) driveView(w *profileWorker, stdin io.Writer, sent ptzValues, width, height int, exited <-chan struct{}) {
	for {
		select {
		case <-exited:
			return
		case <-w.ptzDirty:
		}
		next := ptzParams(s.currentView(), width, height)
		var cmds strings.Builder
		if next.cropW != sent.cropW {
			fmt.Fprintf(&cmds, "ccrop@ptz -1 w %d\n", next.cropW)
		}
		if next.cropH != sent.cropH {
			fmt.Fprintf(&cmds, "ccrop@ptz -1 h %d\n", next.cropH)
		}
		if next.cropX != sent.cropX {
			fmt.Fprintf(&cmds, "ccrop@ptz -1 x %s\n", next.cropX)
		}
		if next.cropY != sent.cropY {
			fmt.Fprintf(&cmds, "ccrop@ptz -1 y %s\n", next.cropY)
		}
		if cmds.Len() == 0 {
			continue
		}
		if _, err := io.WriteString(stdin, cmds.String()); err != nil {
			return
		}
		sent = next
		select {
		case <-exited:
			return
		case <-time.After(ptzCommandInterval):
		}
	}
}

// RestartProfile hot-reloads a single profile with its current configuration.
func (s *Supervisor) RestartProfile(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	prof, ok := s.cfgMgr.GetProfile(token)
	if !ok {
		return fmt.Errorf("profile '%s' not found", token)
	}
	cfg := s.cfgMgr.Get()

	if old, exists := s.workers[token]; exists {
		s.stopWorker(old)
		delete(s.workers, token)
	}

	s.startWorkerLocked(prof, cfg.Server.RTSPPort, cfg.Server.HTTPPort)
	log.Printf("[supervisor] Profile '%s' restarted with updated config", token)
	return nil
}

// refreshHandover is how long a replaced worker keeps publishing while its
// successor starts up. The RTSP server switches over on the successor's first
// video packet, so readers see no gap.
const refreshHandover = 3 * time.Second

// RefreshProfile replaces the worker of a profile without interrupting the
// stream: the new FFmpeg starts (with a fresh key frame) before the old one is
// stopped. Used for on-demand key frames and overlay changes.
//
// At most one replacement per refreshHandover is started, which bounds the
// number of processes a client can spawn.
func (s *Supervisor) RefreshProfile(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshLocked(token)
}

func (s *Supervisor) refreshLocked(token string) error {
	if s.ctx.Err() != nil {
		return nil
	}
	prof, ok := s.cfgMgr.GetProfile(token)
	if !ok {
		return fmt.Errorf("profile '%s' not found", token)
	}
	cfg := s.cfgMgr.Get()

	if old := s.workers[token]; old != nil {
		if age := time.Since(old.started); age < refreshHandover {
			// A worker that has only just started delivers a key frame anyway.
			// Only a changed picture needs another one, once it has settled.
			if (old.profile != prof || old.overlay != s.overlaySignature()) && !s.pending[token] {
				if s.pending == nil {
					s.pending = map[string]bool{}
				}
				s.pending[token] = true
				time.AfterFunc(refreshHandover-age, func() {
					s.mu.Lock()
					defer s.mu.Unlock()
					delete(s.pending, token)
					if _, running := s.workers[token]; running {
						_ = s.refreshLocked(token)
					}
				})
			}
			return nil
		}
		old.mu.Lock()
		old.stopping = true // never restart it
		old.mu.Unlock()
		time.AfterFunc(refreshHandover, func() { s.stopWorker(old) })
	}
	s.startWorkerLocked(prof, cfg.Server.RTSPPort, cfg.Server.HTTPPort)
	return nil
}

// StopProfile stops the FFmpeg worker of a (deleted) profile.
func (s *Supervisor) StopProfile(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if old, exists := s.workers[token]; exists {
		s.stopWorker(old)
		delete(s.workers, token)
		log.Printf("[supervisor] Profile '%s' stopped", token)
	}
}

// stopWorker asks the process to terminate (SIGTERM), then kills it if it
// does not exit within stopGrace, and finally waits for the worker goroutine.
func (s *Supervisor) stopWorker(w *profileWorker) {
	w.mu.Lock()
	w.stopping = true
	proc := w.proc
	w.mu.Unlock()
	w.cancel()

	if proc != nil {
		_ = proc.Signal(syscall.SIGTERM) // no-op on Windows; Kill follows
		select {
		case <-w.done:
			return
		case <-time.After(s.stopGrace):
			_ = killProcessTree(proc)
		}
	}

	select {
	case <-w.done:
	case <-time.After(s.killGrace):
		log.Printf("[supervisor] Worker '%s' did not exit in time", w.token)
	}
}

// StopAll gracefully shuts down all running FFmpeg processes.
func (s *Supervisor) StopAll() {
	s.cancel()

	s.mu.Lock()
	for _, w := range s.workers {
		s.stopWorker(w)
	}
	s.workers = make(map[string]*profileWorker)
	s.mu.Unlock()

	s.wg.Wait()
	log.Println("[supervisor] All FFmpeg workers stopped")
}

// Status returns a snapshot of every worker, sorted by token.
func (s *Supervisor) Status() []WorkerStatus {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]WorkerStatus, 0, len(s.workers))
	for _, w := range s.workers {
		w.mu.Lock()
		st := WorkerStatus{Token: w.token, Restarts: w.restarts}
		if w.proc != nil {
			st.Running = true
			st.PID = w.proc.Pid
		}
		if w.lastErr != "" && (w.proc == nil || time.Since(w.started) < stableAfter) {
			st.Failing = true
			st.LastError = w.lastErr
		}
		w.mu.Unlock()
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Token < out[j].Token })
	return out
}

// RunningTokens returns the tokens of workers that currently exist.
func (s *Supervisor) RunningTokens() []string {
	status := s.Status()
	tokens := make([]string, 0, len(status))
	for _, st := range status {
		tokens = append(tokens, st.Token)
	}
	return tokens
}

// sleepCtx waits for d and reports false when ctx was cancelled first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func exitDescription(err error) string {
	if err == nil {
		return "exit 0"
	}
	return err.Error()
}

// tailBuffer keeps the last limit bytes written to it, so a long-running
// FFmpeg cannot grow the log buffer without bound.
type tailBuffer struct {
	limit int
	data  []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	if len(b.data) > b.limit {
		b.data = append(b.data[:0], b.data[len(b.data)-b.limit:]...)
	}
	return len(p), nil
}

// lastLines returns up to n meaningful lines, skipping the replies FFmpeg
// prints for interactive filter commands.
func (b *tailBuffer) lastLines(n int) string {
	var keep []string
	for _, line := range strings.Split(string(b.data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Enter command:") || strings.HasPrefix(line, "Command reply") {
			continue
		}
		keep = append(keep, line)
	}
	if len(keep) > n {
		keep = keep[len(keep)-n:]
	}
	return strings.Join(keep, "\n")
}

func tailOf(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}
