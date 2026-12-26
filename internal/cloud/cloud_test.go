package cloud

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// fakeProvider serves "machines" from an SSH server in this process that runs
// commands with the local shell.
type fakeProvider struct {
	t           *testing.T
	root        string
	createErr   error
	deleteErr   error
	wrongKey    bool
	retries     int
	cache       func(string) (string, []string, func(), error)
	maxDuration time.Duration

	mu      sync.Mutex
	created []string
	deleted []string
	conns   []net.Conn
}

func (p *fakeProvider) Create(_ context.Context, m Machine) (Endpoint, error) {
	p.mu.Lock()
	p.created = append(p.created, m.Name)
	p.mu.Unlock()
	if p.createErr != nil {
		return Endpoint{}, p.createErr
	}
	hostKey, err := ssh.ParsePrivateKey(m.HostKey)
	require.NoError(p.t, err)
	if p.wrongKey {
		hostKey, _, err = newKey()
		require.NoError(p.t, err)
	}
	loginKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(m.LoginKey))
	require.NoError(p.t, err)
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if !bytes.Equal(key.Marshal(), loginKey.Marshal()) {
			return nil, errors.New("unknown key")
		}
		return nil, nil
	}}
	config.AddHostKey(hostKey)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(p.t, err)
	p.t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			p.conns = append(p.conns, conn)
			p.mu.Unlock()
			go serve(conn, config)
		}
	}()
	return Endpoint{Addr: listener.Addr().String(), User: "root", Root: p.root}, nil
}

func (p *fakeProvider) Delete(ctx context.Context, name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if p.deleteErr != nil {
		return p.deleteErr
	}
	p.deleted = append(p.deleted, name)
	return nil
}

func (p *fakeProvider) dropConnections() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, conn := range p.conns {
		conn.Close()
	}
}

func serve(conn net.Conn, config *ssh.ServerConfig) {
	server, chans, reqs, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	go forwards(server, reqs)
	for newChannel := range chans {
		channel, requests, err := newChannel.Accept()
		if err != nil {
			return
		}
		go func() {
			for req := range requests {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				_ = req.Reply(true, nil)
				var payload struct{ Command string }
				_ = ssh.Unmarshal(req.Payload, &payload)
				go func() {
					cmd := exec.Command("sh", "-c", payload.Command) //nolint:gosec // the fake machine runs what the client sends
					cmd.Stdin, cmd.Stdout, cmd.Stderr = channel, channel, channel.Stderr()
					_ = cmd.Run()
					status := struct{ Status uint32 }{uint32(cmd.ProcessState.ExitCode())}
					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(status))
					channel.Close()
				}()
			}
		}()
	}
}

// forwards serves "tcpip-forward": it listens here and hands each connection to the client.
func forwards(server *ssh.ServerConn, reqs <-chan *ssh.Request) {
	for req := range reqs {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if req.Type != "tcpip-forward" || err != nil {
			_ = req.Reply(false, nil)
			continue
		}
		port := uint32(l.Addr().(*net.TCPAddr).Port)
		_ = req.Reply(true, ssh.Marshal(struct{ Port uint32 }{port}))
		go func() {
			_ = server.Wait()
			l.Close()
		}()
		go func() {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				channel, requests, err := server.OpenChannel("forwarded-tcpip", ssh.Marshal(struct {
					Addr       string
					Port       uint32
					OriginAddr string
					OriginPort uint32
				}{"127.0.0.1", port, "127.0.0.1", uint32(conn.RemoteAddr().(*net.TCPAddr).Port)}))
				if err != nil {
					conn.Close()
					continue
				}
				go ssh.DiscardRequests(requests)
				go func() {
					_, _ = io.Copy(channel, conn)
					channel.Close()
				}()
				go func() {
					_, _ = io.Copy(conn, channel)
					conn.Close()
				}()
			}
		}()
	}
}

