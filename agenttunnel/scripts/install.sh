#!/bin/sh
# Installs AgentTunnel from a GitHub release.
#
# On macOS this installs AgentTunnel.app into ~/Applications (so it appears in
# Spotlight/Launchpad with its icon) and links agenttunnel-desktop into
# ~/.local/bin. Every platform gets the atd daemon and the agenttunnel CLI.
#
# Usage:
#   curl -fsSL https://github.com/agenttunnel/AgentTunnel/releases/latest/download/install-agenttunnel-go.sh | sh
#
# Run from a terminal (curl | sh included, answers come from /dev/tty) this is a
# guided setup: it asks about the macOS app, the always-on service and PATH,
# confirms before changing anything, then offers to open the app. Pass -y/--yes
# to accept every default without asking. Without a terminal, under CI, or in an
# agent session it asks nothing and leaves shell config alone.
#
# Install also registers atd as an always-on service (launchd, systemd --user,
# or Task Scheduler) through `agenttunnel daemon install`. Re-running the install
# updates in place and restarts that service so it runs the new atd.
#
# The Option+T launcher belongs to that always-on daemon: it owns the shortcut
# and starts the app for one press when it is not running (macOS and GNOME/X11;
# see internal/hotkey). No login item is needed. To keep the shortcut, keep the
# service: `agenttunnel daemon uninstall` gives Option+T back to the desktop app,
# which answers it only while it runs.
#
# To uninstall, pass --uninstall. It stops and removes the service, then removes
# the binaries and the macOS app, but keeps ~/.agenttunnel (threads and
# settings):
#   curl -fsSL https://github.com/agenttunnel/AgentTunnel/releases/latest/download/install-agenttunnel-go.sh | sh -s -- --uninstall
#
# Environment:
#   AGENTTUNNEL_VERSION      Release tag to install (default: latest).
#   AGENTTUNNEL_INSTALL_DIR  CLI directory (default: ~/.local/bin).
#   AGENTTUNNEL_APP_DIR      macOS app directory (default: ~/Applications).
#   AGENTTUNNEL_REPO         GitHub repository (default: agenttunnel/AgentTunnel).
#   AGENTTUNNEL_BASE_URL     Override the release download base URL.
#   AGENTTUNNEL_NO_SERVICE   Set to 1 to skip registering the always-on service.
#   AGENTTUNNEL_NONINTERACTIVE  Set to 1 to never prompt.
#   AGENTTUNNEL_TTY          Where answers are read from (default: /dev/tty).
set -eu

# The pre-hotkey login item. Install removes it so two processes never fight
# over the combination; the names stay so --uninstall still cleans up an old one.
launcher_label="com.agenttunnel.launcher"
launcher_plist="${HOME:-/tmp}/Library/LaunchAgents/${launcher_label}.plist"
launcher_desktop="${XDG_CONFIG_HOME:-${HOME:-/tmp}/.config}/autostart/agenttunnel-launcher.desktop"

repo="${AGENTTUNNEL_REPO:-agenttunnel/AgentTunnel}"
version="${AGENTTUNNEL_VERSION:-latest}"
install_dir="${AGENTTUNNEL_INSTALL_DIR:-${HOME:-/tmp}/.local/bin}"
app_dir="${AGENTTUNNEL_APP_DIR:-${HOME:-/tmp}/Applications}"

# Marks the PATH line setup adds to a shell config, so it can be found again.
path_marker="# added by the AgentTunnel installer"

mode=install
assume_yes=0
for arg in "$@"; do
  case "$arg" in
    --uninstall) mode=uninstall ;;
    -y | --yes) assume_yes=1 ;;
    -h | --help)
      echo "usage: install.sh [--yes] [--uninstall]"
      exit 0
      ;;
    *)
      echo "install: unknown option: $arg" >&2
      exit 2
      ;;
  esac
done

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  MINGW* | MSYS* | CYGWIN*) os=windows ;;
  *)
    echo "install: unsupported operating system: $(uname -s)" >&2
    exit 1
    ;;
esac

