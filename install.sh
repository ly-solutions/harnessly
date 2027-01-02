#!/bin/sh
# harnessly installer for one machine: the release of its update channel (stable unless asked otherwise) into
# ~/.local/bin, started as a service of this account, listening on 127.0.0.1 only.
#
#   curl -fsSL https://raw.githubusercontent.com/ly-solutions/harnessly/main/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/ly-solutions/harnessly/main/install.sh | sh -s -- --port 8030
#
# It checks the archive against the release's checksums.txt (and its sigstore signature when cosign is installed),
# installs tmux and git with the system's package manager when they are missing, and runs the runtime as a systemd
# user service on Linux, a launchd agent on macOS, or a background process where neither is available. Nothing is
# opened to the network. Where there is no service manager, HARNESSLY_SUPERVISE=1 keeps the runtime running under
# `harnessly supervise` (it is started again when it ends). Run it again to update; --uninstall removes what it installed and keeps your data.
# Closed networks: --ca-file, --proxy, --no-proxy, --mirror, --npm-registry, --pip-index reach every component the service
# starts (SSL_CERT_FILE, NODE_EXTRA_CA_CERTS, HTTPS_PROXY, NO_PROXY ...); --offline DIR installs from a bundle made by
# scripts/make-offline-bundle.sh; --check only checks the machine; HARNESSLY_PREFLIGHT=1 checks before installing.
# To connect machines to a team hub instead, use the installer the hub serves (docs/hub/machine.md).
#
# Nothing runs until main on the last line, so a download that stops half way does nothing.

set -eu

REPO=ly-solutions/harnessly
LABEL=io.github.ly-solutions.harnessly

usage() {
	cat <<'EOF'
harnessly installer

  curl -fsSL https://raw.githubusercontent.com/ly-solutions/harnessly/main/install.sh | sh -s -- [options]

  --version X.Y.Z   install this release (default: the one of the channel)
  --channel NAME    stable (the default: the release the project named stable) or latest (every release); kept for
                    the next runs and for the "new version" notice (or HARNESSLY_CHANNEL; docs/self-host/update-channels.md)
  --port N          the page's port on 127.0.0.1 (default 8022)
  --prefix DIR      where bin/ goes (default ~/.local)
  --no-service      install the programs only, do not start anything
  --no-deps         do not install tmux and git, only check for them
  --no-browser      skip optional browser libraries, Xvfb and fonts (or HARNESSLY_NO_BROWSER=1)
  --disable-telemetry
                    send no anonymous error reports to harnessly's makers, now and after updates (or
                    HARNESSLY_TELEMETRY=off, DO_NOT_TRACK=1; docs/self-host/telemetry.md)
  --archive FILE    install a locally built release archive (trusted input)
  --check           check this machine (system, tools, disk, port, network, CA) and install nothing
  --ca-file FILE    PEM file with your company's CA certificates (downloads and every component trust it)
  --proxy URL       HTTP(S) proxy for downloads and for every component
  --no-proxy LIST   hosts that skip the proxy (127.0.0.1 and localhost are always there)
  --mirror URL      release files from here instead of github.com (same layout: URL/vX.Y.Z/<file>, URL/latest.txt,
                    URL/stable.json for the stable channel)
  --npm-registry URL, --pip-index URL
                    package mirrors the agents' own installs and tools use
  --offline DIR     install from a bundle folder (scripts/make-offline-bundle.sh); no network is used
  --log FILE        journal of the steps (default ~/.local/state/harnessly/install.log; written by --check and
                    HARNESSLY_PREFLIGHT=1)
  --uninstall       stop the service and remove the programs; your data in ~/.harnessly stays
  -h, --help        this text
EOF
}

say() { printf '%s\n' "$*"; }
step() {
	printf '\033[1m==> %s\033[0m\n' "$*"
	jlog step "$*"
}
warn() {
	printf 'harnessly-install: %s\n' "$*" >&2
	jlog warn "$*"
}
die() {
	warn "$*"
	jlog fail "$*"
	exit 1
}
# jlog writes one line to the journal of the steps when it is on (--check, HARNESSLY_PREFLIGHT=1 or --log).
jlog() {
	[ "${JOURNAL:-0}" = 1 ] || return 0
	mkdir -p "$(dirname "$LOG")" 2>/dev/null || return 0
	printf '%s %-5s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$1" "$2" >>"$LOG" 2>/dev/null || true
}
have() { command -v "$1" >/dev/null 2>&1; }

