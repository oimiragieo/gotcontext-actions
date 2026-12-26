// Package cloud runs a workflow on a short-lived cloud machine and deletes the
// machine afterwards, whatever the outcome.
package cloud

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
)

const (
	// Label marks every machine this tool creates.
	Label = "gotcontext-actions"

	GCP    = "gcp"
	RunPod = "runpod"

	readyTimeout    = 10 * time.Minute
	teardownTimeout = 5 * time.Minute
)

var (
	errStillBilling    = errors.New("A CLOUD MACHINE MAY STILL BE BILLING")
	minDuration        = time.Minute
	teardownRetryDelay = 5 * time.Second
	legacyMachineName  = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
)

// Machine describes the machine to create.
type Machine struct {
	Name        string
	Type        string        // provider machine type, empty for the provider default
	Zones       []string      // tried in order, empty for the provider default
	DiskGB      int           // 0 for the provider default
	MaxDuration time.Duration // the provider deletes the machine after this, even if this process is gone
	HostKey     []byte        // PEM private key the machine's SSH server must use
	LoginKey    string        // authorized_keys line allowed to log in
	Windows     bool          // a Windows machine, which only runs Options.Script, as PowerShell
}

// Endpoint is how to reach a created machine.
type Endpoint struct {
	Addr string // host:port
	User string // commands run through sudo unless this is root
	Root string // directory for the run, on a filesystem that allows executables
	// Bridge is an address of the machine that its containers can reach and
	// other machines cannot, where sshd accepts a forwarded port. Empty for none.
	Bridge  string
	Windows bool // commands are PowerShell
}

// Provider creates and deletes machines.
type Provider interface {
	Create(ctx context.Context, m Machine) (Endpoint, error)
	// Delete removes the named machine. It succeeds if the machine does not
	// exist, and it must work after a Create that failed half way.
	Delete(ctx context.Context, name string) error
}

// Options describes one run.
type Options struct {
	Provider    Provider
	Machine     Machine                 // Name and keys are filled in by Run
	Workdir     string                  // uploaded to repo/
	NoGitIgnore bool                    // also upload ignored files
	Files       map[string][]byte       // uploaded next to repo/, readable by root only
	RunnerPath  string                  // linux/amd64 runner to upload, empty to install Version
	Version     string                  // release to install when RunnerPath is empty
	Args        []string                // runner arguments; the working directory is the parent of repo/
	Script      string                  // shell script to run instead; then only Files are uploaded
	ArtifactDir string                  // where to put the run's artifacts from the machine, empty to skip
	RunID       string                  // GITHUB_RUN_ID, the directory the artifact server stores this run in
	Retries     int                     // new machines to try after one was lost; the workflow starts from the beginning
	Started     func(name string) error // called with the machine's name before it is created
	// Cache starts a cache server on this computer, which the machine reaches
	// at url. It returns the server's address, the runner arguments that point
	// to it, and how to stop it.
	Cache     func(url string) (addr string, args []string, stop func(), err error)
	cacheLeft *atomic.Int64 // bytes the machines of this run may still send to the cache
	Stdout    io.Writer
	Stderr    io.Writer
}

// ErrMachineLost reports that the machine stopped answering during the run.
var ErrMachineLost = errors.New("lost the cloud machine, a spot machine may have been reclaimed")

// Run creates a machine, runs the workflow on it and deletes it. A run whose
// machine was lost starts again on a new machine, up to o.Retries times.
func Run(ctx context.Context, o Options) error {
	o.cacheLeft = new(atomic.Int64)
	o.cacheLeft.Store(maxCacheBytes)
	for attempt := 0; ; attempt++ {
		err := runOnce(ctx, o)
		if !errors.Is(err, ErrMachineLost) || errors.Is(err, errStillBilling) || attempt >= o.Retries || ctx.Err() != nil {
			return err
		}
		common.Logger(ctx).Warnf("%v. Starting again on a new machine, retry %d of %d", err, attempt+1, o.Retries)
	}
}

func validateRunOptions(o Options) error {
	if o.Machine.MaxDuration < minDuration {
		return fmt.Errorf("the maximum cloud duration must be at least %s, got %s", minDuration, o.Machine.MaxDuration)
	}
	if o.Machine.Windows && o.Script == "" {
		return errors.New("a Windows cloud machine only runs the jobs of --cloud-github")
	}
	if o.ArtifactDir != "" {
		if _, err := common.ParseRunID(o.RunID); err != nil {
			return err
		}
	}
	return nil
}