# uninstall removes the files install puts on disk. It leaves the state
# directory (~/.agenttunnel) alone: threads and settings live there.
uninstall() {
  echo "uninstall: quit AgentTunnel and any running atd first; deleting files does not stop them."
  failed=0

  # Remove the always-on service while its binaries still exist, so launchd,
  # systemd, or Task Scheduler never relaunches a missing atd. If that fails,
  # keep the binaries: the service still points at them and uninstall can rerun.
  cli="$install_dir/agenttunnel"
  [ -f "$cli" ] || cli="$install_dir/agenttunnel.exe"
  if [ -x "$cli" ]; then
    svc_status=0
    svc_out="$("$cli" daemon uninstall 2>&1)" || svc_status=$?
    # Exit 2 is a usage error: a CLI from before `daemon uninstall` existed never
    # registered a service, so there is nothing to remove and its output is noise.
    if [ "$svc_status" -eq 2 ]; then
      :
    elif [ "$svc_status" -ne 0 ]; then
      printf '%s\n' "$svc_out" >&2
      echo "uninstall: cannot remove the always-on service; binaries were kept. Fix the error above and run uninstall again." >&2
      return 1
    else
      printf '%s\n' "$svc_out"
    fi
  fi

  # Then the login item, so nothing starts the app while it is being removed.
  if [ "$os" = "darwin" ] && [ -f "$launcher_plist" ]; then
    launchctl bootout "gui/$(id -u)/${launcher_label}" 2>/dev/null || true
  fi
  for item in "$launcher_plist" "$launcher_desktop"; do
    if [ -f "$item" ]; then
      if rm -f "$item"; then
        echo "uninstall: removed the Option+T login item $item"
      else
        echo "uninstall: cannot remove $item" >&2
        failed=1
      fi
    fi
  done

  if [ "$os" = "darwin" ]; then
    for dir in "$app_dir" /Applications; do
      # Skip the fallback when the user pointed the installer elsewhere.
      if [ "$dir" = "/Applications" ] && [ -n "${AGENTTUNNEL_APP_DIR:-}" ]; then
        continue
      fi
      bundle="$dir/AgentTunnel.app"
      # Only remove a bundle that holds our desktop binary, never any app with a similar name.
      if [ -x "$bundle/Contents/MacOS/agenttunnel-desktop" ]; then
        if rm -rf "$bundle" 2>/dev/null; then
          echo "uninstall: removed $bundle"
        else
          echo "uninstall: cannot remove $bundle; try: sudo rm -rf \"$bundle\"" >&2
          failed=1
        fi
      fi
    done
  fi

  for name in atd agenttunnel agenttunnel-desktop; do
    for candidate in "$name" "$name.exe"; do
      target="$install_dir/$candidate"
      # -L catches the agenttunnel-desktop symlink into the app bundle; rm -f removes the link only.
      if [ -e "$target" ] || [ -L "$target" ]; then
        if rm -f "$target"; then
          echo "uninstall: removed $target"
        else
          echo "uninstall: cannot remove $target" >&2
          failed=1
        fi
      fi
    done
  done

  if [ "$failed" -ne 0 ]; then
    return 1
  fi
  # The line stays: other tools may live in the same directory.
  for rc in "${ZDOTDIR:-${HOME:-/tmp}}/.zshrc" "${HOME:-/tmp}/.bashrc" "${HOME:-/tmp}/.bash_profile" \
    "${HOME:-/tmp}/.profile" "${XDG_CONFIG_HOME:-${HOME:-/tmp}/.config}/fish/conf.d/agenttunnel.fish"; do
    if [ -f "$rc" ] && grep -qF "$path_marker" "$rc"; then
      echo "uninstall: left the PATH line in $rc; delete it if nothing else needs it."
    fi
  done
  echo "uninstall: AgentTunnel is removed. Threads and settings were kept in ${HOME:-/tmp}/.agenttunnel."
  echo "uninstall: to delete them too (this cannot be undone): rm -rf \"${HOME:-/tmp}/.agenttunnel\""
}

if [ "$mode" = uninstall ]; then
  uninstall
  exit $?
fi

case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *)
    echo "install: unsupported architecture: $(uname -m)" >&2
    exit 1
    ;;
esac

for tool in curl tar; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    echo "install: ${tool} is required; install it and run this again" >&2
    exit 1
  fi
done

interactive=0
if [ "$assume_yes" -eq 0 ] && [ "${AGENTTUNNEL_NONINTERACTIVE:-}" != 1 ] &&
  [ -z "${CI:-}" ] && [ -z "${AT_AGENT_ID:-}" ]; then
  # Under curl | sh stdin is the script itself, so answers come from the terminal.
  tty="${AGENTTUNNEL_TTY:-}"
  if [ -z "$tty" ] && [ -t 1 ]; then
    tty=/dev/tty
  fi
  if [ -n "$tty" ] && (: <"$tty") 2>/dev/null; then
    exec 3<"$tty"
    interactive=1
  fi