parse_args() {
	VERSION=
	CHANNEL=${HARNESSLY_CHANNEL:-}
	PORT=8022
	PREFIX=${HOME}/.local
	SERVICE=1
	DEPS=1
	UNINSTALL=0
	BROWSER=1
	TELEMETRY_OFF=0
	case ${HARNESSLY_TELEMETRY:-} in off | 0 | false | no | none | disable | disabled) TELEMETRY_OFF=1 ;; esac
	case ${DO_NOT_TRACK:-} in 1 | true | yes) TELEMETRY_OFF=1 ;; esac
	LOCAL_ARCHIVE=
	CHECK=0
	CA_FILE=${HARNESSLY_CA_FILE:-}
	PROXY=${HARNESSLY_PROXY:-${HTTPS_PROXY:-${https_proxy:-}}}
	NO_PROXY_EXTRA=${HARNESSLY_NO_PROXY:-}
	MIRROR=${HARNESSLY_MIRROR:-}
	NPM_REGISTRY=${HARNESSLY_NPM_REGISTRY:-}
	PIP_INDEX=${HARNESSLY_PIP_INDEX:-}
	OFFLINE=${HARNESSLY_OFFLINE:-}
	LOG=${HARNESSLY_INSTALL_LOG:-}
	PREFLIGHT=${HARNESSLY_PREFLIGHT:-0}
	while [ $# -gt 0 ]; do
		case $1 in
		--*=*)
			_k=${1%%=*}
			_v=${1#*=}
			shift
			set -- "$_k" "$_v" "$@"
			continue
			;;
		--version | --channel | --port | --prefix | --archive | --ca-file | --proxy | --no-proxy | --mirror | --npm-registry | --pip-index | --offline | --log)
			[ $# -ge 2 ] || die "$1 needs a value"
			case $1 in
			--ca-file) CA_FILE=$2 ;;
			--proxy) PROXY=$2 ;;
			--no-proxy) NO_PROXY_EXTRA=$2 ;;
			--mirror) MIRROR=${2%/} ;;
			--npm-registry) NPM_REGISTRY=$2 ;;
			--pip-index) PIP_INDEX=$2 ;;
			--offline) OFFLINE=$2 ;;
			--log) LOG=$2 ;;
			--version) VERSION=${2#v} ;;
			--channel) CHANNEL=$2 ;;
			--port) PORT=$2 ;;
			--prefix) PREFIX=$2 ;;
			--archive) LOCAL_ARCHIVE=$2 ;;
			esac
			shift
			;;
		--check) CHECK=1 ;;
		--no-service) SERVICE=0 ;;
		--no-deps) DEPS=0 ;;
		--no-browser) BROWSER=0 ;;
		--disable-telemetry | --no-telemetry) TELEMETRY_OFF=1 ;;
		--uninstall) UNINSTALL=1 ;;
		-h | --help)
			usage
			exit 0
			;;
		*)
			usage >&2
			die "unknown argument: $1"
			;;
		esac
		shift
	done
	case $PORT in '' | *[!0-9]*) die "--port must be a number, got: $PORT" ;; esac
	case $CHANNEL in '' | stable | latest) ;; *) die "--channel is stable or latest, got: $CHANNEL" ;; esac
	[ "$PORT" -ge 1 ] && [ "$PORT" -le 65535 ] || die "--port must be between 1 and 65535"
	PORT=$(printf '%s' "$PORT" | sed 's/^0*//')
	[ -n "$PREFIX" ] || die "--prefix needs a directory"
	case $PREFIX in /*) ;; *) PREFIX=$PWD/$PREFIX ;; esac
	BIN=$PREFIX/bin
	URL=http://127.0.0.1:$PORT
}

# --- the network: CA, proxy, mirror ----------------------------------------------------------------------------

# net_setup exports the company's CA and proxy for this script and checks the files named. What is set here is also
# written to the service's environment (write_net_block), so every component the service starts uses the same.
net_setup() {
	if [ -n "$CA_FILE" ]; then
		[ -r "$CA_FILE" ] || die "--ca-file $CA_FILE is not a readable file"
		grep -q 'BEGIN CERTIFICATE' "$CA_FILE" || die "--ca-file $CA_FILE has no PEM certificate in it"
		case $CA_FILE in /*) ;; *) CA_FILE=$(cd "$(dirname "$CA_FILE")" && pwd)/$(basename "$CA_FILE") ;; esac
		export SSL_CERT_FILE="$CA_FILE" NODE_EXTRA_CA_CERTS="$CA_FILE" CURL_CA_BUNDLE="$CA_FILE" GIT_SSL_CAINFO="$CA_FILE" REQUESTS_CA_BUNDLE="$CA_FILE"
	fi
	if [ -n "$PROXY" ]; then
		export HTTPS_PROXY="$PROXY" HTTP_PROXY="$PROXY" https_proxy="$PROXY" http_proxy="$PROXY"
	fi
	NO_PROXY_ALL=127.0.0.1,localhost,::1
	[ -z "${NO_PROXY:-}" ] || NO_PROXY_ALL=$NO_PROXY_ALL,$NO_PROXY
	[ -z "$NO_PROXY_EXTRA" ] || NO_PROXY_ALL=$NO_PROXY_ALL,$NO_PROXY_EXTRA
	export NO_PROXY="$NO_PROXY_ALL" no_proxy="$NO_PROXY_ALL"
	[ -z "$NPM_REGISTRY" ] || export npm_config_registry="$NPM_REGISTRY"
	[ -z "$PIP_INDEX" ] || export PIP_INDEX_URL="$PIP_INDEX"
}

net_given() {
	[ -n "$CA_FILE$PROXY$NO_PROXY_EXTRA$NPM_REGISTRY$PIP_INDEX" ]
}

# net_lines prints the variables the service gets; empty when nothing was asked for.
net_lines() {
	net_given || return 0
	if [ -n "$CA_FILE" ]; then
		for v in SSL_CERT_FILE NODE_EXTRA_CA_CERTS CURL_CA_BUNDLE GIT_SSL_CAINFO REQUESTS_CA_BUNDLE; do printf '%s=%s\n' "$v" "$CA_FILE"; done
	fi
	if [ -n "$PROXY" ]; then
		for v in HTTPS_PROXY HTTP_PROXY https_proxy http_proxy; do printf '%s=%s\n' "$v" "$PROXY"; done
	fi
	printf 'NO_PROXY=%s\nno_proxy=%s\n' "$NO_PROXY_ALL" "$NO_PROXY_ALL"
	if [ -n "$NPM_REGISTRY" ]; then printf 'npm_config_registry=%s\n' "$NPM_REGISTRY"; fi
	if [ -n "$PIP_INDEX" ]; then printf 'PIP_INDEX_URL=%s\n' "$PIP_INDEX"; fi
	return 0
}

# write_net_block keeps one marked block in the env file, replaced on every run, so running again never doubles it.
write_net_block() {
	net_given || return 0
	mkdir -p "$(dirname "$ENV_FILE")"
	_tmp=$(mktemp "$ENV_FILE.new.XXXXXXXX")
	if [ -f "$ENV_FILE" ]; then
		awk '/^# BEGIN harnessly network/ { skip = 1 } !skip { print } /^# END harnessly network/ { skip = 0 }' "$ENV_FILE" >"$_tmp"
	else
		: >"$_tmp"
	fi
	{
		printf '# BEGIN harnessly network (written by install.sh; change it by running the installer again)\n'
		net_lines | while IFS= read -r line; do
			printf '%s="%s"\n' "${line%%=*}" "$(printf '%s' "${line#*=}" | sed 's/[\\"$`]/\\&/g')"
		done
		printf '# END harnessly network\n'
	} >>"$_tmp"
	chmod 600 "$_tmp"
	mv -f "$_tmp" "$ENV_FILE"
	jlog info "network settings written to $ENV_FILE"
}

# --- checks before installing --------------------------------------------------------------------------------

PF_FAIL=0
pf_ok() {
	printf '  ok    %s\n' "$*"
	jlog ok "$*"
}
pf_info() {
	printf '  info  %s\n' "$*"
	jlog info "$*"
}
pf_warn() {
	printf '  warn  %s\n' "$*"
	jlog warn "$*"
}
pf_fail() {
	printf '  FAIL  %s\n' "$*"
	jlog fail "$*"
	PF_FAIL=1
}

port_answers() {
	# A TCP peer may close immediately or speak something other than HTTP.
	_remote=$(curl -q -s --noproxy '*' -o /dev/null -w '%{remote_port}' --max-time 2 "http://127.0.0.1:$1/" 2>/dev/null) || :
	[ "$_remote" = "$1" ]
}

runtime_healthy() {
	_reply=$(curl -q -fsS --noproxy '*' --max-time 2 -w '\n%{http_code}' "$URL/api/health" 2>/dev/null) || return 1
	[ "$(printf '%s\n' "$_reply" | tail -n 1)" = 200 ] || return 1
	# The runtime serializes app and version first (internal/machines).
	_app=$(printf '%s\n' "$_reply" | sed -n '1s/^{"app":"\([^"]*\)","version":.*/\1/p')
	[ "$_app" = "${HEALTH_APP:-harnessly}" ] || return 1
	_version=$(printf '%s\n' "$_reply" | sed -n '1s/^{"app":"[^"]*","version":"\([^"]*\)",.*}$/\1/p')
	[ -n "$_version" ] || return 1
	[ -z "${1:-}" ] || [ "${_version#v}" = "$1" ]
}

