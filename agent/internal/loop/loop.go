package loop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/slim/helios/agent/internal/agentversion"
	"github.com/slim/helios/agent/internal/ansible"
	"github.com/slim/helios/agent/internal/client"
	"github.com/slim/helios/agent/internal/config"
	"github.com/slim/helios/agent/internal/gitops"
	"github.com/slim/helios/agent/internal/hostinfo"
	"github.com/slim/helios/agent/internal/inventory"
	"github.com/slim/helios/agent/internal/metadata"
)

type Agent struct {
	cfg    config.Config
	client *client.Client
	runner *ansible.Runner
	log    *slog.Logger

	instanceID string
	hostname   string
	version    string
	platform   string
	hostInfo   client.HostInfo

	mu        sync.Mutex
	states    map[int64]*appState
	repoCache bool

	// The hub controls the fleet-wide scan cadence through checkin. Keep it
	// separate from mu because nextWake holds mu while reading the interval.
	policyMu     sync.RWMutex
	scanInterval time.Duration
	scanJitter   int

	// wake interrupts the scan sleep when the fast command watcher sees a
	// queued operator action (Check now / Apply now).
	wake chan struct{}
}

func New(cfg config.Config, c *client.Client, log *slog.Logger) *Agent {
	host, _ := os.Hostname()
	hostname, platform := host, runtimePlatform()
	if cfg.Hostname != "" {
		hostname = cfg.Hostname
	}
	if cfg.Platform != "" {
		platform = cfg.Platform
	}
	var info client.HostInfo
	if !cfg.InventoryMode {
		info = hostinfo.Collect(cfg.AnsibleBin)
	}
	return &Agent{
		cfg:          cfg,
		client:       c,
		runner:       &ansible.Runner{Bin: cfg.AnsibleBin},
		log:          log,
		hostname:     hostname,
		version:      agentversion.Version,
		platform:     platform,
		hostInfo:     info,
		states:       map[int64]*appState{},
		scanInterval: cfg.PollInterval,
		scanJitter:   cfg.JitterPercent,
		wake:         make(chan struct{}, 1),
	}
}

func (a *Agent) ResolveInstanceID(ctx context.Context) error {
	if a.cfg.InstanceID != "" {
		a.instanceID = a.cfg.InstanceID
		return nil
	}
	id, err := metadata.InstanceID(ctx, nil)
	if err == nil && id != "" {
		a.instanceID = strings.TrimSpace(id)
		a.log.Info("resolved AWS instance id", "instance_id", a.instanceID)
		return nil
	}
	hash := sha256.Sum256([]byte(a.hostname + "\n" + machineID()))
	a.instanceID = "local-" + hex.EncodeToString(hash[:])[:12]
	a.log.Warn("not on EC2 / metadata unreachable, using local id", "instance_id", a.instanceID)
	return nil
}

func (a *Agent) pollInterval() time.Duration {
	a.policyMu.RLock()
	iv := a.scanInterval
	a.policyMu.RUnlock()
	if iv > 0 {
		return iv
	}
	if a.cfg.PollInterval > 0 {
		return a.cfg.PollInterval
	}
	return 30 * time.Second
}

func (a *Agent) jitterPercent() int {
	a.policyMu.RLock()
	j := a.scanJitter
	a.policyMu.RUnlock()
	return j
}

func (a *Agent) instanceIDValue() string {
	a.policyMu.RLock()
	id := a.instanceID
	a.policyMu.RUnlock()
	return id
}

// adoptInstanceID learns the canonical server-side ID from checkin. The
// locally derived helper ID is only a bootstrap value; keeping it forever makes
// every checkin log a mismatch warning.
func (a *Agent) adoptInstanceID(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	a.policyMu.Lock()
	changed := a.instanceID != id
	a.instanceID = id
	a.policyMu.Unlock()
	if changed {
		a.log.Info("using canonical server instance id", "instance_id", id)
	}
}

