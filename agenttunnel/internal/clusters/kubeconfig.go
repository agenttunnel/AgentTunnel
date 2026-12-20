package clusters

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// kubeTarget is how kubectl reaches one cluster: a kubeconfig file and a
// context inside it.
type kubeTarget struct {
	kubeconfig string
	context    string
}

func (t kubeTarget) valid() bool { return t.kubeconfig != "" && t.context != "" }

// kubeContext is one context read from a kubeconfig file the user already has.
type kubeContext struct {
	file      string
	name      string
	cluster   string
	server    string
	namespace string
	current   bool
	primary   bool
	kind      string // user | managed | profile
	managed   bool
	// kubeName, teleport and profile come from the extensions Teleport writes
	// on the contexts it generates (or, for standalone profile kubeconfigs,
	// from the file path).
	kubeName string // teleport.kube.name
	teleport string // kubeconfig.teleport.dev/teleport-cluster-name
	profile  string // kubeconfig.teleport.dev/profile-name
	proxy    string
	labels   map[string]string
	target   kubeTarget
}

func (c kubeContext) key() string { return c.file + "\x00" + c.name }

type kubeconfigDoc struct {
	CurrentContext string `yaml:"current-context"`
	Clusters       []struct {
		Name    string `yaml:"name"`
		Cluster struct {
			Server string `yaml:"server"`
		} `yaml:"cluster"`
	} `yaml:"clusters"`
	Contexts []struct {
		Name    string `yaml:"name"`
		Context struct {
			Cluster    string           `yaml:"cluster"`
			User       string           `yaml:"user"`
			Namespace  string           `yaml:"namespace"`
			Extensions []namedExtension `yaml:"extensions"`
		} `yaml:"context"`
	} `yaml:"contexts"`
}

type namedExtension struct {
	Name      string `yaml:"name"`
	Extension any    `yaml:"extension"`
}

// kubeContexts reads every kubeconfig source: the user's KUBECONFIG or
// ~/.kube/config, the daemon-owned Teleport file, and the standalone per-cluster
// kubeconfigs tsh kube login writes under ~/.tsh/keys.
func (s *Service) kubeContexts() []kubeContext {
	var out []kubeContext
	seen := map[string]bool{}
	add := func(list []kubeContext) {
		for _, c := range list {
			k := c.key()
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, c)
		}
	}
	for _, path := range s.userKubeconfigPaths() {
		list, err := parseKubeconfigFile(path)
		if err != nil {
			continue
		}
		for i := range list {
			list[i].kind = "user"
			list[i].primary = true
		}
		add(list)
	}
	if managed := s.managedKubeconfig(); managed != "" {
		if list, err := parseKubeconfigFile(managed); err == nil {
			for i := range list {
				list[i].kind = "managed"
				list[i].managed = true
			}
			add(list)
		}
	}
	for _, file := range s.standaloneKubeconfigs() {
		list, err := parseKubeconfigFile(file)
		if err != nil {
			continue
		}
		meta := parseStandalonePath(file)
		for i := range list {
			list[i].kind = "profile"
			if list[i].kubeName == "" {
				list[i].kubeName = meta.kubeName
			}
			if list[i].teleport == "" {
				list[i].teleport = meta.teleport
			}
			if list[i].proxy == "" {
				list[i].proxy = meta.proxy
			}
		}
		add(list)
	}
	return out
}

func (s *Service) userKubeconfigPaths() []string {
	var paths []string
	if env := strings.TrimSpace(os.Getenv("KUBECONFIG")); env != "" {
		paths = append(paths, filepath.SplitList(env)...)
	} else if s.home != "" {
		paths = append(paths, filepath.Join(s.home, ".kube", "config"))
	}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			if abs, err := filepath.Abs(p); err == nil {
				p = abs
			}
		}
		out = append(out, p)
	}
	return out
}

func (s *Service) standaloneKubeconfigs() []string {
	home := strings.TrimSpace(os.Getenv("TELEPORT_HOME"))
	if home == "" {
		if s.home == "" {
			return nil
		}
		home = filepath.Join(s.home, ".tsh")
	}
	matches, err := filepath.Glob(filepath.Join(home, "keys", "*", "*-kube", "*", "*-kubeconfig"))
	if err != nil {
		return nil
	}
	sort.Strings(matches)
	return matches
}