managed_runtime() {
	if [ "$OS" = darwin ]; then
		[ -f "$PLIST" ] && launchctl print "gui/$(id -u)/$LABEL" >/dev/null 2>&1
	elif user_systemd_works; then
		[ -f "$UNIT_DIR/harnessly.service" ] && systemctl --user is-active --quiet harnessly
	else
		background_pid >/dev/null
	fi
}

preflight() {
	step "Checking this machine"
	pf_ok "system: $OS/$ARCH"
	for c in curl tar; do
		if have "$c"; then pf_ok "$c is installed"; else pf_fail "$c is needed"; fi
	done
	if have sha256sum || have shasum; then pf_ok "sha256 tool is installed"; else pf_fail "sha256sum or shasum is needed"; fi
	for c in tmux git; do
		if have "$c"; then
			pf_ok "$c is installed"
		elif [ -n "$OFFLINE" ] || [ "$DEPS" = 0 ]; then
			pf_fail "$c is missing and will not be installed here: install it first"
		else
			pf_warn "$c is missing: it will be installed with the system's package manager"
		fi
	done
	_dir=$PREFIX
	while [ ! -d "$_dir" ] && [ "$_dir" != / ]; do _dir=$(dirname "$_dir"); done
	_free=$(df -Pk "$_dir" 2>/dev/null | awk 'NR == 2 { print int($4 / 1024) }')
	if [ -n "$_free" ] && [ "$_free" -lt 200 ]; then
		pf_fail "only $_free MB free where $PREFIX goes; 200 MB are needed"
	elif [ -n "$_free" ]; then
		pf_ok "disk: $_free MB free"
	fi
	if [ "$SERVICE" = 1 ]; then
		if port_answers "$PORT"; then
			if managed_runtime && runtime_healthy; then
				pf_ok "port $PORT: harnessly answers there already; it will be updated in place"
			else
				pf_fail "port $PORT is taken by something else: give another with --port"
			fi
		else
			pf_ok "port $PORT is free"
		fi
		if [ "$OS" = darwin ]; then
			pf_info "service: launchd agent"
		elif user_systemd_works; then
			pf_info "service: systemd user service"
		elif [ "${HARNESSLY_SUPERVISE:-0}" = 1 ]; then
			pf_info "service: no systemd here; a background process under 'harnessly supervise'"
		else
			pf_info "service: no systemd here; a background process (set HARNESSLY_SUPERVISE=1 to keep it running)"
		fi
	fi
	if [ -n "$CA_FILE" ]; then pf_ok "CA file: $CA_FILE (SSL_CERT_FILE, NODE_EXTRA_CA_CERTS and others)"; fi
	if [ -n "$PROXY" ]; then pf_ok "proxy: $PROXY (NO_PROXY: $NO_PROXY_ALL)"; fi
	if [ -n "$OFFLINE" ]; then
		if ls "$OFFLINE"/harnessly_*_"${OS}_${ARCH}".tar.gz >/dev/null 2>&1; then
			pf_ok "offline bundle: $OFFLINE has a build for $OS/$ARCH"
		else
			pf_fail "offline bundle: no harnessly_*_${OS}_${ARCH}.tar.gz in $OFFLINE"
		fi
	else
		_base=${MIRROR:-https://github.com}
		_rc=0
		curl -sS -o /dev/null -I --max-time 20 "$_base" 2>"${TMPDIR:-/tmp}/harnessly-pf.$$" || _rc=$?
		case $_rc in
		0) pf_ok "network: $_base answers" ;;
		60 | 35 | 51 | 58 | 77) pf_fail "network: $_base is not trusted (TLS, curl $_rc): give your company's CA with --ca-file" ;;
		5 | 6 | 7 | 28) pf_fail "network: $_base is not reachable (curl $_rc): give --proxy or --mirror, or install with --offline" ;;
		*) pf_warn "network: $_base answered with an error (curl $_rc): $(tr '\n' ' ' <"${TMPDIR:-/tmp}/harnessly-pf.$$")" ;;
		esac
		rm -f "${TMPDIR:-/tmp}/harnessly-pf.$$"
	fi
	if have docker && docker info >/dev/null 2>&1; then
		pf_info "docker: a daemon answers (agents can use it)"
	elif have docker; then
		pf_info "docker: the command is here, no daemon answers for this account"
	fi
	[ "$PF_FAIL" = 0 ] || die "the machine is not ready (see FAIL above); nothing was installed"
	say "    ready"
}

detect_platform() {
	case $(uname -s) in
	Linux) OS=linux ;;
	Darwin) OS=darwin ;;
	*) die "harnessly runs on Linux and macOS; this is $(uname -s). On Windows, use WSL 2." ;;
	esac
	case $(uname -m) in
	x86_64 | amd64) ARCH=amd64 ;;
	aarch64 | arm64) ARCH=arm64 ;;
	*) die "there is no release for $(uname -m); build from source: https://github.com/$REPO#from-source" ;;
	esac
}

# as_root runs a command as root: directly when we are root, through sudo otherwise.
as_root() {
	if [ "$(id -u)" = 0 ]; then
		"$@"
	elif have sudo; then
		sudo "$@"
	else
		return 1
	fi
}

install_packages() {
	if [ "$OS" = darwin ]; then
		have brew || return 1
		brew install "$@"
	elif have apt-get; then
		as_root env DEBIAN_FRONTEND=noninteractive apt-get update -qq &&
			as_root env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq "$@" >/dev/null
	elif have dnf; then
		as_root dnf install -y -q "$@" >/dev/null
	elif have yum; then
		as_root yum install -y -q "$@" >/dev/null
	elif have apk; then
		as_root apk add -q "$@"
	elif have pacman; then
		as_root pacman -S --noconfirm --needed "$@"
	elif have zypper; then
		as_root zypper -q install -y "$@"
	else
		return 1
	fi
}

ensure_deps() {
	have curl || die "curl is needed"
	have tar || die "tar is needed"
	missing=
	for c in tmux git; do have "$c" || missing="$missing $c"; done
	[ -n "$missing" ] || return 0
	if [ -n "$OFFLINE" ]; then
		die "harnessly needs$missing, and with --offline nothing is downloaded: install it and run this again"
	fi
	if [ "$DEPS" = 1 ]; then
		step "Installing$missing"
		# shellcheck disable=SC2086 # the list is words on purpose
		install_packages $missing || die "could not install$missing; install it and run this again"
	else
		die "harnessly needs$missing; install it and run this again"
	fi
}