// applyScanPolicy adopts the hub's fleet-wide interval/jitter. Per-app
// sync_interval values still win in intervalFor, so operators can keep a
// specific application on a slower or faster cadence.
func (a *Agent) applyScanPolicy(checkin client.CheckinOK) {
	if checkin.ScanInterval <= 0 {
		return
	}
	iv := time.Duration(checkin.ScanInterval) * time.Second
	if iv < 5*time.Second {
		iv = 5 * time.Second
	}
	if iv > 24*time.Hour {
		iv = 24 * time.Hour
	}
	j := checkin.JitterPercent
	if j < 0 {
		j = 0
	}
	if j > 50 {
		j = 50
	}
	a.policyMu.Lock()
	a.scanInterval = iv
	a.scanJitter = j
	a.policyMu.Unlock()
}

// Run is the main poll loop: checkin -> drift check per app -> run commands.
// The wake-up delay is the shortest of the global poll interval and every
// application's own sync interval, so an app can be checked more (or less)
// often than the others.
func (a *Agent) Run(ctx context.Context) error {
	a.log.Info("agent starting",
		"server", a.cfg.Server, "instance_id", a.instanceIDValue(),
		"poll", a.pollInterval().String(), "autoheal", a.cfg.AutoHeal)

	go a.heartbeat(ctx)
	go a.commandWatch(ctx)
	for {
		a.pass(ctx) // errors are logged inside
		timer := time.NewTimer(a.nextWake())
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		case <-a.wake:
			timer.Stop()
		}
	}
}

// commandWatch polls a lightweight endpoint so manual Check/Apply commands are
// picked up in seconds instead of waiting for the next scheduled scan. The
// probe does not claim commands: it only wakes the main loop, which performs a
// normal checkin and claims them atomically with the application list.
func (a *Agent) commandWatch(ctx context.Context) {
	const interval = 5 * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pending, err := a.client.PendingCommands(ctx)
			if err != nil {
				a.log.Debug("command probe failed", "error", err)
				continue
			}
			if !pending {
				continue
			}
			select {
			case a.wake <- struct{}{}:
			default:
			}
		}
	}
}

// nextWake returns the delay until the next due app check or heartbeat.
func (a *Agent) nextWake() time.Duration {
	wait := a.pollInterval()
	now := time.Now()
	a.mu.Lock()
	for _, st := range a.states {
		iv := intervalFor(st.app, a.pollInterval())
		if st.lastCheck.IsZero() {
			wait = time.Second
			continue
		}
		d := iv - now.Sub(st.lastCheck)
		if d < time.Second {
			d = time.Second
		}
		if d < wait {
			wait = d
		}
	}
	a.mu.Unlock()
	if wait < time.Second {
		wait = time.Second
	}
	return jitterDuration(wait, a.jitterPercent())
}

// jitterDuration spreads a nominal interval by +/- pct percent. The result is
// never shorter than one second, so a tight poll interval stays usable.
func jitterDuration(d time.Duration, pct int) time.Duration {
	if pct <= 0 || d <= 0 {
		return d
	}
	if pct > 50 {
		pct = 50
	}
	delta := d * time.Duration(pct) / 100
	if delta <= 0 {
		return d
	}
	offset := time.Duration(rand.Int63n(int64(delta)*2+1)) - delta
	out := d + offset
	if out < time.Second {
		return time.Second
	}
	return out
}

// intervalFor is the app's check/sync frequency: its own sync_interval when
// set, otherwise the global poll interval.
func intervalFor(app client.Application, poll time.Duration) time.Duration {
	if app.SyncInterval > 0 {
		return time.Duration(app.SyncInterval) * time.Second
	}
	return poll
}

// pass is a single reconciliation: heartbeat + drift checks + command processing.
func (a *Agent) checkinPayload() client.CheckinIn {
	pollSecs := int64(a.pollInterval() / time.Second)
	if pollSecs < 1 {
		pollSecs = 1
	}
	return client.CheckinIn{
		InstanceID:   a.instanceIDValue(),
		Version:      a.version,
		Hostname:     a.hostname,
		Platform:     a.platform,
		HostInfo:     a.hostInfo,
		PollInterval: pollSecs,
	}
}

// heartbeat runs independently from the check loop. Checks can block for
// minutes (a slow playbook), so liveness must not depend on pass() returning.
func (a *Agent) heartbeat(ctx context.Context) {
	for {
		timer := time.NewTimer(jitterDuration(a.pollInterval(), a.jitterPercent()))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			if err := a.client.Heartbeat(ctx, a.checkinPayload()); err != nil {
				a.log.Debug("heartbeat failed", "error", err)
			}
		}
	}
}

