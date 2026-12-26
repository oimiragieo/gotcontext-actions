package cloud

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-git/go-billy/v5/helper/polyfill"
	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/plumbing/format/gitignore"
	"golang.org/x/crypto/ssh"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/oimiragieo/gotcontext-actions/internal/filecollector"
)

const (
	runnerName  = "gotcontext-actions"
	releaseRepo = "oimiragieo/gotcontext-actions"

	handshakeTimeout = 15 * time.Second
)

var (
	dialRetryDelay    = 2 * time.Second
	keepaliveInterval = 15 * time.Second
)

// newKey makes a P-384 key, the strongest type OpenSSH servers accept until they
// support ML-DSA. The default key exchange already prefers an ML-KEM hybrid.
func newKey() (ssh.Signer, []byte, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		return nil, nil, err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	return signer, pem.EncodeToMemory(block), err
}

// dial retries until the machine answers with the expected host key. A
// different key is not fatal at first: a machine can serve its own key for a
// moment before the startup script installs ours. Nothing is sent to it then.
func dial(ctx context.Context, ep Endpoint, login ssh.Signer, host ssh.PublicKey) (*ssh.Client, error) {
	config := &ssh.ClientConfig{
		User:              ep.User,
		Auth:              []ssh.AuthMethod{ssh.PublicKeys(login)},
		HostKeyCallback:   ssh.FixedHostKey(host),
		HostKeyAlgorithms: []string{ssh.KeyAlgoECDSA384},
	}
	for {
		client, err := dialOnce(ctx, ep.Addr, config)
		if err == nil {
			go keepalive(client)
			return client, nil
		}
		if sleep(ctx, dialRetryDelay) != nil {
			return nil, errors.Join(ctx.Err(), err)
		}
	}
}

func dialOnce(ctx context.Context, addr string, config *ssh.ClientConfig) (*ssh.Client, error) {
	dialer := net.Dialer{Timeout: handshakeTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(handshakeTimeout))
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, config)
	if err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), nil
}

// keepalive closes the connection when the machine stops answering. A
// reclaimed spot machine disappears without closing its connections.
func keepalive(client *ssh.Client) {
	for {
		reply := make(chan error, 1)
		go func() {
			_, _, err := client.SendRequest("keepalive@openssh.com", true, nil)
			reply <- err
		}()
		select {
		case err := <-reply:
			if err != nil {
				return
			}
		case <-time.After(2 * keepaliveInterval):
			client.Close()
			return
		}
		time.Sleep(keepaliveInterval)
	}
}

// ReleaseURL is the file that exists once a version can be installed.
func ReleaseURL(version string) string {
	return fmt.Sprintf("https://github.com/%s/releases/download/v%s/checksums.txt", releaseRepo, version)
}

type remote struct {
	client         *ssh.Client
	root           string
	sudo           bool
	bridge         string
	stdout, stderr io.Writer
}

// exec runs a shell script on the machine. Cancelling ctx closes the connection.
func (r *remote) exec(ctx context.Context, script string, stdin io.Reader, stdout io.Writer) error {
	session, err := r.client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	defer context.AfterFunc(ctx, func() { r.client.Close() })()
	session.Stdin = stdin
	session.Stdout = stdout
	session.Stderr = r.stderr
	command := "sh -c " + quote("set -e; umask 077; "+script)
	if r.sudo {
		command = "sudo " + command
	}
	return session.Run(command)
}

// start runs o.Script, or the runner when there is none, after the upload.
func (r *remote) start(ctx context.Context, o Options) error {
	if o.Script != "" {
		return r.exec(ctx, "cd "+quote(r.root)+"; "+o.Script, nil, o.Stdout)
	}
	args, stop := r.cache(ctx, o)
	defer stop()
	return r.run(ctx, args)
}

