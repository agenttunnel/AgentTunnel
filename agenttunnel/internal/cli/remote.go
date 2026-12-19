package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The remote group saves named (URL, token) pairs for daemons on other
// machines, and the --profile global flag resolves one for every other
// command: a terminal drives a remote daemon exactly like the local one,
// without re-passing --daemon and AT_TOKEN on every invocation. The token is
// the remote's stable daemon.token value, so a reboot of the remote box never
// re-pairs the client.

// remoteStoreFile is the saved-remotes file inside the state directory.
const remoteStoreFile = "remotes.json"

// remoteProfile is one saved remote daemon.
type remoteProfile struct {
	WSURL   string    `json:"wsUrl"`
	Token   string    `json:"token"`
	AddedAt time.Time `json:"addedAt"`
}

// remoteNamePattern keeps profile names word-like: they live in the file as
// map keys, but a name a shell cannot quote cleanly is a name a user cannot
// type comfortably either.
var remoteNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// remoteStorePath returns the saved-remotes file inside stateDir.
func remoteStorePath(stateDir string) string { return filepath.Join(stateDir, remoteStoreFile) }

// loadRemotes reads every saved profile. A missing file is no remotes, not an
// error: the file appears with the first `remote add`.
func loadRemotes(stateDir string) (map[string]remoteProfile, error) {
	data, err := os.ReadFile(remoteStorePath(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]remoteProfile{}, nil
	}
	if err != nil {
		return nil, err
	}
	var store struct {
		Profiles map[string]remoteProfile `json:"profiles"`
	}
	if err := json.Unmarshal(data, &store); err != nil {
		return nil, fmt.Errorf("%s: %w", remoteStorePath(stateDir), err)
	}
	if store.Profiles == nil {
		store.Profiles = map[string]remoteProfile{}
	}
	return store.Profiles, nil
}

// saveRemotes writes every profile atomically and 0600, mirroring
// discovery.Write: the bearer tokens never sit in a group-readable file or a
// partially-written one.
func saveRemotes(stateDir string, profiles map[string]remoteProfile) error {
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(struct {
		Profiles map[string]remoteProfile `json:"profiles"`
	}{Profiles: profiles}, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(stateDir, ".remotes-*.json")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, remoteStorePath(stateDir))
}

// lookupRemote finds one profile by name. Unknown names list the candidates,
// the same affordance thread refs give.
func lookupRemote(env *Env, name string) (remoteProfile, error) {
	profiles, err := loadRemotes(env.StateDir())
	if err != nil {
		return remoteProfile{}, err
	}
	p, ok := profiles[name]
	if !ok {
		if len(profiles) == 0 {
			return remoteProfile{}, fmt.Errorf("no remote named %q (none saved yet; use `agenttunnel remote add`)", name)
		}
		names := make([]string, 0, len(profiles))
		for n := range profiles {
			names = append(names, n)
		}
		sort.Strings(names)
		return remoteProfile{}, fmt.Errorf("no remote named %q (saved: %s)", name, strings.Join(names, ", "))
	}
	return p, nil
}

func init() {
	Register(Command{
		Name:    "remote",
		Summary: "Saved remote daemons: add, list, remove, ping (--profile drives one from any command)",
		Subcommands: []Command{
			{Name: "add", Summary: "Save a remote daemon", Usage: "agenttunnel remote add <name> <ws-url> [--token <t>]", Run: runRemoteAdd},
			{Name: "ls", Summary: "List saved remotes", Usage: "agenttunnel remote ls", Run: runRemoteLs},
			{Name: "rm", Summary: "Remove a saved remote", Usage: "agenttunnel remote rm <name>", Run: runRemoteRm},
			{Name: "ping", Summary: "Check a saved remote is reachable", Usage: "agenttunnel remote ping <name>", Run: runRemotePing},
		},
	})
}