func (a *Agent) pass(ctx context.Context) {
	checkin, err := a.client.Checkin(ctx, a.checkinPayload())
	if err != nil {
		if a.cfg.InventoryMode {
			a.log.Warn("runner checkin failed; skipping this pass", "error", err)
		} else {
			a.log.Error("checkin failed; skipping all apps and commands", "error", err)
		}
		return
	}

	a.repoCache = checkin.RepoCache
	a.adoptInstanceID(checkin.InstanceID)
	a.applyScanPolicy(checkin)
	starts := time.Now()
	// Register assignments and drop state for apps no longer assigned before
	// anything runs, so an old queued command cannot apply a removed app.
	for _, app := range checkin.Applications {
		a.stateFor(app)
	}
	a.pruneStates(checkin.Applications)
	// Commands are operator-initiated: run them before the periodic checks so a
	// slow or unreachable repo cannot delay a "Check now"/"Apply now" by a full
	// pass. Checks then use the commit the command just fetched.
	a.processCommands(ctx, checkin.Commands)
	a.processApps(ctx, checkin.Applications)
	a.log.Info("pass complete", "apps", len(checkin.Applications), "commands", len(checkin.Commands),
		"workers", a.maxConcurrent(), "took", time.Since(starts).Round(time.Millisecond).String())
}

const defaultMaxConcurrentApps = 4

// maxConcurrent keeps zero-valued Configs (tests, older callers) safe. The
// YAML default is 4 through config.Default()/Load().
func (a *Agent) maxConcurrent() int {
	if a.cfg.MaxConcurrentApps > 0 {
		return a.cfg.MaxConcurrentApps
	}
	return defaultMaxConcurrentApps
}

// processApps reconciles app checks in parallel. A single Ansible invocation is
// its own process, so serial execution made the real check interval N× slower
// than the configured interval. The pool is intentionally small because the
// host CPU (not the control plane) is the bottleneck.
func (a *Agent) processApps(ctx context.Context, apps []client.Application) {
	runPool(a.maxConcurrent(), apps, func(app client.Application) {
		started := time.Now().UTC()
		if err := a.processApp(ctx, app); err != nil {
			a.log.Error("app processing failed", "app", app.Name, "error", err)
			// Surface the failure to the control plane. Without this report the
			// last successful check stays "ok" forever and a broken repo, pin
			// or playbook path looks healthy while it silently stops syncing.
			a.report(ctx, app, "check", ansible.Result{Status: ansible.StatusFailed, Err: err.Error()},
				"", "", "poll", started, err)
		}
	})
}

// processCommands runs independent app queues concurrently while preserving
// the order of commands for the same app (e.g. apply then check). This avoids
// a long apply on one host blocking every other app on the same instance.
func (a *Agent) processCommands(ctx context.Context, cmds []client.Command) {
	order, groups := groupCommands(cmds)
	runPool(a.maxConcurrent(), order, func(appID int64) {
		for _, cmd := range groups[appID] {
			if err := a.processCommand(ctx, cmd); err != nil {
				a.log.Error("command failed", "cmd_id", cmd.ID, "action", cmd.Action, "error", err)
				_ = a.client.ReportCommandResult(ctx, cmd.ID, client.CommandResult{Status: "failed", Result: err.Error()})
			}
		}
	})
}

// groupCommands preserves the queue order of apps and the command order within
// each app. Commands for the same app must never run concurrently.
func groupCommands(cmds []client.Command) ([]int64, map[int64][]client.Command) {
	order := make([]int64, 0, len(cmds))
	groups := make(map[int64][]client.Command, len(cmds))
	for _, cmd := range cmds {
		if _, ok := groups[cmd.AppID]; !ok {
			order = append(order, cmd.AppID)
		}
		groups[cmd.AppID] = append(groups[cmd.AppID], cmd)
	}
	return order, groups
}

// runPool executes fn for every item with at most limit goroutines. It is a
// package-level helper so the concurrency/ordering semantics are unit-testable
// without a real Ansible runner.
func runPool[T any](limit int, items []T, fn func(T)) {
	if limit < 1 {
		limit = 1
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for _, item := range items {
		item := item
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			// A panic in one app/command must never take the whole agent down:
			// systemd would restart it into the same crash. Recover, log, and
			// let the other items and the next pass continue.
			defer func() {
				if r := recover(); r != nil {
					slog.Error("recovered panic in agent worker", "panic", r)
				}
			}()
			fn(item)
		}()
	}
	wg.Wait()
}