fi

bold="" reset=""
if [ "$interactive" -eq 1 ] && [ -t 1 ] && [ -z "${NO_COLOR:-}" ]; then
  bold="$(printf '\033[1m')"
  reset="$(printf '\033[0m')"
fi

heading() {
  printf '\n%s%s%s\n' "$bold" "$1" "$reset"
}

# confirm asks a yes/no question that defaults to yes. Without a terminal the
# answer is the default.
confirm() {
  [ "$interactive" -eq 1 ] || return 0
  while :; do
    printf '%s [Y/n] ' "$1"
    if ! IFS= read -r answer <&3; then
      printf '\n'
      echo "install: no answer; stopping." >&2
      exit 1
    fi
    case "$answer" in
      "" | y | Y | yes | YES | Yes) return 0 ;;
      n | N | no | NO | No) return 1 ;;
      *) echo "Please answer y or n." ;;
    esac
  done
}

# AgentTunnel drives agent CLIs the user installs and signs in to themselves, so
# say up front what is missing. Nothing here is required to install.
check_prerequisites() {
  heading "Checking your machine"
  found=""
  for harness in claude codex opencode pi commandcode; do
    if command -v "$harness" >/dev/null 2>&1; then
      found="$found $harness"
    fi
  done
  if [ -n "$found" ]; then
    echo "  agent CLIs:$found"
  else
    echo "  no agent CLI found. Install and sign in to at least one before your first thread:"
    echo "  claude (Claude Code), codex, opencode, pi, or commandcode."
  fi
  command -v git >/dev/null 2>&1 || echo "  git is missing: projects need it for worktrees."
  command -v gh >/dev/null 2>&1 || echo "  gh (GitHub CLI) is missing: needed only for pull requests."
  if [ "$os" = linux ]; then
    ldconfig_bin="$(command -v ldconfig || echo /sbin/ldconfig)"
    if [ -x "$ldconfig_bin" ]; then
      libs="$("$ldconfig_bin" -p 2>/dev/null || true)"
      case "$libs" in
        *libgtk-4.so*libwebkitgtk-6.0.so* | *libwebkitgtk-6.0.so*libgtk-4.so*) ;;
        *)
          echo "  the desktop app needs GTK 4 and WebKitGTK 6.0. On Debian or Ubuntu:"
          echo "    sudo apt-get install libgtk-4-1 libwebkitgtk-6.0-4"
          ;;
      esac
    fi
  fi
}

# The shell config that new terminals read, chosen from the login shell.
shell_rc() {
  case "${SHELL:-}" in
    */zsh) echo "${ZDOTDIR:-$HOME}/.zshrc" ;;
    */bash)
      if [ "$os" = darwin ]; then echo "$HOME/.bash_profile"; else echo "$HOME/.bashrc"; fi
      ;;
    */fish) echo "${XDG_CONFIG_HOME:-$HOME/.config}/fish/conf.d/agenttunnel.fish" ;;
    *) echo "$HOME/.profile" ;;
  esac
}

add_to_path() {
  rc="$(shell_rc)"
  case "$rc" in
    *.fish) line="fish_add_path '${install_dir}' ${path_marker}" ;;
    *) line="export PATH='${install_dir}':\"\$PATH\" ${path_marker}" ;;
  esac
  if [ -f "$rc" ] && grep -qF "$line" "$rc"; then
    echo "install: ${rc} already adds ${install_dir} to PATH; open a new terminal"
  elif mkdir -p "$(dirname "$rc")" && printf '\n%s\n' "$line" >>"$rc"; then
    echo "install: added ${install_dir} to PATH in ${rc}; open a new terminal"
  else
    echo "install: warning: cannot write ${rc}; add this line yourself:" >&2
    echo "  $line" >&2
  fi
}

install_app=1
install_service=1
[ "${AGENTTUNNEL_NO_SERVICE:-}" != 1 ] || install_service=0
edit_path=0
case ":${PATH:-}:" in
  *":${install_dir}:"*) ;;
  *)
    # Only with consent (a prompt or --yes), never from an agent session, and
    # only for a directory that can be quoted safely.
    if { [ "$interactive" -eq 1 ] || [ "$assume_yes" -eq 1 ]; } && [ -z "${AT_AGENT_ID:-}" ] && [ -n "${HOME:-}" ]; then
      case "$install_dir" in
        *\'*) ;;
        *) edit_path=1 ;;
      esac
    fi
    ;;
esac