// powershell runs o.Script on a Windows machine, in its root directory and
// after writing o.Files there. All of it arrives on standard input, so that
// the files are in no process list.
func (r *remote) powershell(ctx context.Context, o Options) error {
	var script strings.Builder
	fmt.Fprintf(&script, "$ErrorActionPreference = 'Stop'\nNew-Item -ItemType Directory -Force %[1]s | Out-Null\nSet-Location %[1]s\n", psQuote(r.root))
	for name, content := range o.Files {
		fmt.Fprintf(&script, "[IO.File]::WriteAllBytes((Join-Path $PWD %s), [Convert]::FromBase64String('%s'))\n",
			psQuote(name), base64.StdEncoding.EncodeToString(content))
	}
	script.WriteString(o.Script)

	session, err := r.client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	defer context.AfterFunc(ctx, func() { r.client.Close() })()
	session.Stdin = strings.NewReader(script.String())
	session.Stdout = r.stdout
	session.Stderr = r.stderr
	return session.Run(`powershell -NoProfile -NonInteractive -Command "iex ([Console]::In.ReadToEnd())"`)
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func (r *remote) upload(ctx context.Context, o Options) error {
	pr, pw := io.Pipe()
	written := make(chan error, 1)
	go func() {
		err := writeUpload(ctx, pw, o)
		pw.CloseWithError(err)
		written <- err
	}()
	err := r.exec(ctx, fmt.Sprintf("mkdir -p %[1]s; cd %[1]s; tar xzf -; mkdir -p home tmp artifacts repo", quote(r.root)), pr, r.stdout)
	pr.CloseWithError(errors.New("upload stopped"))
	// The writer's own failure is the cause when both sides report one.
	if werr := <-written; werr != nil && err == nil {
		return werr
	} else if err != nil {
		return errors.Join(err, werr)
	}
	if o.RunnerPath != "" || o.Script != "" {
		return nil
	}
	return r.exec(ctx, fmt.Sprintf(
		"cd %s; curl -fsSL -o install.sh https://raw.githubusercontent.com/%s/v%[3]s/install.sh; sh install.sh -b . v%[3]s",
		quote(r.root), releaseRepo, o.Version), nil, r.stdout)
}

func writeUpload(ctx context.Context, w io.Writer, o Options) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for name, body := range o.Files {
		if err := writeFile(tw, name, 0o600, int64(len(body)), bytes.NewReader(body)); err != nil {
			return err
		}
	}
	if o.Script != "" {
		return errors.Join(tw.Close(), gz.Close())
	}
	if o.RunnerPath != "" {
		f, err := os.Open(o.RunnerPath)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if err := writeFile(tw, runnerName, 0o755, info.Size(), f); err != nil {
			return err
		}
	}
	if err := writeRepo(ctx, tw, o.Workdir, !o.NoGitIgnore); err != nil {
		return err
	}
	return errors.Join(tw.Close(), gz.Close())
}

func writeFile(tw *tar.Writer, name string, mode, size int64, body io.Reader) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: size, ModTime: time.Now()}); err != nil {
		return err
	}
	_, err := io.Copy(tw, body)
	return err
}

func writeRepo(ctx context.Context, tw *tar.Writer, workdir string, useGitIgnore bool) error {
	// CollectFiles expects "<prefix>/." for the root, and cuts the prefix off every path.
	prefix := strings.TrimSuffix(workdir, string(filepath.Separator)) + string(filepath.Separator)
	var ignorer gitignore.Matcher
	if useGitIgnore {
		patterns, err := gitignore.ReadPatterns(polyfill.New(osfs.New(workdir)), nil)
		if err != nil {
			return fmt.Errorf("read .gitignore: %w", err)
		}
		ignorer = gitignore.NewMatcher(patterns)
	}
	fc := &filecollector.FileCollector{
		Fs:        &filecollector.DefaultFs{},
		Ignorer:   ignorer,
		SrcPath:   workdir,
		SrcPrefix: prefix,
		Handler:   &filecollector.TarCollector{TarWriter: tw, DstDir: "repo"},
	}
	return filepath.Walk(prefix+".", fc.CollectFiles(ctx, []string{}))
}

func (r *remote) run(ctx context.Context, args []string) error {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = quote(arg)
	}
	script := `export TMPDIR="$PWD/tmp"; `
	if r.sudo {
		// root's home is read-only on Container-Optimized OS.
		script += `export HOME="$PWD/home"; `
	}
	return r.exec(ctx, fmt.Sprintf("cd %s; umask 022; %sexec ./%s %s", quote(r.root), script, runnerName, strings.Join(quoted, " ")), nil, r.stdout)
}

// cache lets the runner on the machine use a cache server on this computer
// through the SSH connection, so that the cache outlives the machine. Without
// it the run still works, with a cache that is lost with the machine.
// It listens on the machine's bridge address where there is one, because a
// job with "container:" cannot reach the loopback address.
func (r *remote) cache(ctx context.Context, o Options) ([]string, func()) {
	if o.Cache == nil {
		return o.Args, func() {}
	}
	l, err := net.Listener(nil), errors.New("no bridge")
	if r.bridge != "" {
		l, err = r.client.Listen("tcp", r.bridge+":0")
	}
	if err != nil {
		l, err = r.client.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		common.Logger(ctx).Warnf("actions/cache content is lost with the machine, it refused the connection to this computer's cache: %v", err)
		return o.Args, func() {}
	}
	addr, args, stop, err := o.Cache("http://" + l.Addr().String())
	if err != nil {
		l.Close()
		common.Logger(ctx).Warnf("actions/cache content is lost with the machine, the cache server did not start: %v", err)
		return o.Args, func() {}
	}
	left := o.cacheLeft
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go pipe(conn, addr, left)
		}
	}()
	return append(args, o.Args...), func() {
		l.Close()
		stop()
		if left.Load() < 0 {
			common.Logger(ctx).Warnf("The run sent more than %d bytes to the cache on this computer, the rest was refused", maxCacheBytes)
		}
	}
}