// processApp syncs the repo and runs a drift check when needed.
// The git sync itself is a network hit against the repo server, so it only
// happens once per app sync interval (or on the first pass).
func (a *Agent) processApp(ctx context.Context, app client.Application) error {
	st := a.stateFor(app)

	a.mu.Lock()
	lastCheck := st.lastCheck
	a.mu.Unlock()

	if !lastCheck.IsZero() && time.Since(lastCheck) < intervalFor(app, a.pollInterval()) {
		return nil
	}
	// Record the attempt up front so a failing repo/playbook is retried at the
	// app's interval instead of immediately on the next wake-up.
	a.mu.Lock()
	st.lastCheck = time.Now()
	a.mu.Unlock()

	before, after, msg, err := a.syncRepo(ctx, app, st)
	if err != nil {
		return err
	}
	repo := &gitops.Repo{Dir: st.RepoDir(), URL: app.RepoURL, Target: app.Branch}
	playbook, err := repo.PlaybookPath(app.Path)
	if err != nil {
		return err
	}

	trigger := "poll"
	if after != "" && before != "" && before != after {
		trigger = "repo"
	}
	return a.runCheck(ctx, app, st, playbook, after, msg, trigger)
}

// syncRepo downloads the resolved revision from the hub cache when available
// and falls back to a direct git sync on any cache miss or error.
func (a *Agent) syncRepo(ctx context.Context, app client.Application, st *appState) (before, after, subject string, err error) {
	dir := st.RepoDir()
	meta := a.readMeta(app.ID)
	if _, statErr := os.Stat(dir); statErr != nil {
		// The working tree was removed but the metadata survived. Request a
		// full snapshot instead of trusting the stale commit marker.
		meta.Commit = ""
	}
	if meta.Commit == "" {
		if head, herr := gitops.Head(ctx, dir); herr == nil && head != "" {
			meta.Commit = head
			meta.Subject, _ = (&gitops.Repo{Dir: dir}).Subject(ctx, head)
		}
	}

	if a.repoCache {
		snap, serr := a.client.Snapshot(ctx, app.ID, meta.Commit)
		if serr == nil {
			if snap.NotModified {
				subject = meta.Subject
				if subject == "" {
					subject = short(meta.Commit)
				}
				return meta.Commit, meta.Commit, subject, nil
			}
			xerr := gitops.ExtractSnapshot(snap.Body, dir, snap.Commit)
			_ = snap.Body.Close()
			if xerr == nil {
				a.writeMeta(app.ID, repoMeta{Commit: snap.Commit, Subject: snap.Subject})
				return meta.Commit, snap.Commit, snap.Subject, nil
			}
			a.log.Warn("snapshot extraction failed; falling back to git",
				"app", app.Name, "commit", short(snap.Commit), "error", xerr)
		} else if !errors.Is(serr, client.ErrSnapshotUnsupported) {
			a.log.Warn("repo snapshot unavailable; falling back to git", "app", app.Name, "error", serr)
		}
	}

	before, after, err = gitops.OpenSync(ctx, dir, app.RepoURL, app.Branch, credsFor(app))
	if err != nil {
		return before, "", "", err
	}
	subject, _ = (&gitops.Repo{Dir: dir}).Subject(ctx, after)
	a.writeMeta(app.ID, repoMeta{Commit: after, Subject: subject})
	return before, after, subject, nil
}

