// Package clusters reads the user's Kubernetes clusters through the local
// kubectl and Teleport (tsh) CLIs. The daemon never stores cluster
// credentials: it reads kubeconfig contexts the user already has and can
// generate a Teleport kubeconfig in its own state directory through
// `tsh kube login --all`.
package clusters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	listTimeout     = 15 * time.Second
	statusTimeout   = 10 * time.Second
	syncTimeout     = 90 * time.Second
	overviewTimeout = 20 * time.Second
	queryTimeout    = 25 * time.Second
	logsTimeout     = 20 * time.Second
	kubectlTimeout  = 30 * time.Second
	maxOutputBytes  = 8 << 20
	maxStderrBytes  = 1 << 20
	maxLogBytes     = 512 << 10
	listCacheTTL    = 5 * time.Second
)

// Command is one external CLI invocation. Env entries are appended to the
// daemon environment with the AT_* agent variables removed.
type Command struct {
	Name string
	Args []string
	Env  []string
	Dir  string
}

// RunResult is one finished command. ExitCode is -1 when the process could
// not be started or was killed.
type RunResult struct {
	Stdout    []byte
	Stderr    string
	ExitCode  int
	Truncated bool
}

// Runner runs a command. A non-zero exit is a result, not an error; err is
// for start failures, timeouts, and cancelled contexts.
type Runner func(ctx context.Context, cmd Command) (RunResult, error)

// Options configure a Service. Zero values use the real CLIs and the process
// environment; tests replace LookPath and Run.
type Options struct {
	StateDir string
	Home     string
	LookPath func(string) (string, error)
	Run      Runner
	Now      func() time.Time
}

// Service discovers and reads Kubernetes clusters.
type Service struct {
	stateDir string
	home     string
	lookPath func(string) (string, error)
	run      Runner
	now      func() time.Time

	mu    sync.Mutex
	cache *cachedInventory
}

type cachedInventory struct {
	view Inventory
	at   time.Time
}