// runRemoteAdd saves (or replaces) a profile. The token comes from --token or,
// when it is omitted and stdin is piped, from one line of stdin — so a setup
// script never spells the secret on its command line.
func runRemoteAdd(ctx context.Context, env *Env, args []string) error {
	name, wsURL, token := "", "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--token":
			if i+1 >= len(args) {
				return usageError("--token requires a value")
			}
			i++
			token = args[i]
		default:
			switch {
			case name == "":
				name = args[i]
			case wsURL == "":
				wsURL = args[i]
			default:
				return usageError("unexpected argument %q (usage: agenttunnel remote add <name> <ws-url> [--token <t>])", args[i])
			}
		}
	}
	if name == "" || wsURL == "" {
		return usageError("remote add needs <name> <ws-url> (usage: agenttunnel remote add <name> <ws-url> [--token <t>])")
	}
	if !remoteNamePattern.MatchString(name) {
		return usageError("remote name %q must be letters, digits, dots, dashes or underscores, starting with a letter or digit", name)
	}
	u, err := url.Parse(wsURL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		return usageError("remote address %q must be a ws:// or wss:// URL", wsURL)
	}
	if token == "" {
		token = readTokenFromStdin()
	}
	if token == "" {
		return usageError("remote add needs the daemon's token: pass --token, or pipe it on stdin (it is <state>/daemon.token on the remote)")
	}

	profiles, err := loadRemotes(env.StateDir())
	if err != nil {
		return err
	}
	profiles[name] = remoteProfile{WSURL: wsURL, Token: token, AddedAt: time.Now().UTC()}
	if err := saveRemotes(env.StateDir(), profiles); err != nil {
		return err
	}
	fmt.Fprintf(env.Out, "saved %s %s\n", name, wsURL)
	fmt.Fprintf(env.Out, "use it with: agenttunnel --profile %s ps\n", name)
	return nil
}

// readTokenFromStdin reads one trimmed line, and only when stdin is piped: an
// interactive shell gets an error from remote add instead of a silent wait.
func readTokenFromStdin() string {
	if isTerminalWriter(os.Stdin) {
		return ""
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return ""
	}
	return strings.TrimSpace(line)
}

func runRemoteLs(ctx context.Context, env *Env, args []string) error {
	if len(args) != 0 {
		return usageError("unknown argument %q (usage: agenttunnel remote ls [--json])", args[0])
	}
	profiles, err := loadRemotes(env.StateDir())
	if err != nil {
		return err
	}
	if env.JSON {
		return env.PrintJSON(profiles)
	}
	if len(profiles) == 0 {
		fmt.Fprintln(env.Out, "no saved remotes")
		return nil
	}
	names := make([]string, 0, len(profiles))
	for name := range profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	rows := make([][]string, 0, len(names))
	for _, name := range names {
		p := profiles[name]
		rows = append(rows, []string{name, p.WSURL, p.AddedAt.Local().Format(time.DateOnly)})
	}
	renderDockerTable(env.Out, []string{"NAME", "URL", "ADDED"}, rows)
	return nil
}

func runRemoteRm(ctx context.Context, env *Env, args []string) error {
	if len(args) != 1 {
		return usageError("remote rm needs one name (usage: agenttunnel remote rm <name>)")
	}
	profiles, err := loadRemotes(env.StateDir())
	if err != nil {
		return err
	}
	if _, ok := profiles[args[0]]; !ok {
		// lookupRemote words the error with the saved names.
		_, lerr := lookupRemote(env, args[0])
		return lerr
	}
	delete(profiles, args[0])
	if err := saveRemotes(env.StateDir(), profiles); err != nil {
		return err
	}
	fmt.Fprintf(env.Out, "removed %s\n", args[0])
	return nil
}

// runRemotePing dials a saved remote once, so a setup script can gate on the
// daemon being up before it runs commands. A rejected token is named as one:
// the usual cause is a rotated daemon.token on the remote.
func runRemotePing(ctx context.Context, env *Env, args []string) error {
	if len(args) != 1 {
		return usageError("remote ping needs one name (usage: agenttunnel remote ping <name>)")
	}
	name := args[0]
	p, err := lookupRemote(env, name)
	if err != nil {
		return err
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	start := time.Now()
	c, err := Dial(dctx, p.WSURL, p.Token)
	if err != nil {
		if unauthorizedDial(err) {
			return fmt.Errorf("%s rejected the saved token (the remote's daemon.token may have been rotated; re-add the profile)", name)
		}
		return fmt.Errorf("%s at %s is not reachable: %w", name, p.WSURL, err)
	}
	defer c.Close()
	if err := c.Ping(dctx); err != nil {
		return fmt.Errorf("%s answered but failed its ping: %w", name, err)
	}
	fmt.Fprintf(env.Out, "%s %s reachable in %dms\n", name, p.WSURL, time.Since(start).Milliseconds())
	return nil
}