func (a *Agent) runCheck(ctx context.Context, app client.Application, st *appState, playbook, commit, commitMsg, trigger string) error {
	started := time.Now().UTC()
	repo := &gitops.Repo{Dir: st.RepoDir()}
	target, terr := a.targetFor(app, repo)
	if terr != nil {
		res := ansible.Result{Status: ansible.StatusFailed, Err: terr.Error()}
		a.report(ctx, app, "check", res, commit, commitMsg, trigger, started, terr)
		return terr
	}
	if target != nil && target.Cleanup != nil {
		defer target.Cleanup()
	}
	res, err := a.runner.Check(ctx, repo, playbook, app.Vars, target)
	ansible.FilterIgnored(&res, app.IgnorePaths)

	a.mu.Lock()
	st.lastCheck = time.Now()
	a.mu.Unlock()

	a.report(ctx, app, "check", res, commit, commitMsg, trigger, started, err)

	// Autoheal: drift present and enabled → apply (once per pass).
	// Safety: never apply when the control plane is unreachable — a partition
	// must not trigger changes from stale assignments.
	// Cooldown: never autoheal more than once per 2×poll interval, so a
	// playbook that does not converge cannot pin the box in a apply/reload
	// loop (each cycle would also hammer the git server).
	if err == nil && trigger != "after_apply" && res.Status == ansible.StatusDrift && app.AutoHeal {
		if herr := a.client.Health(ctx); herr != nil {
			a.log.Warn("not autohealing: control plane unreachable", "app", app.Name, "error", herr)
			return err
		}
		if a.autoHealSlot(st) {
			a.log.Info("autohealing drift", "app", app.Name)
			astarted := time.Now().UTC()
			ares, aerr := a.runner.Apply(ctx, repo, playbook, app.Vars, target)
			a.report(ctx, app, "apply", ares, commit, commitMsg, "autoheal", astarted, aerr)
			if aerr == nil {
				// Recheck right after to confirm convergence (no nested autoheal).
				_ = a.runCheck(ctx, app, st, playbook, commit, commitMsg, "after_apply")
			}
		}
	}
	return err
}

// targetFor builds the SSH/inventory target for the runner push path. The
// installed agent returns nil, keeping local execution.
func (a *Agent) targetFor(app client.Application, repo *gitops.Repo) (*ansible.Target, error) {
	if !a.cfg.InventoryMode {
		return nil, nil
	}
	if strings.TrimSpace(app.InventorySource) == "hub" {
		return a.hubTarget(app)
	}
	inv := strings.TrimSpace(app.InventoryPath)
	if inv == "" {
		return nil, fmt.Errorf("application %q has no inventory_path", app.Name)
	}
	if !filepath.IsAbs(inv) {
		inv = filepath.Join(repo.Dir, inv)
	}
	info, err := os.Stat(inv)
	if err != nil {
		return nil, fmt.Errorf("inventory_path: %w", err)
	}
	if info.Mode().IsRegular() && info.Mode().Perm()&0o111 == 0 && hasShebang(inv) {
		return nil, fmt.Errorf("inventory_path %q is a dynamic inventory script but is not executable; commit it with mode 0755", app.InventoryPath)
	}
	return &ansible.Target{
		Inventory:  inv,
		Limit:      a.cfg.InventoryHost,
		User:       a.cfg.SSHUser,
		KeyFile:    a.cfg.SSHKey,
		CommonArgs: a.cfg.SSHCommonArgs,
	}, nil
}

// hasShebang reports whether path starts with "#!", marking an executable
// dynamic inventory script rather than a static inventory file.
func hasShebang(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, 2)
	n, _ := f.Read(buf)
	return n == 2 && buf[0] == '#' && buf[1] == '!'
}

// hubTarget writes the hub-managed inventory to a private temporary file and
// returns a target that removes it once the run finishes.
func (a *Agent) hubTarget(app client.Application) (*ansible.Target, error) {
	inv, err := inventory.Parse(app.InventoryData)
	if err != nil {
		return nil, fmt.Errorf("application %q has an invalid hub inventory: %w", app.Name, err)
	}
	if len(inv.Groups) == 0 {
		return nil, fmt.Errorf("application %q has an empty hub inventory", app.Name)
	}
	dir := a.cfg.StateDir
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create inventory dir: %w", err)
	}
	file, err := os.CreateTemp(dir, "inventory-*.ini")
	if err != nil {
		return nil, fmt.Errorf("create inventory file: %w", err)
	}
	name := file.Name()
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		_ = os.Remove(name)
		return nil, fmt.Errorf("chmod inventory file: %w", err)
	}
	if _, err := file.WriteString(inventory.RenderINI(inv)); err != nil {
		_ = file.Close()
		_ = os.Remove(name)
		return nil, fmt.Errorf("write inventory file: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return nil, fmt.Errorf("close inventory file: %w", err)
	}
	return &ansible.Target{
		Inventory:  name,
		Limit:      a.cfg.InventoryHost,
		User:       a.cfg.SSHUser,
		KeyFile:    a.cfg.SSHKey,
		CommonArgs: a.cfg.SSHCommonArgs,
		Cleanup:    func() { _ = os.Remove(name) },
	}, nil
}

