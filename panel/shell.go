// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
)

const maxCommandOutput = 4 << 20

// shell runs root commands on one VPS: over SSH, or directly on the panel's own.
type shell interface {
	start(command string) (*process, error)
	Close() error
}

type process struct {
	stdin          io.WriteCloser
	stdout, stderr io.Reader
	wait           func() error // *exitFailure for a non-zero status
	kill           func()
}

type exitFailure struct{ code int }

func (e *exitFailure) Error() string { return "exit status " + strconv.Itoa(e.code) }

type command struct {
	script  string
	stdin   []byte
	timeout time.Duration
	onLine  func(string)
	// The remote side treats the end of stdin as a request to stop (see deploy.go).
	stopOnEOF bool
}

func quoted(value string) string { return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'" }

func run(ctx context.Context, sh shell, script string, stdin []byte) (string, error) {
	return runCommand(ctx, sh, command{script: script, stdin: stdin})
}

func runCommand(ctx context.Context, sh shell, cmd command) (string, error) {
	if cmd.timeout == 0 {
		cmd.timeout = time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, cmd.timeout)
	defer cancel()
	proc, err := sh.start(cmd.script)
	if err != nil {
		return "", err
	}
	finished := make(chan struct{})
	defer close(finished)
	var closeStdin sync.Once
	endInput := func() { closeStdin.Do(func() { proc.stdin.Close() }) }
	go func() {
		proc.stdin.Write(cmd.stdin) // a command may exit without reading it
		if !cmd.stopOnEOF {
			endInput()
		}
	}()
	go func() {
		select {
		case <-finished:
			return
		case <-ctx.Done():
		}
		endInput()
		if cmd.stopOnEOF { // let the installer roll back
			select {
			case <-finished:
				return
			case <-time.After(time.Minute):
			}
		}
		proc.kill()
	}()

	var stderr tail
	stderrDone := make(chan struct{})
	go func() {
		io.Copy(&stderr, proc.stderr)
		close(stderrDone)
	}()
	var output bytes.Buffer
	reader := bufio.NewReader(proc.stdout)
	overflow := false
	for {
		line, err := reader.ReadString('\n')
		if output.Len()+len(line) > maxCommandOutput {
			overflow = true
		} else {
			output.WriteString(line)
		}
		if cmd.onLine != nil && line != "" {
			cmd.onLine(strings.TrimRight(line, "\r\n"))
		}
		if err != nil {
			break
		}
	}
	<-stderrDone
	err = proc.wait()
	endInput()
	text := strings.TrimSpace(output.String())
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return text, failure(504, "command_timeout", "Время выполнения команды на VPS истекло")
	case ctx.Err() != nil:
		return text, ctx.Err()
	case overflow:
		return text, failure(502, "command_failed", "Слишком длинный ответ VPS")
	case err == nil:
		return text, nil
	}
	var exit *exitFailure
	if errors.As(err, &exit) {
		return text, failure(502, "command_failed", commandError(text, stderr.String(), exit.code))
	}
	return text, failure(502, "ssh_lost", "Соединение с VPS оборвалось")
}