# Keep browser privilege escalation optional, including when curl pipes the installer into sh.
browser_has_tty() { ( : </dev/tty ) 2>/dev/null; }
browser_noninteractive_root() {
	if [ "$(id -u)" = 0 ]; then "$@"; else have sudo && sudo -n "$@"; fi
}

browser_system_chrome() {
	for browser in google-chrome google-chrome-stable chromium chromium-browser; do
		browser_path=$(command -v "$browser" 2>/dev/null) || continue
		case "$browser_path" in /snap/*) continue ;; esac
		# Ubuntu's transitional package installs a shell wrapper, not a native browser.
		if head -c 4096 "$browser_path" | grep -Eq '/snap/bin/chromium|exec snap run chromium'; then continue; fi
		return 0
	done
	return 1
}

browser_libraries_present() {
	if have ldconfig; then
		library_cache=$(ldconfig -p 2>/dev/null) || return 1
	else
		library_cache=$(/sbin/ldconfig -p 2>/dev/null) || return 1
	fi
	for library in libnss3 libnspr4 libatk-1.0 libatk-bridge-2.0 libatspi libcups libdrm libxkbcommon \
		libX11 libXcomposite libXdamage libXext libXfixes libXrandr libgbm libasound libpango-1.0 libcairo \
		libdbus-1 libxcb libexpat libglib-2.0 libgio-2.0 libgobject-2.0 libudev; do
		printf '%s\n' "$library_cache" | grep -F "$library.so" >/dev/null || return 1
	done
}

browser_data_dir() {
	# Match the runtime default and the environment file used by its service. The file is in systemd's format,
	# not shell, so it is read, never sourced: a value like `pa ss` or `a&b` must not run anything.
	data_value=
	if [ -f "$ENV_FILE" ]; then
		data_value=$(sed -n 's/^[[:space:]]*\(export[[:space:]][[:space:]]*\)\{0,1\}AGENT_DATA_DIR=//p' "$ENV_FILE" | tail -n 1)
		case "$data_value" in
		\"*\") data_value=${data_value#\"} && data_value=${data_value%\"} && data_value=$(printf '%s' "$data_value" | sed 's/\\\(.\)/\1/g') ;;
		\'*\') data_value=${data_value#\'} && data_value=${data_value%\'} ;;
		esac
	fi
	[ -n "$data_value" ] || data_value=${AGENT_DATA_DIR:-$HOME/.harnessly}
	case "$data_value" in /*) ;; *) data_value=$HOME/$data_value ;; esac
	printf '%s\n' "$data_value"
}

browser_restricted() { [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null)" = 1 ]; }
browser_quote() { printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\"'\\\"'/g")"; }

browser_profile() {
	browser_abi=
	for abi in 5.0 4.0; do
		if [ -f "/etc/apparmor.d/abi/$abi" ]; then browser_abi=$abi; break; fi
	done
	[ -n "$browser_abi" ] || { warn "AppArmor ABI 4.0 or 5.0 is required; update AppArmor outside harnessly."; return 1; }
	data=$(browser_data_dir)
	case "$data" in /*) ;; *) data="$HOME/$data" ;; esac
	if have realpath; then data=$(realpath -m -- "$data") || return 1; fi
	# Quote literal path metacharacters before adding the intentional version wildcard.
	data=$(printf '%s' "$data" | sed 's/[][\\"*?{}]/\\&/g')
	browser_platform=linux64
	[ "${ARCH:-amd64}" != arm64 ] || browser_platform=linux-arm64
	cat <<EOF
# Managed by harnessly's installer; the version wildcard survives Chrome updates.
abi <abi/$browser_abi>,
include <tunables/global>
profile harnessly-browser "$data/agent-browser/chrome/*/chrome-$browser_platform/chrome" flags=(unconfined) {
  userns,
}
EOF
}

ensure_browser() {
	[ "$BROWSER" = 1 ] && [ "${HARNESSLY_NO_BROWSER:-0}" != 1 ] && [ "$OS" = linux ] || return 0
	browser_native=0
	if browser_system_chrome; then browser_native=1; fi
	browser_script=
	if ! have Xvfb || { [ "$browser_native" = 0 ] && ! browser_libraries_present; }; then
		if have apt-get; then
			suffix=
			distro=$(sed -n 's/^ID=//p' /etc/os-release | tr -d '"')
			release=$(sed -n 's/^VERSION_ID=//p' /etc/os-release | tr -d '"')
			case "$distro:$release" in ubuntu:2[4-9].* | debian:1[3-9]) suffix=t64 ;; esac
			packages="xvfb fonts-liberation fonts-noto-color-emoji libnss3 libnspr4 libatk1.0-0$suffix"
			packages="$packages libatk-bridge2.0-0$suffix libatspi2.0-0$suffix libcups2$suffix libdrm2 libxkbcommon0"
			packages="$packages libxcomposite1 libxdamage1 libxfixes3 libxrandr2 libgbm1 libasound2$suffix"
			packages="$packages libpango-1.0-0 libcairo2 libudev1 libx11-6 libxext6 libdbus-1-3 libxcb1 libexpat1"
			packages="$packages libglib2.0-0$suffix"
			browser_script="apt-get update -qq && env DEBIAN_FRONTEND=noninteractive apt-get install -y $packages"
		elif have dnf; then
			browser_script="dnf install -y chromium xorg-x11-server-Xvfb liberation-fonts google-noto-color-emoji-fonts"
		elif have apk; then
			browser_script="apk add chromium xvfb font-liberation font-noto-emoji"
		elif have pacman; then
			browser_script="pacman -S --noconfirm --needed chromium xorg-server-xvfb ttf-liberation noto-fonts-emoji"
		else
			warn "Install Chromium, Xvfb and fonts with your package manager; without Xvfb the browser uses headless mode."
		fi
	fi
	if [ "$browser_native" = 0 ] && browser_restricted; then
		if profile=$(browser_profile); then
			if [ "$(cat /etc/apparmor.d/harnessly-browser 2>/dev/null)" != "$profile" ]; then
				[ -z "$browser_script" ] || browser_script="$browser_script && "
				# Publish the file only after loading succeeds, so a failed attempt can be retried.
				browser_script="$browser_script""profile_file=\$(mktemp /etc/apparmor.d/.harnessly-browser.XXXXXX) &&
trap 'rm -f \"\$profile_file\"' EXIT &&
printf '%s\\n' $(browser_quote "$profile") > \"\$profile_file\" &&
chmod 644 \"\$profile_file\" && apparmor_parser -r \"\$profile_file\" &&
mv \"\$profile_file\" /etc/apparmor.d/harnessly-browser"
			fi
		fi
	fi
	[ -n "$browser_script" ] || return 0
	step "Preparing browser libraries, Xvfb, fonts and sandbox access where needed"
	if ! browser_noninteractive_root sh -c "$browser_script"; then
		if browser_has_tty; then
			say "    These dependencies let Chrome render pages safely. Administrator password is needed once."
			if as_root sh -c "$browser_script"; then return 0; fi
		fi
		warn "Browser setup is incomplete. Run outside harnessly (normal SSH or local terminal):"
		warn "Processes in harnessly use NoNewPrivileges and cannot use sudo."
		warn "sudo sh -c $(browser_quote "$browser_script")"
	fi
	return 0
}