// New returns a cluster service.
func New(opts Options) *Service {
	home := opts.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	s := &Service{
		stateDir: opts.StateDir,
		home:     home,
		lookPath: opts.LookPath,
		run:      opts.Run,
		now:      opts.Now,
	}
	if s.lookPath == nil {
		s.lookPath = exec.LookPath
	}
	if s.run == nil {
		s.run = execRun
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s
}

// TeleportStatus describes what the local Teleport CLI and login can see.
type TeleportStatus struct {
	Available  bool   `json:"available"`
	LoggedIn   bool   `json:"loggedIn"`
	Proxy      string `json:"proxy,omitempty"`
	User       string `json:"user,omitempty"`
	Cluster    string `json:"cluster,omitempty"`
	ValidUntil string `json:"validUntil,omitempty"`
	// SyncedAt is when the daemon-owned Teleport kubeconfig was last written.
	SyncedAt string `json:"syncedAt,omitempty"`
	Message  string `json:"message,omitempty"`
}

// Cluster is one Kubernetes cluster the environment can reach.
type Cluster struct {
	Name       string            `json:"name"`
	Source     string            `json:"source"` // teleport | kubeconfig
	Teleport   string            `json:"teleportCluster,omitempty"`
	Proxy      string            `json:"proxy,omitempty"`
	Scope      string            `json:"scope,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
	Server     string            `json:"server,omitempty"`
	Context    string            `json:"context,omitempty"`
	Namespace  string            `json:"namespace,omitempty"`
	Current    bool              `json:"current,omitempty"`
	Selected   bool              `json:"selected,omitempty"`
	Accessible bool              `json:"accessible"`
	// Hint explains how to make an inaccessible cluster reachable.
	Hint string `json:"hint,omitempty"`

	target kubeTarget
}

// Inventory is the cluster list as the Clusters page draws it.
type Inventory struct {
	Teleport  TeleportStatus `json:"teleport"`
	Clusters  []Cluster      `json:"clusters"`
	FetchedAt time.Time      `json:"fetchedAt"`
}

// TeleportKube is one Kubernetes cluster Teleport advertises.
type TeleportKube struct {
	Name     string
	Teleport string
	Proxy    string
	Scope    string
	Labels   map[string]string
	Selected bool
}

// Inventory lists every cluster the environment can see. A short cache keeps
// the page's parallel calls from running tsh repeatedly; refresh bypasses it.
func (s *Service) Inventory(ctx context.Context, refresh bool) (Inventory, error) {
	if err := ctx.Err(); err != nil {
		return Inventory{}, err
	}
	if !refresh {
		s.mu.Lock()
		if s.cache != nil && s.now().Sub(s.cache.at) < listCacheTTL {
			view := s.cache.view
			s.mu.Unlock()
			return view, nil
		}
		s.mu.Unlock()
	}
	inv, err := s.discover(ctx)
	if err != nil {
		return Inventory{}, err
	}
	s.mu.Lock()
	s.cache = &cachedInventory{view: inv, at: s.now()}
	s.mu.Unlock()
	return inv, nil
}

func (s *Service) discover(ctx context.Context) (Inventory, error) {
	status := s.teleportStatus(ctx)
	var tkubes []TeleportKube
	if status.Available {
		list, err := s.teleportKubes(ctx, status)
		if err != nil {
			if status.Message == "" {
				status.Message = firstLine(err.Error())
			}
		} else {
			tkubes = list
		}
	}
	contexts := s.kubeContexts()
	used := map[string]bool{}
	seen := map[string]bool{}
	clusters := make([]Cluster, 0, len(tkubes)+len(contexts))
	for _, tk := range tkubes {
		if tk.Name == "" || seen[tk.Name] {
			continue
		}
		seen[tk.Name] = true
		c := Cluster{
			Name: tk.Name, Source: "teleport", Teleport: tk.Teleport, Proxy: tk.Proxy,
			Scope: tk.Scope, Labels: tk.Labels, Selected: tk.Selected,
		}
		if m := bestContext(contexts, tk, used); m != nil {
			used[m.key()] = true
			c.Accessible = true
			c.Server = m.server
			c.Context = m.name
			c.Namespace = m.namespace
			c.Current = m.current
			c.target = m.target
		} else {
			c.Hint = fmt.Sprintf("No kubeconfig context for %s. Run `tsh kube login %s` or Sync Teleport.", tk.Name, tk.Name)
		}
		clusters = append(clusters, c)
	}
	for _, kc := range contexts {
		if used[kc.key()] || kc.managed || !kc.target.valid() || kc.name == "" {
			continue
		}
		name := kc.name
		source := "kubeconfig"
		if kc.kubeName != "" {
			name = kc.kubeName
			source = "teleport"
		} else if kc.teleport != "" {
			source = "teleport"
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		proxy := kc.proxy
		if proxy == "" {
			proxy = kc.profile
		}
		clusters = append(clusters, Cluster{
			Name: name, Source: source, Teleport: kc.teleport, Proxy: proxy, Labels: kc.labels,
			Server: kc.server, Context: kc.name, Namespace: kc.namespace, Current: kc.current,
			Accessible: true, target: kc.target,
		})
	}
	sort.SliceStable(clusters, func(i, j int) bool {
		si, sj := clusters[i].Source == "teleport", clusters[j].Source == "teleport"
		if si != sj {
			return si
		}
		return strings.ToLower(clusters[i].Name) < strings.ToLower(clusters[j].Name)
	})
	return Inventory{Teleport: status, Clusters: clusters, FetchedAt: s.now()}, nil
}

func (s *Service) teleportStatus(ctx context.Context) TeleportStatus {
	st := TeleportStatus{}
	if info, err := os.Stat(s.managedKubeconfig()); err == nil {
		st.SyncedAt = info.ModTime().UTC().Format(time.RFC3339)
	}
	if _, err := s.lookPath("tsh"); err != nil {
		st.Message = "tsh is not installed or not on PATH"
		return st
	}
	st.Available = true
	cctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	res, err := s.run(cctx, Command{Name: "tsh", Args: []string{"status", "-f", "json"}, Dir: s.home})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			st.Message = fmt.Sprintf("tsh status timed out after %s", statusTimeout)
		} else if ctx.Err() == nil {
			st.Message = "tsh status: " + firstLine(err.Error())
		}
		return st
	}
	if res.ExitCode != 0 {
		msg := firstLine(res.Stderr)
		if msg == "" {
			msg = fmt.Sprintf("tsh status exited %d", res.ExitCode)
		}
		st.Message = msg
		return st
	}
	var raw struct {
		Active *struct {
			ProxyURL   string    `json:"profile_url"`
			Username   string    `json:"username"`
			Cluster    string    `json:"cluster"`
			ValidUntil time.Time `json:"valid_until"`
		} `json:"active"`
	}
	if err := json.Unmarshal(res.Stdout, &raw); err != nil {
		st.Message = "could not parse tsh status: " + err.Error()
		return st
	}
	if raw.Active == nil {
		st.Message = "not logged in to Teleport; run `tsh login`"
		return st
	}
	st.LoggedIn = true
	st.Proxy = hostOf(raw.Active.ProxyURL)
	st.User = raw.Active.Username
	st.Cluster = raw.Active.Cluster
	if !raw.Active.ValidUntil.IsZero() {
		st.ValidUntil = raw.Active.ValidUntil.UTC().Format(time.RFC3339)
	}
	return st
}

func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
}

func (s *Service) teleportKubes(ctx context.Context, status TeleportStatus) ([]TeleportKube, error) {
	runLS := func(args ...string) ([]TeleportKube, error) {
		cctx, cancel := context.WithTimeout(ctx, listTimeout)
		defer cancel()
		res, err := s.run(cctx, Command{Name: "tsh", Args: args, Dir: s.home})
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return nil, fmt.Errorf("tsh %s timed out after %s", strings.Join(args, " "), listTimeout)
			}
			return nil, err
		}
		if res.ExitCode != 0 {
			msg := firstLine(res.Stderr)
			if msg == "" {
				msg = fmt.Sprintf("tsh %s exited %d", strings.Join(args, " "), res.ExitCode)
			}
			return nil, errors.New(msg)
		}
		return parseKubeLS(res.Stdout, status.Cluster, status.Proxy)
	}
	all, errAll := runLS("kube", "ls", "-R", "-f", "json")
	if errAll == nil && len(all) > 0 {
		return all, nil
	}
	plain, errPlain := runLS("kube", "ls", "-f", "json")
	if errPlain != nil {
		if errAll == nil {
			return all, nil
		}
		return nil, errPlain
	}
	if len(plain) > 0 {
		return plain, nil
	}
	if errAll == nil {
		return all, nil
	}
	return plain, nil
}

// parseKubeLS reads both `tsh kube ls -f json` shapes: the current cluster's
// flat rows (kube_cluster_name/labels/selected/scope) and the -R shape
// (proxy/cluster/kube_cluster resource).
func parseKubeLS(out []byte, fallbackTeleport, fallbackProxy string) ([]TeleportKube, error) {
	trim := bytes.TrimSpace(out)
	if len(trim) == 0 || bytes.Equal(trim, []byte("null")) || bytes.Equal(trim, []byte("[]")) {
		return nil, nil
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(trim, &rows); err != nil {
		return nil, fmt.Errorf("parse tsh kube ls: %w", err)
	}
	list := make([]TeleportKube, 0, len(rows))
	for _, raw := range rows {
		var flat struct {
			KubeClusterName string            `json:"kube_cluster_name"`
			Labels          map[string]string `json:"labels"`
			Selected        bool              `json:"selected"`
			Scope           string            `json:"scope"`
		}
		if err := json.Unmarshal(raw, &flat); err == nil && flat.KubeClusterName != "" {
			list = append(list, TeleportKube{
				Name: flat.KubeClusterName, Teleport: fallbackTeleport, Proxy: fallbackProxy,
				Scope: flat.Scope, Labels: flat.Labels, Selected: flat.Selected,
			})
			continue
		}
		var nested struct {
			Proxy   string `json:"proxy"`
			Cluster string `json:"cluster"`
			// KubeCluster is the Kubernetes resource; some Teleport versions
			// list labels under metadata.labels, others under spec.labels.
			KubeCluster struct {
				Metadata struct {
					Name   string            `json:"name"`
					Labels map[string]string `json:"labels"`
				} `json:"metadata"`
				Spec struct {
					Labels map[string]string `json:"labels"`
				} `json:"spec"`
			} `json:"kube_cluster"`
		}
		if err := json.Unmarshal(raw, &nested); err == nil && nested.KubeCluster.Metadata.Name != "" {
			labels := nested.KubeCluster.Metadata.Labels
			if len(labels) == 0 {
				labels = nested.KubeCluster.Spec.Labels
			}
			teleport := nested.Cluster
			if teleport == "" {
				teleport = fallbackTeleport
			}
			proxy := hostOf(nested.Proxy)
			if proxy == "" {
				proxy = fallbackProxy
			}
			list = append(list, TeleportKube{
				Name: nested.KubeCluster.Metadata.Name, Teleport: teleport, Proxy: proxy, Labels: labels,
			})
		}
	}
	if len(rows) > 0 && len(list) == 0 {
		return nil, errors.New("unexpected tsh kube ls output shape")
	}
	return list, nil
}

// Sync regenerates the daemon-owned Teleport kubeconfig through
// `tsh kube login --all`, writing only to the state directory's file.
func (s *Service) Sync(ctx context.Context) error {
	if _, err := s.lookPath("tsh"); err != nil {
		return errors.New("tsh is not installed or not on PATH")
	}
	path := s.managedKubeconfig()
	if path == "" {
		return errors.New("cluster state directory is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create cluster state directory: %w", err)
	}
	cctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	res, err := s.run(cctx, Command{
		Name: "tsh",
		Args: []string{"kube", "login", "--all"},
		Env:  []string{"KUBECONFIG=" + path},
		Dir:  s.home,
	})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("tsh kube login --all timed out after %s", syncTimeout)
		}
		return fmt.Errorf("tsh kube login --all: %w", err)
	}
	if res.ExitCode != 0 {
		msg := firstLine(res.Stderr)
		if msg == "" {
			msg = firstLine(string(res.Stdout))
		}
		if msg == "" {
			msg = fmt.Sprintf("tsh kube login --all exited %d", res.ExitCode)
		}
		return errors.New(msg)
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("tsh completed but wrote no kubeconfig at %s", path)
	}
	_ = os.Chmod(path, 0o600)
	s.mu.Lock()
	s.cache = nil
	s.mu.Unlock()
	return nil
}

func (s *Service) managedKubeconfig() string {
	if s.stateDir == "" {
		return ""
	}
	return filepath.Join(s.stateDir, "clusters", "teleport.kubeconfig")
}

func (s *Service) findCluster(ctx context.Context, name string) (Cluster, error) {
	inv, err := s.Inventory(ctx, false)
	if err != nil {
		return Cluster{}, err
	}
	for _, c := range inv.Clusters {
		if c.Name == name {
			return c, nil
		}
	}
	inv, err = s.Inventory(ctx, true)
	if err != nil {
		return Cluster{}, err
	}
	for _, c := range inv.Clusters {
		if c.Name == name {
			return c, nil
		}
	}
	return Cluster{}, fmt.Errorf("unknown cluster %q; call cluster.list to see available clusters", name)
}

func ensureAccessible(c Cluster) error {
	if c.Accessible {
		return nil
	}
	if c.Hint != "" {
		return errors.New(c.Hint)
	}
	return fmt.Errorf("cluster %q has no usable kubeconfig context", c.Name)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	line, _, _ := strings.Cut(s, "\n")
	line = strings.TrimSpace(line)
	if len(line) > 300 {
		line = strings.ToValidUTF8(line[:300], "") + "…"
	}
	return line
}

func clip(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	head := max * 2 / 3
	tail := max - head
	return strings.ToValidUTF8(s[:head], "") + "\n… [truncated] …\n" + strings.ToValidUTF8(s[len(s)-tail:], "")
}