if [ "$interactive" -eq 1 ]; then
  heading "AgentTunnel setup"
  echo "  version:   ${version} (${os}/${arch})"
  echo "  commands:  ${install_dir}"
  if [ -f "$install_dir/atd" ] || [ -f "$install_dir/atd.exe" ]; then
    echo "  An existing install was found; it will be updated. Threads and settings are kept."
  fi
  check_prerequisites

  heading "Choose what to set up"
  # An installed app is always updated, so it never falls behind the daemon.
  if [ "$os" = darwin ] && [ ! -d "$app_dir/AgentTunnel.app" ]; then
    confirm "Install the desktop app into ${app_dir}?" || install_app=0
  fi
  if [ "$install_service" -eq 1 ]; then
    echo "The always-on service starts the daemon at login and restarts it after a crash."
    confirm "Set up the always-on service?" || install_service=0
  fi
  if [ "$edit_path" -eq 1 ]; then
    confirm "Add ${install_dir} to PATH in $(shell_rc)?" || edit_path=0
  fi
  echo
  if ! confirm "Proceed with the install?"; then
    echo "install: cancelled; nothing was changed."
    exit 0
  fi
  heading "Installing"
fi

if [ -n "${AGENTTUNNEL_BASE_URL:-}" ]; then
  base="${AGENTTUNNEL_BASE_URL%/}"
elif [ "$version" = "latest" ]; then
  base="https://github.com/${repo}/releases/latest/download"
else
  base="https://github.com/${repo}/releases/download/${version}"
fi

tmpdir="$(mktemp -d 2>/dev/null || mktemp -d -t agenttunnel)"
trap 'rm -rf "$tmpdir"' EXIT
# A signal must stop the install, not just clean up and carry on.
trap 'exit 130' INT
trap 'exit 143' TERM

# Create the destination before any cp. A dangling ~/.local/bin symlink is the
# usual cause of "cp: ... No such file or directory" here.
if ! mkdir -p "$install_dir"; then
  echo "install: cannot create ${install_dir}" >&2
  echo "install: set AGENTTUNNEL_INSTALL_DIR to a writable directory" >&2
  exit 1
fi

# The desktop app bundle is what gives macOS its Dock/Launchpad icon. Older
# releases only shipped bare binaries, so treat it as best effort and fall back.
app_binary=""
if [ "$os" = "darwin" ] && [ "$install_app" -eq 1 ]; then
  app_asset="AgentTunnel-darwin-${arch}.app.tar.gz"
  echo "install: downloading ${base}/${app_asset}"
  if curl -fsSL "${base}/${app_asset}" -o "$tmpdir/$app_asset"; then
    mkdir -p "$tmpdir/app"
    if tar -xzf "$tmpdir/$app_asset" -C "$tmpdir/app" && [ -d "$tmpdir/app/AgentTunnel.app" ]; then
      if ! mkdir -p "$app_dir"; then
        echo "install: cannot create ${app_dir}" >&2
        echo "install: set AGENTTUNNEL_APP_DIR to a writable directory" >&2
        exit 1
      fi
      rm -rf "$app_dir/AgentTunnel.app.new"
      cp -R "$tmpdir/app/AgentTunnel.app" "$app_dir/AgentTunnel.app.new"
      rm -rf "$app_dir/AgentTunnel.app"
      mv "$app_dir/AgentTunnel.app.new" "$app_dir/AgentTunnel.app"
      xattr -dr com.apple.quarantine "$app_dir/AgentTunnel.app" 2>/dev/null || true
      app_binary="$app_dir/AgentTunnel.app/Contents/MacOS/agenttunnel-desktop"
      echo "install: installed app into ${app_dir}/AgentTunnel.app"
    else
      echo "install: app archive was not a valid bundle; installing the CLI only" >&2
    fi
  else
    echo "install: this release has no macOS app bundle; installing the CLI only" >&2
  fi
fi

asset="agenttunnel-go-${os}-${arch}.tar.gz"
url="${base}/${asset}"
echo "install: downloading ${url}"
if ! curl -fsSL "$url" -o "$tmpdir/$asset"; then
  echo "install: no Go build for ${os}/${arch} at ${url}" >&2
  exit 1
fi

tar -xzf "$tmpdir/$asset" -C "$tmpdir"