// autoHealSlot atomically claims the cooldown slot for an app. It reports true
// the first time and then only once 2×PollInterval has elapsed.
func (a *Agent) autoHealSlot(st *appState) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !st.lastAutoHeal.IsZero() && time.Since(st.lastAutoHeal) < a.cfg.PollInterval*2 {
		return false
	}
	st.lastAutoHeal = time.Now()
	return true
}

func (a *Agent) processCommand(ctx context.Context, cmd client.Command) error {
	st := a.stateByAppID(cmd.AppID)
	if st == nil {
		return fmt.Errorf("no assigned application for app_id %d", cmd.AppID)
	}
	app := st.app
	started := time.Now().UTC()
	repo := &gitops.Repo{Dir: st.RepoDir()}
	_, after, msg, err := a.syncRepo(ctx, app, st)
	if err != nil {
		a.report(ctx, app, cmd.Action, ansible.Result{Status: ansible.StatusFailed, Err: err.Error()},
			"", "", "command", started, err)
		return err
	}
	playbook, err := repo.PlaybookPath(app.Path)
	if err != nil {
		a.report(ctx, app, cmd.Action, ansible.Result{Status: ansible.StatusFailed, Err: err.Error()},
			after, msg, "command", started, err)
		return err
	}

	var res ansible.Result
	target, terr := a.targetFor(app, repo)
	if terr != nil {
		a.report(ctx, app, cmd.Action, ansible.Result{Status: ansible.StatusFailed, Err: terr.Error()},
			after, msg, "command", started, terr)
		return terr
	}
	if target != nil && target.Cleanup != nil {
		defer target.Cleanup()
	}
	if cmd.Action == "apply" {
		// Safety: refuse to deploy if the control plane went away after the
		// command was claimed.
		if err := a.client.Health(ctx); err != nil {
			a.report(ctx, app, cmd.Action, ansible.Result{Status: ansible.StatusFailed, Err: err.Error()},
				after, msg, "command", started, err)
			return fmt.Errorf("control plane unreachable, refusing to apply: %w", err)
		}
		res, err = a.runner.Apply(ctx, repo, playbook, app.Vars, target)
	} else {
		res, err = a.runner.Check(ctx, repo, playbook, app.Vars, target)
	}
	ansible.FilterIgnored(&res, app.IgnorePaths)
	a.report(ctx, app, cmd.Action, res, after, msg, "command", started, err)

	status := "done"
	if err != nil || res.Status == ansible.StatusFailed {
		status = "failed"
	}
	detail := "ok"
	if res.OutputTail != "" {
		detail = res.OutputTail
	}
	return a.client.ReportCommandResult(ctx, cmd.ID, client.CommandResult{
		Status: status,
		Result: detail,
		Commit: after,
	})
}

// report sends a run result to the server and logs a short summary.
func (a *Agent) report(ctx context.Context, app client.Application, mode string, res ansible.Result, commit, commitMsg, trigger string, startedAt time.Time, runErr error) {
	if runErr != nil {
		res.Status = ansible.StatusFailed
		if res.Err == "" {
			res.Err = runErr.Error()
		}
		// A sync/playbook failure has no Ansible stdout; make sure the operator
		// still sees the reason instead of an empty "failed" run.
		if res.OutputTail == "" {
			res.OutputTail = res.Err
		}
	}
	var changed []client.ChangedTask
	for _, t := range res.ChangedTasks {
		changed = append(changed, client.ChangedTask{Task: t.TaskName, Host: t.Host})
	}
	var resources []client.Resource
	for _, rr := range res.Resources {
		resources = append(resources, client.Resource{Module: rr.Module, Target: rr.Target})
	}
	report := client.StatusReport{
		AppID:        app.ID,
		Mode:         mode,
		Status:       res.Status,
		Trigger:      trigger,
		CommitAfter:  commit,
		CommitMsg:    commitMsg,
		Summary:      res.Summary,
		ChangedTasks: changed,
		OutputTail:   res.OutputTail,
		Output:       res.Raw,
		OutputText:   res.OutputText,
		OutputDiff:   res.OutputDiff,
		Resources:    resources,
		StartedAt:    startedAt,
		FinishedAt:   time.Now().UTC(),
	}
	if err := a.client.ReportStatus(ctx, report); err != nil {
		a.log.Error("failed to report status", "app", app.Name, "mode", mode, "error", err)
		return
	}
	a.log.Info("reported run",
		"app", app.Name, "mode", mode, "status", res.Status,
		"summary", res.Summary, "commit", short(commit), "trigger", trigger)
}