func runOnce(ctx context.Context, o Options) (err error) {
	if err := validateRunOptions(o); err != nil {
		return err
	}
	logger := common.Logger(ctx)

	hostKey, hostPEM, err := newKey()
	if err != nil {
		return err
	}
	loginKey, _, err := newKey()
	if err != nil {
		return err
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	m := o.Machine
	m.Name = "gca-" + hex.EncodeToString(suffix)
	m.HostKey = hostPEM
	m.LoginKey = string(ssh.MarshalAuthorizedKey(loginKey.PublicKey()))

	if o.Started != nil {
		if err := o.Started(m.Name); err != nil {
			return err
		}
	}

	deadline := time.Now().Add(m.MaxDuration)
	runCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	// Registered before Create, because a create that reports an error may
	// still have started a machine that bills.
	defer func() {
		err = errors.Join(err, teardown(ctx, o.Provider, m.Name, deadline))
	}()

	start := time.Now()
	logger.Infof("\u2601  Creating cloud machine %s (deleted after the run, and by the provider after %s at the latest)", m.Name, m.MaxDuration)
	client, ep, err := connect(runCtx, o.Provider, m, loginKey, hostKey.PublicKey())
	if err != nil {
		return explain(ctx, runCtx, err)
	}
	defer client.Close()
	logger.Infof("\u2601  Machine ready after %s, uploading", time.Since(start).Round(time.Second))

	root := ep.Root
	r := &remote{client: client, root: root, sudo: ep.User != "root", bridge: ep.Bridge, stdout: o.Stdout, stderr: o.Stderr}
	var runErr error
	if ep.Windows {
		runErr = r.powershell(runCtx, o)
	} else {
		if err := r.upload(runCtx, o); err != nil {
			return explain(ctx, runCtx, fmt.Errorf("upload to cloud machine: %w", err))
		}
		runErr = r.start(runCtx, o)
	}
	var exit *ssh.ExitError
	if runErr != nil && !errors.As(runErr, &exit) {
		if runCtx.Err() != nil {
			// Cancelled or out of time. Not a lost machine, so it is not tried again.
			return explain(ctx, runCtx, runErr)
		}
		return fmt.Errorf("%w: %w", ErrMachineLost, runErr)
	}
	if exit != nil {
		runErr = fmt.Errorf("the workflow failed on the cloud machine (exit status %d)", exit.ExitStatus())
	}
	if o.ArtifactDir != "" {
		n, err := r.fetchArtifacts(runCtx, o.RunID, filepath.Join(o.ArtifactDir, o.RunID))
		if err != nil {
			return errors.Join(runErr, fmt.Errorf("fetch artifacts: %w", err))
		}
		if n > 0 {
			logger.Infof("\u2601  Saved %d artifact file(s) to %s", n, o.ArtifactDir)
		}
	}
	return runErr
}

func connect(ctx context.Context, p Provider, m Machine, login ssh.Signer, host ssh.PublicKey) (*ssh.Client, Endpoint, error) {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	ep, err := p.Create(ctx, m)
	if err != nil {
		return nil, ep, fmt.Errorf("create cloud machine: %w", err)
	}
	client, err := dial(ctx, ep, login, host)
	if err != nil {
		return nil, ep, fmt.Errorf("connect to cloud machine %s: %w", ep.Addr, err)
	}
	return client, ep, nil
}

// explain replaces the secondary errors a closed connection causes with the
// reason it was closed.
func explain(ctx, runCtx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("cloud run cancelled: %w", ctx.Err())
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("cloud run reached its maximum duration: %w", err)
	}
	return err
}

// teardown ignores cancellation of ctx: a cancelled run must still stop billing.
func teardown(ctx context.Context, p Provider, name string, deadline time.Time) error {
	logger := common.Logger(ctx)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teardownTimeout)
	defer cancel()

	logger.Infof("\u2601  Deleting cloud machine %s", name)
	var err error
	for range 3 {
		if err = p.Delete(ctx, name); err == nil {
			logger.Infof("\u2601  Cloud machine %s is gone", name)
			return nil
		}
		logger.Warnf("Could not delete cloud machine %s, retrying: %v", name, err)
		if sleep(ctx, teardownRetryDelay) != nil {
			break
		}
	}
	return fmt.Errorf("%w: %s. The provider is set to remove it around %s. Check it and delete it by hand: %w",
		errStillBilling, name, deadline.Format(time.RFC1123), err)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