// maxCacheBytes limits what the machines of one run can send to the cache on
// this computer, because workflow code controls it.
var maxCacheBytes int64 = 20 << 30

// budgetReader fails once the readers that share left have read more than it held.
type budgetReader struct {
	r    io.Reader
	left *atomic.Int64
}

func (b *budgetReader) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if b.left.Add(-int64(n)) < 0 {
		return 0, errors.New("over the cache limit")
	}
	return n, err
}

// pipe connects conn to addr until either side closes or left is used up.
func pipe(conn net.Conn, addr string, left *atomic.Int64) {
	defer conn.Close()
	local, err := net.Dial("tcp", addr)
	if err != nil {
		return
	}
	go func() {
		_, _ = io.Copy(local, &budgetReader{r: conn, left: left})
		local.Close()
	}()
	_, _ = io.Copy(conn, local)
	local.Close()
}

// fetchArtifacts copies only this run's directory, so workflow code cannot
// replace the artifacts of other runs in dst's parent.
func (r *remote) fetchArtifacts(ctx context.Context, runID, dst string) (int, error) {
	// Cancelling closes the connection, so a refused archive is not read to its end.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := r.exec(ctx, fmt.Sprintf("mkdir -p %[1]s; tar czf - -C %[1]s .", quote(path.Join(r.root, "artifacts", runID))), nil, pw)
		pw.CloseWithError(err)
		done <- err
	}()
	n, err := extract(pr, dst)
	if err != nil {
		cancel()
	}
	pr.CloseWithError(errors.New("extraction stopped"))
	return n, errors.Join(err, <-done)
}

// maxArtifactBytes limits both what is read and what is unpacked, because
// workflow code controls the archive. A sparse file unpacks to far more than is read.
var maxArtifactBytes int64 = 20 << 30

type cappedReader struct {
	r    io.Reader
	left int64
}

func (c *cappedReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if c.left -= int64(n); c.left < 0 {
		return n, fmt.Errorf("the artifacts are larger than %d bytes", maxArtifactBytes)
	}
	return n, err
}

// Stage on the destination filesystem until the complete archive, including
// its gzip trailer and the remote command's exit status, has been read.
func extract(r io.Reader, dst string) (count int, result error) {
	parent := filepath.Dir(dst)
	_, err := os.Lstat(dst)
	merge := err == nil
	if merge {
		parent = dst
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	} else if err := os.MkdirAll(parent, 0755); err != nil {
		return 0, err
	}
	stage, err := os.MkdirTemp(parent, ".gca-artifacts-")
	if err != nil {
		return 0, err
	}
	defer func() { result = errors.Join(result, os.RemoveAll(stage)) }()
	n, err := unpackArtifacts(r, stage)
	if err != nil || n == 0 {
		return 0, err
	}
	if !merge {
		if err := os.Rename(stage, dst); err != nil {
			return 0, err
		}
		return n, nil
	}

	// Preserve unrelated local files in a previously downloaded run. Publish
	// each verified file with a rename, reporting any partial merge.
	root, err := os.OpenRoot(parent)
	if err != nil {
		return 0, err
	}
	defer func() { result = errors.Join(result, root.Close()) }()
	err = filepath.WalkDir(stage, func(name string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(stage, name)
		if err != nil {
			return err
		}
		target := rel
		if d.IsDir() {
			return root.MkdirAll(target, 0755)
		}
		if err := root.Rename(filepath.Join(filepath.Base(stage), rel), target); err != nil {
			return fmt.Errorf("publish artifact %q after %d files: %w", rel, count, err)
		}
		count++
		return nil
	})
	return count, err
}

func unpackArtifacts(r io.Reader, dst string) (int, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return 0, err
	}
	out := &filecollector.CopyCollector{DstDir: dst}
	stream := &cappedReader{r: gz, left: maxArtifactBytes}
	tr := tar.NewReader(stream)
	left := maxArtifactBytes
	n := 0
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			// Tar EOF precedes the gzip checksum. Keep the same limit on padding.
			_, err := io.Copy(io.Discard, stream)
			return n, errors.Join(err, gz.Close())
		}
		if err != nil {
			return n, err
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if header.Size < 0 || header.Size > left {
			return n, fmt.Errorf("the artifacts are larger than %d bytes", maxArtifactBytes)
		}
		left -= header.Size
		if err := out.WriteFile(path.Clean(header.Name), header.FileInfo(), "", tr); err != nil {
			return n, err
		}
		n++
	}
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