installed=0
for name in atd agenttunnel agenttunnel-desktop; do
  for candidate in "$name" "$name.exe"; do
    if [ -f "$tmpdir/$candidate" ]; then
      if [ "$name" = "agenttunnel-desktop" ] && [ -n "$app_binary" ] && [ -x "$app_binary" ]; then
        # Same rule as cp below: an old link or file must not be written through.
        rm -f "$install_dir/agenttunnel-desktop"
        ln -sf "$app_binary" "$install_dir/agenttunnel-desktop"
      else
        # Drop any old link first: cp would write through a symlink into the app bundle.
        rm -f "$install_dir/$candidate"
        cp "$tmpdir/$candidate" "$install_dir/$candidate"
        chmod 0755 "$install_dir/$candidate"
      fi
      installed=1
    fi
  done
done

if [ "$installed" -eq 0 ]; then
  echo "install: archive did not contain atd, agenttunnel, or agenttunnel-desktop" >&2
  exit 1
fi

echo "install: installed into ${install_dir}"

# Register atd as an always-on service after the binaries are in place, so the
# service starts the files it will run. daemon install is idempotent: it rewrites
# the unit and restarts the service, so an upgrade runs the new atd.
cli="$install_dir/agenttunnel"
[ -f "$cli" ] || cli="$install_dir/agenttunnel.exe"
if [ "${AGENTTUNNEL_NO_SERVICE:-}" = 1 ]; then
  echo "install: always-on service skipped (AGENTTUNNEL_NO_SERVICE=1)"
elif [ "$install_service" -eq 0 ]; then
  echo "install: always-on service skipped; to set it up later: $cli daemon install"
elif [ -n "${AT_AGENT_ID:-}" ]; then
  # The CLI refuses service changes inside an agent session; registering the service is the user's call.
  echo "install: always-on service skipped: this is an agent session (AT_AGENT_ID is set)."
  echo "install: to register it, run from your own shell: $cli daemon install"
elif [ ! -x "$cli" ]; then
  echo "install: this release has no agenttunnel CLI, so the always-on service was not registered" >&2
else
  # Registration is optional: headless Linux, containers and WSL have no systemd --user session.
  # The binaries are already installed, so a failure warns and the install still succeeds.
  if ! "$cli" daemon install </dev/null; then
    echo "install: warning: cannot register the always-on service; the binaries are installed and atd still runs on demand." >&2
    echo "install: fix the error above and run: $cli daemon install" >&2
    echo "install: or rerun with AGENTTUNNEL_NO_SERVICE=1 to skip the service." >&2
  fi
fi

# The always-on daemon owns the Option+T shortcut (internal/hotkey) and starts
# the desktop app for a single press when it is not running, so no login item is
# needed. Remove one an older install left behind: a resident app holding the
# combination is exactly what this feature replaces, and two owners would make
# the shortcut unreliable.
remove_old_launcher_item() {
  if [ "$os" = "darwin" ] && [ -f "$launcher_plist" ]; then
    launchctl bootout "gui/$(id -u)/${launcher_label}" 2>/dev/null || true
    rm -f "$launcher_plist" && echo "install: removed the old Option+T login item ${launcher_plist}"
  fi
  if [ -f "$launcher_desktop" ]; then
    rm -f "$launcher_desktop" && echo "install: removed the old Alt+T autostart entry ${launcher_desktop}"
  fi
}
if [ -n "${AT_AGENT_ID:-}" ]; then
  # Removing a login item changes what starts at the user's login: their call.
  echo "install: the old Option+T login item was left in place: this is an agent session (AT_AGENT_ID is set)."
  echo "install: rerun the installer from your own shell to remove it."
else
  remove_old_launcher_item
fi

if [ "$os" = "darwin" ] && [ -n "$app_binary" ]; then
  echo "install: launch AgentTunnel from ${app_dir}/AgentTunnel.app"
fi
case ":${PATH:-}:" in
  *":${install_dir}:"*) ;;
  *)
    if [ "$edit_path" -eq 1 ]; then
      add_to_path
    else
      echo "install: add ${install_dir} to PATH, for example:"
      echo "  export PATH=\"${install_dir}:\$PATH\""
    fi
    ;;
esac

if [ "$interactive" -eq 1 ]; then
  heading "Next steps"
  echo "  1. Sign in to your agent CLI (for example, run: claude)"
  echo "  2. Open a project: agenttunnel desktop <project-dir>"
  echo "     or work in the terminal: agenttunnel tui"
  if [ "$os" = darwin ] && [ -n "$app_binary" ]; then
    echo
    if confirm "Open AgentTunnel now?"; then
      open "$app_dir/AgentTunnel.app" || echo "install: warning: cannot open the app; open it from ${app_dir}" >&2
    fi
  fi
fi