type standaloneMeta struct {
	kubeName string
	teleport string
	proxy    string
}

// parseStandalonePath extracts the Teleport names from
// <home>/keys/<proxy>/<user>-kube/<teleport-cluster>/<kube-cluster>-kubeconfig.
func parseStandalonePath(file string) standaloneMeta {
	meta := standaloneMeta{kubeName: strings.TrimSuffix(filepath.Base(file), "-kubeconfig")}
	teleport := filepath.Base(filepath.Dir(file))
	meta.teleport = teleport
	userKube := filepath.Dir(filepath.Dir(file))
	if strings.HasSuffix(filepath.Base(userKube), "-kube") {
		proxyDir := filepath.Base(filepath.Dir(userKube))
		if proxyDir != "" && proxyDir != "keys" && proxyDir != "." && proxyDir != string(filepath.Separator) {
			meta.proxy = proxyDir
		}
	}
	return meta
}

func parseKubeconfigFile(path string) ([]kubeContext, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc kubeconfigDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	servers := make(map[string]string, len(doc.Clusters))
	for _, cl := range doc.Clusters {
		servers[strings.TrimSpace(cl.Name)] = strings.TrimSpace(cl.Cluster.Server)
	}
	current := strings.TrimSpace(doc.CurrentContext)
	out := make([]kubeContext, 0, len(doc.Contexts))
	for _, item := range doc.Contexts {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			continue
		}
		server, ok := servers[strings.TrimSpace(item.Context.Cluster)]
		if !ok || item.Context.Cluster == "" {
			continue
		}
		ext := make(map[string]string, len(item.Context.Extensions))
		for _, e := range item.Context.Extensions {
			ext[strings.TrimSpace(e.Name)] = extensionString(e.Extension)
		}
		out = append(out, kubeContext{
			file:      path,
			name:      name,
			cluster:   strings.TrimSpace(item.Context.Cluster),
			server:    server,
			namespace: strings.TrimSpace(item.Context.Namespace),
			current:   current == name || (current == "" && len(doc.Contexts) == 1),
			kubeName:  ext["teleport.kube.name"],
			teleport:  ext["kubeconfig.teleport.dev/teleport-cluster-name"],
			profile:   ext["kubeconfig.teleport.dev/profile-name"],
			target:    kubeTarget{kubeconfig: path, context: name},
		})
	}
	return out, nil
}

func extensionString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case bool:
		if t {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		if b, err := json.Marshal(t); err == nil {
			return strings.Trim(string(b), `"`)
		}
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

// bestContext picks the kubeconfig context that reaches one Teleport kube
// cluster: the daemon-managed file first, then the user's kubeconfig, then a
// standalone profile kubeconfig.
func bestContext(contexts []kubeContext, tk TeleportKube, used map[string]bool) *kubeContext {
	var best *kubeContext
	bestRank := 99
	for i := range contexts {
		c := &contexts[i]
		if used[c.key()] || !c.target.valid() {
			continue
		}
		if !contextMatches(*c, tk) {
			continue
		}
		rank := contextRank(*c)
		if best == nil || rank < bestRank || (rank == bestRank && c.current && !best.current) {
			best = c
			bestRank = rank
		}
	}
	return best
}

func contextRank(c kubeContext) int {
	switch c.kind {
	case "managed":
		return 0
	case "user":
		return 1
	default:
		return 2
	}
}

func contextMatches(c kubeContext, tk TeleportKube) bool {
	if c.kubeName != "" {
		if c.kubeName != tk.Name {
			return false
		}
		if c.teleport != "" && tk.Teleport != "" && c.teleport != tk.Teleport {
			return false
		}
		return true
	}
	if c.teleport != "" {
		// Older Teleport kubeconfigs lack the kube-name extension and name
		// contexts <teleport-cluster>-<kube-cluster>.
		if tk.Teleport != "" && c.name == tk.Teleport+"-"+tk.Name {
			return true
		}
		if c.teleport == tk.Teleport && strings.HasSuffix(c.name, "-"+tk.Name) {
			return true
		}
	}
	return false
}
