// Restores opted-in runs whose detached supervisors have disappeared.
package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/bettertomorrow-dev/rundevrun/internal/procid"
	"github.com/bettertomorrow-dev/rundevrun/internal/state"
)

func RunRecoveryAgent(root string) error {
	ctx, cancel := signalContext()
	defer cancel()
	r := New(&state.Store{Root: root}, "")
	lock, err := r.Store.LockInstances("supervisor-recovery-agent")
	if err != nil {
		return err
	}
	defer lock.Close()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := r.recoverSupervisors(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "rundevrun recovery:", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func (r *Runner) recoverSupervisors(ctx context.Context) error {
	reg, err := r.Store.Read()
	if err != nil {
		return err
	}
	for projectID := range reg.Projects {
		project, err := reg.Project(projectID)
		if err != nil {
			continue
		}
		for _, instance := range project.Instances {
			if ctx.Err() != nil {
				return nil
			}
			if wantsSupervisor(instance) {
				if err := r.recoverSupervisor(ctx, projectID, instance); err != nil && !errors.Is(err, state.ErrBusy) {
					fmt.Fprintf(os.Stderr, "rundevrun recovery %s: %v\n", instance.ID, err)
				}
			}
		}
	}
	return nil
}

func wantsSupervisor(i state.Instance) bool {
	return i.RecoverSupervisor && i.Intent != nil && i.Intent.Phase == "started" && i.Intent.RunID == i.RunID && i.State != "stopped" && i.State != "failed"
}

func (r *Runner) recoverSupervisor(ctx context.Context, projectID string, snapshot state.Instance) error {
	record, err := r.Store.ReadRun(snapshot.RunID)
	if err != nil {
		return err
	}
	if record.State == "failed" {
		return nil
	}
	if live, err := procid.Check(record.Supervisor); err != nil || live {
		return err
	}
	instanceLock, err := r.Store.LockInstances(snapshot.ID)
	if err != nil {
		return err
	}
	defer instanceLock.Close()
	reg, err := r.Store.Read()
	if err != nil {
		return err
	}
	project, err := reg.Project(projectID)
	if err != nil {
		return err
	}
	instance := project.Instances[snapshot.ID]
	if instance.RunID != snapshot.RunID || !wantsSupervisor(instance) {
		return nil
	}
	m, err := r.Store.ReadManifest(instance.RunID)
	if err != nil {
		return err
	}
	if !m.Launch.RecoverSupervisor || m.InstanceID != instance.ID || m.RunID != instance.RunID || instance.Intent.OperationID != m.OperationID {
		return nil
	}
	if m.Launch.Port != 0 && instance.Reservations[m.RunID] != m.Launch.Port {
		return errors.New("lost supervisor's port is no longer reserved")
	}
	gate, err := r.Store.LockSpawnGates(m.RunID)
	if err != nil {
		return err
	}
	defer gate.Close()
	record, err = r.Store.ReadRun(m.RunID)
	if err != nil {
		return err
	}
	if record.Claim != "accepted" || record.State == "failed" || record.Recovery == nil {
		return nil
	}
	if live, err := procid.Check(record.Supervisor); err != nil || live {
		return err
	}
	if current, err := procid.InCurrentBoot(record.Supervisor.BootID); err != nil || !current {
		return err
	}
	if err := validateDetachedRun(record); err != nil {
		return err
	}
	if phase := record.Recovery.Phase; phase != "" && phase != state.RecoveryWaiting && phase != state.RecoveryAuthorized {
		return errors.New("invalid supervisor recovery phase")
	}
	policy := m.Launch.Restart
	if !validRestartPolicy(policy) {
		return errors.New("invalid supervisor recovery policy")
	}
	now := time.Now().UTC()
	terminal := func(reason string, release bool) error {
		record.State, record.ErrorMessage = "failed", reason
		record.Recovery.Phase = ""
		if record.LastExit != nil {
			record.LastExit.Reason += "; " + reason
		}
		if err := r.writeRecovery(m.RunID, record); err != nil {
			return err
		}
		if release {
			return releaseRunPort(r.Store, projectID, instance.ID, m.RunID)
		}
		return nil
	}
	if record.Recovery.Phase == "" {
		if !record.Recovery.ReadySince.IsZero() && now.Sub(record.Recovery.ReadySince) >= policy.StableAfter {
			record.Recovery.Attempts = 0
		}
		record.LastExit = &state.Exit{Reason: state.SupervisorLostReason, Time: now}
		if m.Launch.Launcher != nil {
			if live, err := procid.Check(*m.Launch.Launcher); err == nil {
				record.LastExit.LauncherAlive = &live
			}
		}
		record.State = "restarting"
		record.Recovery.Phase = state.RecoveryWaiting
		if err := r.writeRecovery(m.RunID, record); err != nil {
			return err
		}
		if log, err := openLog(filepath.Join(r.Store.Root, "runs", m.RunID, "application.log")); err == nil {
			fmt.Fprintf(log, "[rundevrun] %s %s\n", now.Format(time.RFC3339), record.LastExit)
			log.Close()
		}
	}
	giveUp := policy.Mode == "never" || record.Recovery.Attempts >= policy.MaxAttempts
	if !giveUp && (record.LastExit == nil || now.Sub(record.LastExit.Time) < recoveryDelay(*policy, record.Recovery.Attempts)) {
		return nil
	}
	timeout, err := time.ParseDuration(m.Launch.StopTimeout)
	if err != nil {
		return terminal("invalid stop timeout for supervisor recovery", false)
	}
	if err := terminateRunMembers(record, timeout); err != nil {
		return errors.Join(err, terminal("lost supervisor's session could not be cleaned up", false))
	}
	if giveUp {
		if policy.Mode == "never" {
			return terminal("supervisor recovery is disabled by restart policy", true)
		}
		return terminal("supervisor recovery retry limit reached", true)
	}
	if err := checkPortAvailable(m.Launch.Port); err != nil {
		return errors.Join(err, terminal("port unavailable for supervisor recovery", true))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	record.Recovery.Phase = state.RecoveryAuthorized
	if err := r.writeRecovery(m.RunID, record); err != nil {
		return err
	}
	if err := gate.Close(); err != nil {
		return err
	}
	if err := r.startSupervisor(m.RunID, "__rdr_supervisor_recover"); err != nil {
		gate, lockErr := r.Store.LockSpawnGates(m.RunID)
		if lockErr != nil {
			return errors.Join(err, lockErr)
		}
		defer gate.Close()
		latest, readErr := r.Store.ReadRun(m.RunID)
		if readErr != nil || latest.Supervisor != record.Supervisor || latest.Recovery == nil || latest.Recovery.Phase != state.RecoveryAuthorized {
			return errors.Join(err, readErr)
		}
		return errors.Join(err, terminal("replacement supervisor could not start", true))
	}
	return nil
}

func (r *Runner) writeRecovery(runID string, record state.RunRecord) error {
	lock, err := r.Store.LockRunWriter(runID)
	if err != nil {
		return err
	}
	defer lock.Close()
	return r.Store.WriteRun(runID, record)
}

func recoveryDelay(policy state.RestartPolicy, attempts int) time.Duration {
	delay := policy.Delay
	for ; attempts > 0 && delay < policy.MaxDelay; attempts-- {
		delay += min(delay, policy.MaxDelay-delay)
	}
	return delay
}