// syncBuffer takes stdout and stderr, which arrive on separate goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func runOnFake(ctx context.Context, t *testing.T, p *fakeProvider, runner string) (stdout, artifacts string, err error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake machine needs a POSIX shell")
	}
	oldDial, oldTeardown := dialRetryDelay, teardownRetryDelay
	defer func() { dialRetryDelay, teardownRetryDelay = oldDial, oldTeardown }()
	dialRetryDelay, teardownRetryDelay = 10*time.Millisecond, 10*time.Millisecond
	p.t = t
	p.root = filepath.Join(t.TempDir(), "machine's root")
	workdir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workdir, "hello.txt"), []byte("hello"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(workdir, ".gitignore"), []byte("ignored\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(workdir, "ignored"), []byte("x"), 0o600))
	runnerPath := filepath.Join(t.TempDir(), "runner")
	require.NoError(t, os.WriteFile(runnerPath, []byte("#!/bin/sh\n"+runner), 0o600))
	artifacts = t.TempDir()
	var out syncBuffer
	err = Run(ctx, Options{
		Provider:    p,
		Machine:     Machine{MaxDuration: cmp.Or(p.maxDuration, time.Minute)},
		Workdir:     workdir,
		Files:       map[string][]byte{"secrets.yml": []byte("TOKEN: s3cret\n")},
		RunnerPath:  runnerPath,
		Args:        []string{"push", "--input=it's $HOME"},
		ArtifactDir: artifacts,
		Retries:     p.retries,
		Cache:       p.cache,
		RunID:       "1",
		Stdout:      &out,
		Stderr:      &out,
	})
	return string(out.buf), artifacts, err
}

func TestRun(t *testing.T) {
	p := &fakeProvider{}
	out, artifacts, err := runOnFake(context.Background(), t, p, `
echo "args: $*"
ls repo
stat -c %a secrets.yml
cat repo/hello.txt secrets.yml
mkdir -p artifacts/1/result artifacts/2 && echo data > artifacts/1/result/a.txt && echo other > artifacts/2/b.txt`)
	require.NoError(t, err)
	assert.Contains(t, out, "args: push --input=it's $HOME")
	assert.Contains(t, out, "600\nhelloTOKEN: s3cret")
	assert.NotContains(t, out, "ignored")
	content, err := os.ReadFile(filepath.Join(artifacts, "1", "result", "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "data\n", string(content))
	assert.NoDirExists(t, filepath.Join(artifacts, "2"), "only this run's artifacts are fetched")
	assert.Len(t, p.created, 1)
	assert.Equal(t, p.created, p.deleted)
}

func TestRunDeletesMachineAfterFailure(t *testing.T) {
	t.Run("workflow fails", func(t *testing.T) {
		p := &fakeProvider{}
		_, artifacts, err := runOnFake(context.Background(), t, p, "mkdir artifacts/1; echo log > artifacts/1/log; exit 3")
		require.ErrorContains(t, err, "exit status 3")
		assert.FileExists(t, filepath.Join(artifacts, "1", "log"))
		assert.Equal(t, p.created, p.deleted)
	})
	t.Run("create fails after the machine may have started", func(t *testing.T) {
		p := &fakeProvider{createErr: errors.New("response lost")}
		_, _, err := runOnFake(context.Background(), t, p, "")
		require.ErrorContains(t, err, "response lost")
		assert.Equal(t, p.created, p.deleted)
	})
	t.Run("unexpected host key", func(t *testing.T) {
		p := &fakeProvider{wrongKey: true}
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		_, _, err := runOnFake(ctx, t, p, "")
		require.Error(t, err)
		assert.NoDirExists(t, p.root, "nothing may be uploaded to an unverified machine")
		assert.Equal(t, p.created, p.deleted)
	})
	t.Run("cancelled", func(t *testing.T) {
		p := &fakeProvider{}
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(time.Second, cancel)
		_, _, err := runOnFake(ctx, t, p, "exec sleep 20")
		require.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, p.created, p.deleted)
	})
	t.Run("machine disappears", func(t *testing.T) {
		p := &fakeProvider{}
		time.AfterFunc(time.Second, p.dropConnections)
		_, _, err := runOnFake(context.Background(), t, p, "exec sleep 20")
		require.ErrorContains(t, err, "lost the cloud machine")
		assert.Equal(t, p.created, p.deleted)
	})
}

func TestRunTunnelsTheCacheServer(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("from-this-computer"))
	}))
	defer local.Close()
	stopped := false
	p := &fakeProvider{cache: func(url string) (string, []string, func(), error) {
		return local.Listener.Addr().String(), []string{url}, func() { stopped = true }, nil
	}}
	// The runner gets the URL on the machine as its first argument.
	out, _, err := runOnFake(context.Background(), t, p, `curl -fsS "$1"`)
	require.NoError(t, err)
	assert.Contains(t, out, "from-this-computer")
	assert.True(t, stopped)
}

func TestRunLimitsWhatTheMachineSendsToTheCache(t *testing.T) {
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("from-this-computer"))
	}))
	defer local.Close()
	maxCacheBytes = 1
	defer func() { maxCacheBytes = 20 << 30 }()
	p := &fakeProvider{cache: func(url string) (string, []string, func(), error) {
		return local.Listener.Addr().String(), []string{url}, func() {}, nil
	}}
	out, _, err := runOnFake(context.Background(), t, p, `curl -fsS -m 10 "$1"`)
	require.ErrorContains(t, err, "exit status")
	assert.NotContains(t, out, "from-this-computer")
}