remove_browser_profile() {
	[ "$OS" = linux ] && [ -f /etc/apparmor.d/harnessly-browser ] || return 0
	remove_command='apparmor_parser -R /etc/apparmor.d/harnessly-browser && rm -f /etc/apparmor.d/harnessly-browser'
	if ! browser_noninteractive_root sh -c "$remove_command"; then
		warn "Remove the browser profile outside harnessly (normal SSH or local terminal):"
		warn "sudo sh -c $(browser_quote "$remove_command")"
	fi
}

# Verify both ownership and the command before trusting a stale host.pid.
stop_browser_hosts() {
	# Enumerate this user's hosts so custom data roots also stop, without trusting unrelated PID files.
	ps -u "$(id -u)" -o pid= -o args= | while read -r host_pid command; do
		case "$command" in *" browser-host --profile "*" --socket "*) ;; *) continue ;; esac
		profile=${command#* browser-host --profile }
		profile=${profile% --socket *}
		pid_file=$profile/host.pid
		[ -f "$pid_file" ] || continue
		recorded=$(cat "$pid_file")
		[ "$recorded" = "$host_pid" ] || continue
		case $host_pid in '' | *[!0-9]*) continue ;; esac
		[ "$host_pid" -gt 1 ] || continue
		kill -TERM "$host_pid" 2>/dev/null || true
	done
}

# resolve_channel settles the update channel: --channel or HARNESSLY_CHANNEL, else RUNTIME_UPDATE_CHANNEL given to this
# run, else what an earlier run kept in the env file, else stable.
resolve_channel() {
	[ -n "$CHANNEL" ] || CHANNEL=${RUNTIME_UPDATE_CHANNEL:-}
	if [ -z "$CHANNEL" ] && [ -f "$ENV_FILE" ]; then
		CHANNEL=$(sed -n 's/^[[:space:]]*\(export[[:space:]]\{1,\}\)\{0,1\}RUNTIME_UPDATE_CHANNEL="\{0,1\}\([a-z]*\)"\{0,1\}[[:space:]]*$/\2/p' "$ENV_FILE" | tail -n 1)
	fi
	case $CHANNEL in
	latest) ;;
	*) CHANNEL=stable ;;
	esac
}

# installed_version prints X.Y.Z of the harnessly already in $BIN, or nothing (none there, or a build from source).
installed_version() {
	[ -x "$BIN/harnessly" ] || return 0
	_v=$("$BIN/harnessly" version 2>/dev/null | sed -n 's/^harnessly v\{0,1\}\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)$/\1/p') || true
	printf '%s' "$_v"
}

# version_newer says whether $1 is a newer X.Y.Z than $2.
version_newer() {
	[ "$1" != "$2" ] && [ "$(printf '%s\n%s\n' "$1" "$2" | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)" = "$1" ]
}

# stable_version reads the stable pointer (stable.json: {"version": "X.Y.Z", ...}) and prints its version, or nothing
# when the source of releases has no pointer (404). Other errors must not switch a stable install to latest.
stable_version() {
	_url=https://github.com/$REPO/releases/download/channels/stable.json
	[ -z "$MIRROR" ] || _url=$MIRROR/stable.json
	_body=$(curl -fsSL -w '%{http_code}' "$_url") || {
		_rc=$?
		if [ "$_rc" = 22 ] && [ "$_body" = 404 ]; then return 0; fi
		die "could not read $_url (curl $_rc)"
	}
	_v=$(printf '%s' "$_body" | tr -d '\r\n' | sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"v\{0,1\}\([0-9][0-9]*\.[0-9][0-9]*\.[0-9][0-9]*\)".*/\1/p')
	[ -n "$_v" ] || die "invalid stable release at $_url"
	printf '%s' "$_v"
}

# latest_version puts the newest published release into VERSION.
latest_version() {
	if [ -n "$MIRROR" ]; then
		VERSION=$(curl -fsSL "$MIRROR/latest.txt") || die "could not read $MIRROR/latest.txt; give --version"
		VERSION=$(printf '%s' "$VERSION" | tr -d 'v \r\n')
		case $VERSION in '' | *[!0-9.]*) die "$MIRROR/latest.txt has no version in it" ;; esac
		return 0
	fi
	# The /releases/latest page redirects to the tag; this needs no API token and no rate limit.
	tag_url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") ||
		die "could not reach github.com"
	VERSION=${tag_url##*/v}
	case $VERSION in '' | *[!0-9.]*) die "could not read the latest version from $tag_url" ;; esac
}

resolve_version() {
	resolve_channel
	if [ -n "$LOCAL_ARCHIVE" ]; then VERSION=${VERSION:-local}; return 0; fi
	[ -z "$VERSION" ] || return 0
	if [ -n "$OFFLINE" ]; then
		# shellcheck disable=SC2012 # the names are ours
		VERSION=$(ls "$OFFLINE"/harnessly_*_"${OS}_${ARCH}".tar.gz 2>/dev/null | sed -n 's|.*/harnessly_\(.*\)_'"${OS}_${ARCH}"'\.tar\.gz|\1|p' | sort -V | tail -n 1)
		[ -n "$VERSION" ] || die "no harnessly_*_${OS}_${ARCH}.tar.gz in $OFFLINE"
		return 0
	fi
	if [ "$CHANNEL" = latest ]; then
		latest_version
		return 0
	fi
	# The stable channel never takes the latest release in silence and never goes back: without a stable release to
	# take, what is installed stays, and the reason is said.
	have_now=$(installed_version)
	stable=$(stable_version) || exit 1
	if [ -z "$stable" ]; then
		if [ -n "$have_now" ]; then
			warn "no stable release is named yet (no stable.json where the releases are): staying on harnessly $have_now. --channel latest follows every release."
			VERSION=$have_now
			return 0
		fi
		warn "no stable release is named yet (no stable.json where the releases are): installing the latest release instead. The stable channel is kept, so later updates wait for a stable release."
		latest_version
		return 0
	fi
	if [ -n "$have_now" ] && version_newer "$have_now" "$stable"; then
		say "harnessly $have_now is installed and the stable release is $stable: staying on $have_now until a newer one is stable."
		VERSION=$have_now
		return 0
	fi
	VERSION=$stable
}

sha256_of() {
	if have sha256sum; then
		sha256sum "$1" | cut -d' ' -f1
	else
		shasum -a 256 "$1" | cut -d' ' -f1
	fi
}

