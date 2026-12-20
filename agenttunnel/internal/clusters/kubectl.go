package clusters

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// KubectlView is the answer to a kubectl command run on the user's behalf.
type KubectlView struct {
	Output    string `json:"output"`
	ExitCode  int    `json:"exitCode"`
	Truncated bool   `json:"truncated,omitempty"`
	TimedOut  bool   `json:"timedOut,omitempty"`
}

func combineOutput(res RunResult) string {
	var b strings.Builder
	b.Write(res.Stdout)
	if res.Stderr != "" {
		if b.Len() > 0 && !strings.HasSuffix(b.String(), "\n") {
			b.WriteString("\n")
		}
		b.WriteString(res.Stderr)
		if !strings.HasSuffix(res.Stderr, "\n") {
			b.WriteString("\n")
		}
	}
	return b.String()
}

// Subcommands the cluster tool forwards to kubectl. Restricting the verb keeps
// kubectl plugins (arbitrary binaries on the daemon's PATH) from running, and
// `config` is excluded because it reads or rewrites kubeconfigs.
var kubectlVerbs = map[string]bool{
	// read
	"get": true, "describe": true, "logs": true, "top": true, "explain": true,
	"api-resources": true, "api-versions": true, "version": true, "cluster-info": true,
	"events": true, "auth": true, "diff": true, "wait": true,
	// write
	"apply": true, "create": true, "delete": true, "patch": true, "edit": true,
	"replace": true, "scale": true, "rollout": true, "set": true, "annotate": true,
	"label": true, "cordon": true, "uncordon": true, "drain": true, "taint": true,
	"exec": true, "cp": true, "attach": true, "run": true, "expose": true,
	"autoscale": true, "debug": true,
}

// flags that would point kubectl at another kubeconfig or server than the
// selected cluster. They are refused anywhere in the arguments.
var kubectlBlockedFlags = []string{"--kubeconfig", "--context", "--server", "-s", "--user"}

func validateKubectlArgs(args []string) error {
	if len(args) == 0 {
		return errors.New("kubectl arguments are required")
	}
	if strings.HasPrefix(args[0], "-") {
		return errors.New("kubectl arguments must start with a subcommand, for example: get pods -A")
	}
	verb := strings.ToLower(args[0])
	if verb == "config" {
		return errors.New("kubectl config is not available through the cluster tool")
	}
	if !kubectlVerbs[verb] {
		return fmt.Errorf("kubectl %q is not available through the cluster tool", args[0])
	}
	for _, a := range args[1:] {
		for _, flag := range kubectlBlockedFlags {
			if a == flag || strings.HasPrefix(a, flag+"=") {
				return fmt.Errorf("kubectl flag %s is not allowed: the cluster tool selects the target cluster", flag)
			}
		}
	}
	return nil
}

// Kubectl runs kubectl arguments against one cluster. The first token may be
// "kubectl" (it is stripped); the rest are validated and passed straight to
// kubectl without a shell.
func (s *Service) Kubectl(ctx context.Context, clusterName, command string, timeout time.Duration) (KubectlView, error) {
	args, err := SplitCommand(command)
	if err != nil {
		return KubectlView{}, err
	}
	if len(args) > 0 && strings.EqualFold(args[0], "kubectl") {
		args = args[1:]
	}
	if len(args) > 128 {
		return KubectlView{}, errors.New("too many kubectl arguments")
	}
	if err := validateKubectlArgs(args); err != nil {
		return KubectlView{}, err
	}
	c, err := s.findCluster(ctx, clusterName)
	if err != nil {
		return KubectlView{}, err
	}
	if err := ensureAccessible(c); err != nil {
		return KubectlView{}, err
	}
	if timeout <= 0 {
		timeout = kubectlTimeout
	}
	if timeout > 10*time.Minute {
		timeout = 10 * time.Minute
	}
	res, err := s.runKubectl(ctx, c, timeout, args...)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			// A timed-out streaming or waiting command still hands back what it
			// printed, marked timed out, so the agent is not left blind.
			return KubectlView{Output: combineOutput(res), ExitCode: -1, Truncated: res.Truncated, TimedOut: true}, nil
		}
		return KubectlView{}, err
	}
	return KubectlView{Output: combineOutput(res), ExitCode: res.ExitCode, Truncated: res.Truncated}, nil
}