func TestRunRetriesAfterALostMachine(t *testing.T) {
	p := &fakeProvider{retries: 1}
	time.AfterFunc(time.Second, p.dropConnections)
	out, _, err := runOnFake(context.Background(), t, p, `[ -e second ] && { echo second-try; exit 0; }; touch second; exec sleep 20`)
	require.NoError(t, err)
	assert.Contains(t, out, "second-try")
	assert.Len(t, p.created, 2)
	assert.Equal(t, p.created, p.deleted)
}

func TestRunDoesNotRetryAtItsTimeLimit(t *testing.T) {
	minDuration = time.Second
	defer func() { minDuration = time.Minute }()
	p := &fakeProvider{retries: 2, maxDuration: 2 * time.Second}
	_, _, err := runOnFake(context.Background(), t, p, "exec sleep 20")
	require.ErrorContains(t, err, "maximum duration")
	assert.Len(t, p.created, 1, "a run that used up its time must not get another machine")
	assert.Equal(t, p.created, p.deleted)
}

func TestExtractRefusesSparseArtifacts(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	// The header claims more than is allowed; a sparse file needs no data to back that up.
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "sparse", Mode: 0o600, Size: 4096, Typeflag: tar.TypeReg}))
	_ = tw.Flush()
	require.NoError(t, gz.Close())
	old := maxArtifactBytes
	maxArtifactBytes = 1024
	defer func() { maxArtifactBytes = old }()
	dst := t.TempDir()
	_, err := extract(&buf, dst)
	require.ErrorContains(t, err, "larger than")
	assert.NoFileExists(t, filepath.Join(dst, "sparse"))
}

func TestExtractRefusesLargeArtifacts(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	require.NoError(t, writeFile(tw, "big", 0o600, 4096, bytes.NewReader(make([]byte, 4096))))
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	old := maxArtifactBytes
	maxArtifactBytes = 1024
	defer func() { maxArtifactBytes = old }()
	_, err := extract(&buf, t.TempDir())
	require.ErrorContains(t, err, "larger than")
}

func TestRunReportsFailedDelete(t *testing.T) {
	p := &fakeProvider{deleteErr: errors.New("api down")}
	_, _, err := runOnFake(context.Background(), t, p, "exit 0")
	require.ErrorContains(t, err, "MAY STILL BE BILLING")
	assert.ErrorContains(t, err, p.created[0])
}

func TestRunRejectsShortDuration(t *testing.T) {
	p := &fakeProvider{}
	require.Error(t, Run(context.Background(), Options{Provider: p}))
	for _, id := range []string{"../x", "abc", "0007", "0", "-1", "9223372036854775808"} {
		err := Run(t.Context(), Options{Provider: p, Machine: Machine{MaxDuration: time.Hour}, ArtifactDir: "a", RunID: id})
		require.ErrorContains(t, err, "GITHUB_RUN_ID")
	}
	assert.Empty(t, p.created)
}

func TestExtractStaysInsideDestination(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	require.NoError(t, writeFile(tw, "../evil", 0o600, 1, strings.NewReader("x")))
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	parent := t.TempDir()
	_, err := extract(&buf, filepath.Join(parent, "artifacts"))
	require.Error(t, err)
	assert.NoFileExists(t, filepath.Join(parent, "evil"))
}

func TestExtractCommitsOnlyCompleteArtifacts(t *testing.T) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range []string{"existing", "job/report"} {
		require.NoError(t, writeFile(tw, name, 0600, 3, strings.NewReader("new")))
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	data := buf.Bytes()
	corrupt := bytes.Clone(data)
	corrupt[len(data)-8] ^= 1
	dst := t.TempDir()
	for _, name := range []string{"existing", "keep"} {
		require.NoError(t, os.WriteFile(filepath.Join(dst, name), []byte("old"), 0600))
	}
	check := func(name, want string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dst, name))
		require.NoError(t, err)
		require.Equal(t, want, string(b))
	}
	for _, r := range []io.Reader{
		bytes.NewReader(corrupt),
		bytes.NewReader(data[:len(data)-4]),
		io.MultiReader(bytes.NewReader(data), iotest.ErrReader(errors.New("remote tar failed"))),
	} {
		n, err := extract(r, dst)
		require.Error(t, err)
		require.Zero(t, n)
		check("existing", "old")
		files, err := os.ReadDir(dst)
		require.NoError(t, err)
		require.Len(t, files, 2)
	}
	n, err := extract(bytes.NewReader(data), dst)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	check("existing", "new")
	check("job/report", "new")
	check("keep", "old")
}
