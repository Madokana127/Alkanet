#!/usr/bin/env bash
# Install Alkanet on Linux, macOS, or WSL.
# Git Bash and MSYS on Windows delegate to install.ps1.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PREFIX="${PREFIX:-$HOME/.local}"
PREFIX_SET=0
ADD_PATH=1
UNINSTALL=0

usage() {
  cat <<'EOF'
Usage: ./install.sh [options]

  --prefix DIR   Install to DIR/bin (default: ~/.local)
  --no-path      Leave shell startup files as they are
  --uninstall    Remove aknt and alkanetd; keep configuration
  -h, --help     Show this help

Environment variables:
  PREFIX         Installation prefix, equivalent to --prefix
  ALKANET_PROXY  Upstream proxy; connections are direct by default
EOF
}

die() { printf '✗ %s\n' "$*" >&2; exit 1; }
ok()  { printf '✓ %s\n' "$*"; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --prefix)    PREFIX="${2:?--prefix requires a directory}"; PREFIX_SET=1; shift 2 ;;
    --prefix=*)  PREFIX="${1#*=}"; PREFIX_SET=1; shift ;;
    --no-path)   ADD_PATH=0; shift ;;
    --uninstall) UNINSTALL=1; shift ;;
    -h|--help)   usage; exit 0 ;;
    *) printf 'Unknown option: %s\n\n' "$1" >&2; usage; exit 1 ;;
  esac
done

OS="$(uname -s)"
case "$OS" in
  MINGW*|MSYS*|CYGWIN*)
    command -v powershell.exe >/dev/null 2>&1 || die "powershell.exe not found"
    WIN_ROOT="$(cd "$ROOT" && pwd -W 2>/dev/null || printf '%s' "$ROOT")"
    PS_ARGS=()
    [[ $UNINSTALL -eq 1 ]] && PS_ARGS+=(-Uninstall)
    [[ $ADD_PATH -eq 0 ]] && PS_ARGS+=(-NoPath)
    [[ $PREFIX_SET -eq 1 ]] && PS_ARGS+=(-Prefix "$PREFIX")
    exec powershell.exe -NoProfile -ExecutionPolicy Bypass -File "$WIN_ROOT\\install.ps1" "${PS_ARGS[@]}"
    ;;
  Linux|Darwin) ;;
  *) die "Unsupported platform: $OS (use Linux, macOS, or Git Bash on Windows)" ;;
esac

BIN_DIR="$PREFIX/bin"
CLI_BIN="$BIN_DIR/aknt"
DAEMON_BIN="$BIN_DIR/alkanetd"

if [[ $UNINSTALL -eq 1 ]]; then
  rm -f "$CLI_BIN" "$DAEMON_BIN"
  ok "Removed $CLI_BIN and $DAEMON_BIN. Configuration is still in ~/.config/alkanet."
  exit 0
fi

command -v cargo >/dev/null 2>&1 || die "Rust is required. Install it from https://rustup.rs"
command -v go >/dev/null 2>&1 || die "Go is required. Install it from https://go.dev/dl/"

printf '== Build alkanetd (Rust) and aknt (Go) ==\n'
cd "$ROOT"
if [[ -f Cargo.lock ]]; then
  cargo build --release --locked --bin alkanetd
else
  cargo build --release --bin alkanetd
fi
go build -trimpath -ldflags="-s -w" -o "target/release/aknt" ./cmd/aknt

mkdir -p "$BIN_DIR"
cp -f "target/release/alkanetd" "$DAEMON_BIN"
cp -f "target/release/aknt" "$CLI_BIN"
chmod 755 "$DAEMON_BIN" "$CLI_BIN"
ok "Installed $CLI_BIN and $DAEMON_BIN."

printf '== Initialize configuration ==\n'
"$CLI_BIN" config path >/dev/null

PATH_RC=""
case "$(basename "${SHELL:-bash}")" in
  zsh)  PATH_RC="$HOME/.zshrc" ;;
  fish) PATH_RC="$HOME/.config/fish/config.fish" ;;
  *)    PATH_RC="$HOME/.bashrc" ;;
esac

case ":$PATH:" in
  *":$BIN_DIR:"*) ON_PATH=1 ;;
  *) ON_PATH=0 ;;
esac

if [[ $ADD_PATH -eq 1 && $ON_PATH -eq 0 ]]; then
  mkdir -p "$(dirname "$PATH_RC")"
  touch "$PATH_RC"
  if grep -qF '# >>> alkanet >>>' "$PATH_RC"; then
    ok "$PATH_RC already has an Alkanet PATH entry."
  elif [[ "$PATH_RC" == *config.fish ]]; then
    printf '\n# >>> alkanet >>>\nfish_add_path %s\n# <<< alkanet <<<\n' "$BIN_DIR" >> "$PATH_RC"
    ok "Added $BIN_DIR to PATH in $PATH_RC. Open a new shell to use it."
  else
    printf '\n# >>> alkanet >>>\nexport PATH="%s:$PATH"\n# <<< alkanet <<<\n' "$BIN_DIR" >> "$PATH_RC"
    ok "Added $BIN_DIR to PATH in $PATH_RC. Open a new shell or reload the file to use it."
  fi
elif [[ $ON_PATH -eq 1 ]]; then
  ok "$BIN_DIR is already on PATH."
fi

printf '\n'
ok "Installation complete."
printf 'Get started: aknt help\n'
printf 'Check your setup: aknt status --check\n'