// runKubectl invokes kubectl with the target cluster's kubeconfig/context
// prepended.
func (s *Service) runKubectl(ctx context.Context, c Cluster, timeout time.Duration, args ...string) (RunResult, error) {
	if _, err := s.lookPath("kubectl"); err != nil {
		return RunResult{}, errors.New("kubectl is not installed or not on PATH; install kubectl to view Kubernetes clusters")
	}
	full := make([]string, 0, len(args)+4)
	if c.target.kubeconfig != "" {
		full = append(full, "--kubeconfig", c.target.kubeconfig)
	}
	if c.target.context != "" {
		full = append(full, "--context", c.target.context)
	}
	full = append(full, args...)
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.run(cctx, Command{Name: "kubectl", Args: full, Dir: s.home})
}

// kubectlOutput runs kubectl and turns a non-zero exit into an error carrying
// kubectl's own message.
func (s *Service) kubectlOutput(ctx context.Context, c Cluster, timeout time.Duration, args ...string) (RunResult, error) {
	res, err := s.runKubectl(ctx, c, timeout, args...)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return res, fmt.Errorf("kubectl timed out after %s", timeout)
		}
		return res, err
	}
	if res.ExitCode != 0 {
		msg := firstLine(res.Stderr)
		if msg == "" {
			msg = firstLine(string(res.Stdout))
		}
		if msg == "" {
			msg = fmt.Sprintf("kubectl exited %d", res.ExitCode)
		}
		return res, errors.New(msg)
	}
	return res, nil
}

// SplitCommand splits a kubectl command line into arguments, honoring single
// quotes, double quotes and backslash escapes. It performs no shell expansion.
func SplitCommand(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	inToken := false
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			inToken = true
			escaped = false
			continue
		}
		if quote == '\'' {
			if ch == '\'' {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		if quote == '"' {
			switch ch {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				cur.WriteByte(ch)
			}
			continue
		}
		switch ch {
		case ' ', '\t', '\n', '\r':
			if inToken {
				out = append(out, cur.String())
				cur.Reset()
				inToken = false
			}
		case '\'', '"':
			quote = ch
			inToken = true
		case '\\':
			escaped = true
			inToken = true
		default:
			cur.WriteByte(ch)
			inToken = true
		}
	}
	if escaped {
		return nil, errors.New("kubectl command ends with a dangling backslash")
	}
	if quote != 0 {
		return nil, errors.New("kubectl command has an unmatched quote")
	}
	if inToken {
		out = append(out, cur.String())
	}
	return out, nil
}

// execRun is the production Runner: a direct exec (no shell), capped output,
// and agent AT_* variables stripped from the environment.
func execRun(ctx context.Context, cmd Command) (RunResult, error) {
	c := exec.CommandContext(ctx, cmd.Name, cmd.Args...)
	c.Dir = cmd.Dir
	c.Env = append(filteredEnv(), cmd.Env...)
	c.WaitDelay = 2 * time.Second
	out := &cappedBuffer{max: maxOutputBytes}
	errOut := &cappedBuffer{max: maxStderrBytes}
	c.Stdout = out
	c.Stderr = errOut
	if err := c.Start(); err != nil {
		return RunResult{ExitCode: -1}, err
	}
	waitErr := c.Wait()
	res := RunResult{
		Stdout:    out.Bytes(),
		Stderr:    strings.TrimSpace(errOut.String()),
		ExitCode:  -1,
		Truncated: out.truncated || errOut.truncated,
	}
	if ctxErr := ctx.Err(); ctxErr != nil && waitErr != nil {
		return res, ctxErr
	}
	if waitErr == nil {
		res.ExitCode = 0
		return res, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		return res, nil
	}
	if errors.Is(waitErr, exec.ErrWaitDelay) {
		res.ExitCode = 0
		return res, nil
	}
	return res, fmt.Errorf("run %s: %w", cmd.Name, waitErr)
}

func filteredEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if strings.HasPrefix(kv, "AT_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

type cappedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	room := b.max - b.buf.Len()
	switch {
	case room >= len(p):
		b.buf.Write(p)
	case room > 0:
		b.buf.Write(p[:room])
		b.truncated = true
	default:
		b.truncated = b.truncated || len(p) > 0
	}
	return len(p), nil
}

func (b *cappedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *cappedBuffer) String() string { return b.buf.String() }