func short(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}

// --- per-app local bookkeeping ---

type appState struct {
	app          client.Application
	root         string
	lastCheck    time.Time
	lastAutoHeal time.Time
}

func (s *appState) RepoDir() string {
	return repoRootDir(s.app, s.root)
}

func (a *Agent) stateFor(app client.Application) *appState {
	a.mu.Lock()
	defer a.mu.Unlock()
	if st, ok := a.states[app.ID]; ok {
		st.app = app
		return st
	}
	st := &appState{app: app, root: a.cfg.StateDir}
	a.states[app.ID] = st
	return st
}

func (a *Agent) stateByAppID(id int64) *appState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.states[id]
}

// pruneStates forgets applications that are no longer assigned. Without this,
// the state map and the per-app working trees grow forever as applications are
// deleted or moved to other instances.
func (a *Agent) pruneStates(assigned []client.Application) {
	keep := make(map[int64]struct{}, len(assigned))
	for _, app := range assigned {
		keep[app.ID] = struct{}{}
	}
	a.mu.Lock()
	var removed []*appState
	for id, st := range a.states {
		if _, ok := keep[id]; !ok {
			removed = append(removed, st)
			delete(a.states, id)
		}
	}
	a.mu.Unlock()
	for _, st := range removed {
		if err := os.RemoveAll(st.RepoDir()); err != nil {
			a.log.Warn("failed to remove unassigned app working tree", "app", st.app.Name, "error", err)
		}
		if err := os.Remove(a.metaPath(st.app.ID)); err != nil && !os.IsNotExist(err) {
			a.log.Warn("failed to remove unassigned app metadata", "app", st.app.Name, "error", err)
		}
		a.log.Info("removed local state for unassigned app", "app", st.app.Name)
	}
}

func repoRootDir(app client.Application, root string) string {
	safe := strings.NewReplacer("/", "_", ":", "_", "@", "_", ".", "_").Replace(app.RepoURL)
	return filepath.Join(root, safe+"-"+fmt.Sprint(app.ID))
}

// credsFor maps the server-resolved repo connection onto the git creds the
// gitops layer uses. A nil/empty connection means anonymous access.
func credsFor(app client.Application) gitops.Creds {
	if app.Connection == nil {
		return gitops.Creds{}
	}
	return gitops.Creds{
		Username:           app.Connection.Username,
		Password:           app.Connection.Password,
		SSHKey:             app.Connection.SSHKey,
		InsecureSkipVerify: app.Connection.InsecureSkipVerify,
	}
}

type repoMeta struct {
	Commit  string `json:"commit"`
	Subject string `json:"subject"`
}

func (a *Agent) metaPath(appID int64) string {
	return filepath.Join(a.cfg.StateDir, "meta", fmt.Sprintf("%d.json", appID))
}

func (a *Agent) readMeta(appID int64) repoMeta {
	var m repoMeta
	b, err := os.ReadFile(a.metaPath(appID))
	if err != nil {
		return m
	}
	_ = json.Unmarshal(b, &m)
	return m
}

func (a *Agent) writeMeta(appID int64, m repoMeta) {
	path := a.metaPath(appID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".meta-*")
	if err != nil {
		return
	}
	name := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return
	}
	_ = os.Rename(name, path)
}

func machineID() string {
	if b, err := os.ReadFile("/etc/machine-id"); err == nil {
		return strings.TrimSpace(string(b))
	}
	return os.Getenv("HOSTNAME") + os.Getenv("COMPUTERNAME")
}

func runtimePlatform() string {
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "PRETTY_NAME=") {
				return strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"`)
			}
		}
	}
	return "linux"
}