download_and_verify() {
	if [ -n "$LOCAL_ARCHIVE" ]; then
		TMP=$(mktemp -d)
		trap 'rm -rf "$TMP"' EXIT
		tar -xzf "$LOCAL_ARCHIVE" -C "$TMP" || die "could not unpack local archive"
		return 0
	fi
	ARCHIVE=harnessly_${VERSION}_${OS}_${ARCH}.tar.gz
	base=https://github.com/$REPO/releases/download/v$VERSION
	[ -z "$MIRROR" ] || base=$MIRROR/v$VERSION
	TMP=$(mktemp -d)
	trap 'rm -rf "$TMP"' EXIT
	if [ -n "$OFFLINE" ]; then
		step "Using the offline bundle $OFFLINE: harnessly $VERSION for $OS/$ARCH"
		[ -f "$OFFLINE/$ARCHIVE" ] || die "$OFFLINE/$ARCHIVE is not there"
		[ -f "$OFFLINE/checksums.txt" ] || die "$OFFLINE/checksums.txt is not there"
		cp "$OFFLINE/$ARCHIVE" "$OFFLINE/checksums.txt" "$TMP/"
		cp "$OFFLINE/checksums.txt.sigstore.json" "$TMP/" 2>/dev/null || true
	else
		step "Downloading harnessly $VERSION for $OS/$ARCH"
		(
			cd "$TMP" || exit 1
			for file in "$ARCHIVE" checksums.txt checksums.txt.sigstore.json; do
				curl -fsSL --retry 3 -O "$base/$file" || exit 1
			done
		) ||
			die "could not download $base/$ARCHIVE"
	fi
	if have cosign && [ -f "$TMP/checksums.txt.sigstore.json" ]; then
		cosign verify-blob "$TMP/checksums.txt" --bundle "$TMP/checksums.txt.sigstore.json" \
			--certificate-identity "https://github.com/$REPO/.github/workflows/release.yml@refs/tags/v$VERSION" \
			--certificate-oidc-issuer https://token.actions.githubusercontent.com >/dev/null 2>&1 ||
			die "the signature of checksums.txt does not verify"
		say "    signature of checksums.txt: ok (cosign)"
	fi
	want=$(awk -v f="$ARCHIVE" '$2 == f { print $1 }' "$TMP/checksums.txt")
	[ -n "$want" ] || die "$ARCHIVE is not in checksums.txt"
	[ "$(sha256_of "$TMP/$ARCHIVE")" = "$want" ] || die "$ARCHIVE does not match its checksum"
	say "    checksum: ok"
	tar -xzf "$TMP/$ARCHIVE" -C "$TMP"
}