// tail keeps the end of a stream.
type tail struct{ data []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	if len(t.data) > 4096 {
		t.data = append([]byte(nil), t.data[len(t.data)-4096:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.data) }

var goLogTime = regexp.MustCompile(`^\d{4}/\d\d/\d\d \d\d:\d\d:\d\d `)

func commandError(stdout, stderr string, code int) string {
	var reply struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(stdout), &reply) == nil && reply.Error != "" {
		return shorten(reply.Error, 240)
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	last := strings.TrimPrefix(goLogTime.ReplaceAllString(strings.TrimSpace(lines[len(lines)-1]), ""), "error: ")
	if last != "" {
		return shorten(last, 240)
	}
	return fmt.Sprintf("VPS не выполнил операцию (код %d)", code)
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return text
}

type localShell struct{}

func (localShell) Close() error { return nil }

func (localShell) start(script string) (*process, error) {
	cmd := exec.Command("bash", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var mu sync.Mutex
	ended := false
	kill := func() {
		// The whole group, and the pipes too: a child that left it would keep the command from ending.
		// Not once the command has ended: its number may belong to others by then.
		mu.Lock()
		if !ended {
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		mu.Unlock()
		stdout.Close()
		stderr.Close()
	}
	return &process{stdin: stdin, stdout: stdout, stderr: stderr, kill: kill, wait: func() error {
		// Until Wait collects the command its number stays taken, so kill cannot hit another one.
		for unix.Waitid(unix.P_PID, cmd.Process.Pid, nil, unix.WEXITED|unix.WNOWAIT, nil) == unix.EINTR {
		}
		mu.Lock()
		ended = true
		mu.Unlock()
		err := cmd.Wait()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return &exitFailure{exit.ExitCode()}
		}
		return err
	}}, nil
}

type sshShell struct {
	client *ssh.Client
	server managedServer
}

func (s *sshShell) Close() error { return s.client.Close() }

func (s *sshShell) start(script string) (*process, error) {
	session, err := s.client.NewSession()
	if err != nil {
		return nil, failure(502, "ssh_lost", "VPS не открыл SSH-сеанс")
	}
	stdin, _ := session.StdinPipe()
	stdout, _ := session.StdoutPipe()
	stderr, _ := session.StderrPipe()
	var remote string
	password := ""
	switch {
	case s.server.SSHLogin == "root":
		remote = "exec bash -c " + quoted(script)
	case s.server.SSHPassword != "":
		password = s.server.SSHPassword + "\n"
		remote = `IFS= read -r pw && sudo -S -p '' -v <<< "$pw" && sudo -n bash -c ` + quoted(script) + `; exit $?`
	default:
		remote = "exec sudo -n bash -c " + quoted(script)
	}
	if err := session.Start("bash -c " + quoted(remote)); err != nil {
		session.Close()
		return nil, failure(502, "ssh_lost", "VPS не запустил команду по SSH")
	}
	if password != "" {
		if _, err := io.WriteString(stdin, password); err != nil {
			session.Close()
			return nil, failure(502, "ssh_lost", "Соединение с VPS оборвалось")
		}
	}
	return &process{stdin: stdin, stdout: stdout, stderr: stderr, kill: func() { session.Close() }, wait: func() error {
		defer session.Close()
		err := session.Wait()
		var exit *ssh.ExitError
		if errors.As(err, &exit) {
			return &exitFailure{exit.ExitStatus()}
		}
		return err
	}}, nil
}

func dialSSH(ctx context.Context, server managedServer) (shell, error) {
	var methods []ssh.AuthMethod
	if server.SSHKey != "" {
		signer, err := parseSSHKey(server.SSHKey, server.SSHPassphrase)
		if err != nil {
			return nil, err
		}
		methods = append(methods, ssh.PublicKeys(signer))
	} else {
		methods = append(methods, ssh.Password(server.SSHPassword), ssh.KeyboardInteractive(
			func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = server.SSHPassword
				}
				return answers, nil
			}))
	}
	var hostKey error
	config := &ssh.ClientConfig{
		User: server.SSHLogin, Auth: methods, Timeout: 15 * time.Second,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			hostKey = checkHostKey(server.HostKey, ssh.FingerprintSHA256(key))
			return hostKey
		},
	}
	address := net.JoinHostPort(hostOf(server.Host), strconv.Itoa(server.SSHPort))
	dialer := net.Dialer{Timeout: 15 * time.Second, KeepAlive: 15 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, failure(502, "ssh_unreachable", "VPS не отвечает по SSH")
	}
	conn.SetDeadline(time.Now().Add(25 * time.Second))
	client, channels, requests, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		conn.Close()
		if hostKey != nil {
			return nil, hostKey
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, failure(502, "ssh_auth", "VPS не принял SSH-логин, пароль или ключ")
		}
		return nil, failure(502, "ssh_failed", "Не удалось установить SSH-соединение")
	}
	conn.SetDeadline(time.Time{})
	return &sshShell{ssh.NewClient(client, channels, requests), server}, nil
}

func parseSSHKey(key, passphrase string) (ssh.Signer, error) {
	data := []byte(strings.TrimSpace(strings.ReplaceAll(key, "\r\n", "\n")) + "\n")
	signer, err := ssh.ParsePrivateKey(data)
	var locked *ssh.PassphraseMissingError
	if errors.As(err, &locked) {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(passphrase))
	}
	if err != nil {
		return nil, failure(400, "ssh_key", "Не удалось прочитать приватный SSH-ключ. Проверьте ключ и его пароль")
	}
	return signer, nil
}

// checkHostKey: the first key of a server and any changed one must be confirmed
// with POST /servers/{id}/host-key.
func checkHostKey(known, actual string) error {
	if known == actual {
		return nil
	}
	err := failure(409, "host_key_unknown", "Подтвердите SSH-отпечаток сервера")
	if known != "" {
		err = failure(409, "host_key_changed", "SSH-отпечаток сервера изменился. Если вы не переустанавливали VPS, это может быть перехват")
	}
	err.Details = map[string]any{"fingerprint": actual, "previous": known}
	return err
}