install_programs() {
	step "Installing into $BIN"
	mkdir -p "$BIN"
	# A running runtime keeps its file open; replacing it by rename leaves the running one alone until the restart.
	# Stage on the destination filesystem. Keep originals until all renames succeed.
	stage=$(mktemp -d "$BIN/.install.XXXXXXXX")
	trap 'rm -rf "$TMP" "$stage"' EXIT
	for pair in runtime:harnessly-runtime agent:harnessly-agent harnessly:harnessly; do
		src=${pair%%:*}
		dst=${pair#*:}
		[ -s "$TMP/$src" ] && [ -f "$TMP/$src" ] && [ ! -L "$TMP/$src" ] || die "missing or invalid program: $src"
		[ ! -d "$BIN/$dst" ] || die "$BIN/$dst is a directory"
		cp "$TMP/$src" "$stage/$dst"
		chmod 755 "$stage/$dst"
		if [ -e "$BIN/$dst" ] || [ -L "$BIN/$dst" ]; then
			cp -Pp "$BIN/$dst" "$stage/$dst.old"
		fi
	done
	replaced=
	for dst in harnessly-runtime harnessly-agent harnessly; do
		if ! mv -f "$stage/$dst" "$BIN/$dst"; then
			for prev in $replaced; do
				if [ -e "$stage/$prev.old" ] || [ -L "$stage/$prev.old" ]; then
					mv -f "$stage/$prev.old" "$BIN/$prev" || {
						trap 'rm -rf "$TMP"' EXIT
						die "rollback failed; saved programs in $stage"
					}
				else
					rm -f "$BIN/$prev"
				fi
			done
			die "could not replace $BIN/$dst"
		fi
		replaced="$dst $replaced"
	done
	say "    harnessly-runtime, harnessly-agent, harnessly"
}

# --- the service -----------------------------------------------------------------------------------------------

UNIT_DIR=${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user
ENV_FILE=${XDG_CONFIG_HOME:-$HOME/.config}/harnessly/env
PLIST=$HOME/Library/LaunchAgents/$LABEL.plist
STATE_DIR=${XDG_STATE_HOME:-$HOME/.local/state}/harnessly
PID_FILE=$STATE_DIR/runtime.pid
LOG_FILE=$STATE_DIR/runtime.log

user_systemd_works() {
	[ "$OS" = linux ] && have systemctl && systemctl --user show-environment >/dev/null 2>&1
}

write_env_file() {
	mkdir -p "$(dirname "$ENV_FILE")"
	umask 077
	if [ ! -f "$ENV_FILE" ]; then
		cat >"$ENV_FILE" <<'EOF'
# Environment of the harnessly service; every variable is in docs/configuration.md.
# The page listens on 127.0.0.1 only. To reach it from another computer, use an SSH tunnel or put a TLS proxy in front
# and set INIT_PASSWORD first (docs/deploy.md, "The first visit").
# RUNTIME_WORKSPACE_DIR=
# INIT_PASSWORD=
EOF
	fi
	# Preserve an explicitly supplied data root across later installer runs from another shell.
	if [ -n "${AGENT_DATA_DIR:-}" ] && ! grep -Eq '^[[:space:]]*(export[[:space:]]+)?AGENT_DATA_DIR=' "$ENV_FILE"; then
		data_value=$(printf '%s' "$AGENT_DATA_DIR" | sed 's/[\\"$`]/\\&/g')
		printf '\nAGENT_DATA_DIR="%s"\n' "$data_value" >>"$ENV_FILE"
	fi
	# RUNTIME_* settings given to the installer (RUNTIME_PREVIEW_DOMAIN=... sh install.sh) are kept in the env file:
	# every later start reads them there (the service manager, the supervisor, the restart after an update), not only
	# the first one, which inherited them from this shell.
	given_runtime_env | while IFS= read -r line; do
		set_env_line "${line%%=*}" "${line#*=}"
	done
	# The update channel of this installation: the runtime's "new version" notice and the next run of this script
	# read it here.
	[ -z "${CHANNEL:-}" ] || set_env_line RUNTIME_UPDATE_CHANNEL "$CHANNEL"
	[ "$TELEMETRY_OFF" = 0 ] || set_env_line RUNTIME_TELEMETRY off
	umask 022
}

# given_runtime_env prints the RUNTIME_*=value lines of the installer's environment, but those the service sets itself.
given_runtime_env() {
	env | grep -E '^RUNTIME_[A-Z0-9_]+=' | grep -Ev '^RUNTIME_(GATE_LISTEN|GATE_UPSTREAM|APP_BASE_PATH)=' || true
}

# set_env_line puts KEY="value" into the env file in place of the key's earlier lines.
set_env_line() {
	_tmp=$(mktemp "$ENV_FILE.new.XXXXXXXX")
	grep -Ev "^[[:space:]]*(export[[:space:]]+)?$1=" "$ENV_FILE" >"$_tmp" || [ "$?" = 1 ] || die "cannot read $ENV_FILE"
	printf '%s="%s"\n' "$1" "$(printf '%s' "$2" | sed 's/[\\"$`]/\\&/g')" >>"$_tmp"
	mv "$_tmp" "$ENV_FILE"
}

# env_file_vars prints the RUNTIME_* and network variables the env file sets, for launchd, which reads no env file. The
# file is read in an empty environment: the proxy of the installer's own shell is not the service's.
env_file_vars() {
	[ -f "$ENV_FILE" ] || return 0
	# shellcheck disable=SC2016 # the script is for sh -c to expand
	env -i HOME="$HOME" PATH="$PATH" sh -c 'set -a && . "$1" >/dev/null 2>&1 && env' sh "$ENV_FILE" |
		grep -E '^(RUNTIME_[A-Z0-9_]+|SSL_CERT_FILE|NODE_EXTRA_CA_CERTS|CURL_CA_BUNDLE|GIT_SSL_CAINFO|REQUESTS_CA_BUNDLE|HTTPS?_PROXY|https?_proxy|NO_PROXY|no_proxy|npm_config_registry|PIP_INDEX_URL)=' |
		grep -Ev '^RUNTIME_(GATE_LISTEN|GATE_UPSTREAM|APP_BASE_PATH)=' || true
}

xml_escape() { printf '%s' "$1" | sed 's/&/\&amp;/g; s/</\&lt;/g; s/>/\&gt;/g'; }

systemd_quote() { printf '%s' "$1" | sed 's/[\\"]/\\&/g; s/%/%%/g'; }
# EnvironmentFile= takes the path as is (quotes would become part of it); only % needs escaping there.
systemd_path() { printf '%s' "$1" | sed 's/%/%%/g'; }

start_systemd() {
	mkdir -p "$UNIT_DIR"
	cat >"$UNIT_DIR/harnessly.service" <<EOF
# Written by harnessly's install.sh; run it again to update. Your settings go to $ENV_FILE.
[Unit]
Description=harnessly: terminals and coding agents of %u
Documentation=https://github.com/$REPO/blob/main/docs/deploy.md
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
Environment=RUNTIME_GATE_LISTEN=127.0.0.1:$PORT
Environment=RUNTIME_GATE_UPSTREAM=
Environment=RUNTIME_APP_BASE_PATH=/
Environment="AGENT_DATA_DIR=$(systemd_quote "$(browser_data_dir)")"
Environment="PATH=$(systemd_quote "$BIN:$PATH")"
EnvironmentFile=-$(systemd_path "$ENV_FILE")
WorkingDirectory=%h
ExecStart="$(systemd_quote "$BIN/harnessly-runtime")"
# Only the runtime stops: tmux, agents and browser-host processes survive a restart or update.
KillMode=process
Restart=on-failure
RestartSec=2
TimeoutStopSec=15
NoNewPrivileges=true

[Install]
WantedBy=default.target
EOF
	systemctl --user daemon-reload
	systemctl --user enable harnessly >/dev/null 2>&1
	systemctl --user restart harnessly
	# Keep it running after you log out (agents work while the laptop is closed). It needs polkit's yes on some systems.
	if have loginctl && [ "$(loginctl show-user "$(id -un)" -P Linger 2>/dev/null)" != yes ]; then
		loginctl enable-linger "$(id -un)" 2>/dev/null ||
			warn "could not keep the service running after logout; run: sudo loginctl enable-linger $(id -un)"
	fi
	HOW="systemd user service   systemctl --user status harnessly · journalctl --user -u harnessly -f"
}

start_launchd() {
	mkdir -p "$(dirname "$PLIST")" "$STATE_DIR"
	plist_tmp=$(mktemp "$PLIST.XXXXXXXX")
	cat >"$plist_tmp" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$LABEL</string>
  <key>ProgramArguments</key><array><string>$(xml_escape "$BIN/harnessly-runtime")</string></array>
  <key>EnvironmentVariables</key>
  <dict>
    <key>RUNTIME_GATE_LISTEN</key><string>127.0.0.1:$PORT</string>
    <key>RUNTIME_GATE_UPSTREAM</key><string></string>
    <key>RUNTIME_APP_BASE_PATH</key><string>/</string>
    <key>PATH</key><string>$(xml_escape "$BIN:/opt/homebrew/bin:/usr/local/bin:$PATH")</string>
    <key>AGENT_DATA_DIR</key><string>$(xml_escape "$(browser_data_dir)")</string>
$(env_file_vars | while IFS= read -r line; do printf '    <key>%s</key><string>%s</string>\n' "${line%%=*}" "$(xml_escape "${line#*=}")"; done)
  </dict>
  <key>WorkingDirectory</key><string>$(xml_escape "$HOME")</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>AbandonProcessGroup</key><true/>
  <key>StandardOutPath</key><string>$(xml_escape "$LOG_FILE")</string>
  <key>StandardErrorPath</key><string>$(xml_escape "$LOG_FILE")</string>
</dict>
</plist>
EOF
	mv -f "$plist_tmp" "$PLIST"
	launchctl bootout "gui/$(id -u)/$LABEL" >/dev/null 2>&1 || true
	launchctl bootstrap "gui/$(id -u)" "$PLIST"
	HOW="launchd agent   launchctl print gui/$(id -u)/$LABEL · log: $LOG_FILE"
}

background_pid() {
	[ -f "$PID_FILE" ] || return 1
	pid=$(cat "$PID_FILE") || return 1
	case $pid in '' | *[!0-9]*) return 1 ;; esac
	[ "$pid" -gt 1 ] || return 1
	args=$(ps -ww -p "$pid" -o args= 2>/dev/null) || return 1
	case $args in
		"$BIN/harnessly-runtime" | "$BIN/harnessly supervise --runtime $BIN/harnessly-runtime") printf '%s' "$pid" ;;
		*) return 1 ;;
	esac
}

stop_background() {
	if pid=$(background_pid); then
		kill "$pid" || die "could not stop runtime $pid"
		i=0
		while [ "$(background_pid || true)" = "$pid" ]; do
			[ "$i" -lt 15 ] || die "runtime $pid did not stop"
			sleep 1
			i=$((i + 1))
		done
	fi
	rm -f "$PID_FILE"
}

start_background() {
	mkdir -p "$STATE_DIR"
	stop_background
	# No service manager here (a container, WSL without systemd): a background process, which does not survive a reboot.
	(
		cd "$HOME"
		# shellcheck disable=SC1090
		if [ -f "$ENV_FILE" ]; then set -a && . "$ENV_FILE" && set +a; fi
		if [ "${HARNESSLY_SUPERVISE:-0}" = 1 ] && [ -x "$BIN/harnessly" ]; then
			# The supervisor starts the runtime again when it ends (waiting longer after quick failures) and logs why.
			RUNTIME_GATE_LISTEN=127.0.0.1:$PORT RUNTIME_GATE_UPSTREAM='' RUNTIME_APP_BASE_PATH=/ PATH=$BIN:$PATH \
				nohup "$BIN/harnessly" supervise --runtime "$BIN/harnessly-runtime" >>"$LOG_FILE" 2>&1 &
		else
			RUNTIME_GATE_LISTEN=127.0.0.1:$PORT RUNTIME_GATE_UPSTREAM='' RUNTIME_APP_BASE_PATH=/ PATH=$BIN:$PATH \
				nohup "$BIN/harnessly-runtime" >>"$LOG_FILE" 2>&1 &
		fi
		echo $! >"$PID_FILE"
	)
	if [ "${HARNESSLY_SUPERVISE:-0}" = 1 ] && [ -x "$BIN/harnessly" ]; then
		HOW="background process under the supervisor (no systemd here; it restarts the runtime if it ends, not after a reboot)   log: $LOG_FILE · run this installer again to restart it"
	else
		HOW="background process (no systemd here; it stops on reboot)   log: $LOG_FILE · run this installer again to restart it"
	fi
}

start_service() {
	write_env_file
	write_net_block
	step "Starting harnessly"
	if [ "$OS" = darwin ]; then
		start_launchd
	elif user_systemd_works; then
		start_systemd
	else
		start_background
	fi
}

wait_healthy() {
	expected=$VERSION
	[ -z "$LOCAL_ARCHIVE" ] || expected=
	i=0
	while [ $i -lt 30 ]; do
		runtime_healthy "$expected" && managed_runtime && return 0
		sleep 1
		i=$((i + 1))
	done
	return 1
}

# --- the end ---------------------------------------------------------------------------------------------------

agents_hint() {
	n=
	have claude && n="$n Claude Code"
	have codex && n="$n${n:+,} Codex"
	if [ -n "$n" ]; then
		say "  Agents found:$n. Log in to them once in a terminal tab of the page if you have not yet."
	else
		say "  No agent CLI found. Install one, then log in from a terminal tab of the page:"
		say "    curl -fsSL https://claude.ai/install.sh | bash     # Claude Code"
		say "    npm install -g @openai/codex                       # Codex"
	fi
}

finish() {
	say ""
	if [ "$SERVICE" = 0 ]; then
		say "harnessly $VERSION is installed in $BIN. Start it with:"
		say "  RUNTIME_GATE_LISTEN=127.0.0.1:$PORT RUNTIME_GATE_UPSTREAM= RUNTIME_APP_BASE_PATH=/ $(browser_quote "$BIN/harnessly-runtime")"
		return 0
	fi
	if ! wait_healthy; then
		warn "could not confirm harnessly $VERSION on $URL after 30 attempts"
		case $HOW in
		systemd*) warn "see: journalctl --user -u harnessly -n 50" ;;
		*) warn "see: $LOG_FILE" ;;
		esac
		exit 1
	fi
	printf '\033[1mharnessly %s is running: %s\033[0m\n' "$VERSION" "$URL"
	if [ -n "${SSH_CONNECTION:-}" ]; then
		host=$(printf '%s' "$SSH_CONNECTION" | awk '{ print $3 }')
		say "  This is a remote machine and the page is on its loopback only. On your computer, run"
		say "    ssh -N -L $PORT:127.0.0.1:$PORT $(id -un)@$host"
		say "  and open $URL there."
	else
		say "  Open it and choose your password."
	fi
	agents_hint
	say "  Runs as: $HOW"
	say "  Update: run this installer again. Remove: add --uninstall."
	case ":$PATH:" in *":$BIN:"*) ;; *) say "  The harnessly command is in $BIN; add it to your PATH." ;; esac
}

uninstall() {
	step "Removing harnessly"
	if [ "$OS" = darwin ]; then
		launchctl bootout "gui/$(id -u)/$LABEL" >/dev/null 2>&1 || true
		rm -f "$PLIST"
	elif user_systemd_works && [ -f "$UNIT_DIR/harnessly.service" ]; then
		systemctl --user disable --now harnessly >/dev/null 2>&1 || true
		rm -f "$UNIT_DIR/harnessly.service"
		systemctl --user daemon-reload
	fi
	stop_background
	stop_browser_hosts
	remove_browser_profile
	rm -f "$BIN/harnessly-runtime" "$BIN/harnessly-agent" "$BIN/harnessly"
	say "Removed the programs and the service. Kept: your data (~/.harnessly), settings ($ENV_FILE) and tmux sessions."
}

main() {
	parse_args "$@"
	detect_platform
	JOURNAL=0
	if [ "$CHECK" = 1 ] || [ "$PREFLIGHT" = 1 ] || [ -n "${HARNESSLY_INSTALL_LOG:-}" ] || [ -n "$LOG" ]; then JOURNAL=1; fi
	[ -n "$LOG" ] || LOG=$STATE_DIR/install.log
	jlog start "install.sh $(id -un) $OS/$ARCH"
	net_setup
	HEALTH_APP=${RUNTIME_HEALTH_APP:-}
	if [ -z "$HEALTH_APP" ] && [ -f "$ENV_FILE" ]; then
		HEALTH_APP=$(sed -n 's/^RUNTIME_HEALTH_APP="\{0,1\}\([^"]*\)"\{0,1\}$/\1/p' "$ENV_FILE" | tail -n 1)
	fi
	if [ "$UNINSTALL" = 1 ]; then
		uninstall
		return 0
	fi
	if [ "$CHECK" = 1 ]; then
		preflight
		return 0
	fi
	[ "$PREFLIGHT" != 1 ] || preflight
	if [ "$SERVICE" = 1 ] && have curl && port_answers "$PORT"; then
		managed_runtime && runtime_healthy || die "port $PORT is already in use; choose another with --port"
	fi
	ensure_deps
	ensure_browser
	resolve_version
	download_and_verify
	install_programs
	[ "$SERVICE" = 0 ] || start_service
	finish
	jlog finish "harnessly $VERSION at $BIN"
}

main "$@"
