#!/bin/sh
# Installs a command-line tool from its GitHub releases: the binary, then its shell completion.
#
# Environment:
#   GT_VERSION        the release to install, as v1.2.3 or 1.2.3; the latest when unset
#   GT_INSTALL_DIR    the directory the binary is placed in; $HOME/.local/bin when unset
#   GT_BASE_URL       the server releases are downloaded from; https://github.com when unset
#   GT_NO_COMPLETION  1 skips installing the shell completion
#   GT_ALLOW_UNSIGNED 1 installs on the checksum alone when minisign is not installed
#
# The asset is verified against the release's checksums file before it is extracted or installed.
# The checksums file is verified first, against its minisign signature and the trusted keys.
set -eu

name='gt'
owner='pedromvgomes'
repo='gt'

tmp=
stage=
completion_stage=

say() {
	printf '%s: %s\n' "$name" "$*"
}

warn() {
	printf '%s: warning: %s\n' "$name" "$*" >&2
}

fail() {
	printf '%s: error: %s\n' "$name" "$*" >&2
	exit 1
}

cleanup() {
	if [ -n "$stage" ]; then rm -f "$stage"; fi
	if [ -n "$completion_stage" ]; then rm -f "$completion_stage"; fi
	if [ -n "$tmp" ]; then rm -rf "$tmp"; fi
}

# cleanup is the one cleanup function. INT and TERM run it and then exit with 128 plus the signal
# number, because a signal handler that returns resumes the script; the exit runs cleanup once
# more through EXIT with nothing left to remove.
trap cleanup EXIT
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM

if command -v curl >/dev/null 2>&1; then
	downloader=curl
elif command -v wget >/dev/null 2>&1; then
	downloader=wget
else
	fail "neither curl nor wget is installed"
fi

if command -v sha256sum >/dev/null 2>&1; then
	hasher=sha256sum
elif command -v shasum >/dev/null 2>&1; then
	hasher=shasum
else
	fail "neither sha256sum nor shasum is installed"
fi

# fetch URL FILE writes the body of URL to FILE, following redirects, and prints the final HTTP
# status. It fails when no response was received.
fetch() {
	if [ "$downloader" = curl ]; then
		curl -sSL -o "$2" -w '%{http_code}' "$1"
		return
	fi
	wget -S -O "$2" "$1" 2>"$tmp/wget.log" || :
	_status=$(awk '/^  HTTP\// { s = $2 } END { print s }' "$tmp/wget.log")
	if [ -z "$_status" ]; then
		cat "$tmp/wget.log" >&2
		return 1
	fi
	printf '%s' "$_status"
}

# latest_location URL prints the Location of the redirect URL answers, without following it.
latest_location() {
	if [ "$downloader" = curl ]; then
		_out=$(curl -sS -o /dev/null -w '%{http_code} %{redirect_url}' "$1") || return 1
		_status=${_out%% *}
		_location=${_out#* }
	else
		wget --max-redirect=0 -S -O /dev/null "$1" 2>"$tmp/wget.log" || :
		_status=$(awk '/^  HTTP\// { s = $2 } END { print s }' "$tmp/wget.log")
		_location=$(awk '
			{ sub(/\r$/, "") }
			/^  / && tolower($1) == "location:" { l = $2 }
			END { print l }
		' "$tmp/wget.log")
	fi
	case $_status in
	30[12378]) ;;
	*) fail "$1 answered HTTP ${_status:-nothing}, not a redirect to the latest release" ;;
	esac
	[ -n "$_location" ] || fail "$1 redirected without a Location"
	printf '%s' "$_location"
}

# sha256 FILE prints the lower-case hex SHA-256 digest of FILE.
sha256() {
	if [ "$hasher" = sha256sum ]; then
		sha256sum <"$1" | awk '{ print tolower($1) }'
	else
		shasum -a 256 <"$1" | awk '{ print tolower($1) }'
	fi
}

# listed_sha256 FILE NAME prints the digest the checksums FILE lists for NAME, matched exactly,
# in lower case. A line is 64 hex digits, spaces or a '*', and the name, with a leading "./"
# dropped. It prints nothing when NAME is not listed and "conflict" when it is listed with two
# different digests.
listed_sha256() {
	listed_name=$2 awk '
		BEGIN { want = ENVIRON["listed_name"] }
		{
			sub(/\r$/, "")
			digest = substr($0, 1, 64)
			if (length(digest) != 64 || digest ~ /[^0-9A-Fa-f]/) next
			rest = substr($0, 65)
			entry = rest
			sub(/^[ *]+/, "", entry)
			if (entry == rest) next
			sub(/^\.\//, "", entry)
			if (entry != want) next
			digest = tolower(digest)
			if (found != "" && found != digest) { print "conflict"; exit }
			found = digest
		}
		END { if (found != "") print found }
	' "$1" | head -n 1
}

# trim_slash PATH prints PATH without one trailing '/'.
trim_slash() {
	printf '%s' "${1%/}"
}

case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "unsupported operating system: $(uname -s)" ;;
esac

case $(uname -m) in
x86_64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) fail "unsupported architecture: $(uname -m)" ;;
esac

base=${GT_BASE_URL:-https://github.com}
base=${base%/}

install_dir=${GT_INSTALL_DIR:-}
if [ -z "$install_dir" ]; then
	[ -n "${HOME:-}" ] || fail "HOME is not set; set GT_INSTALL_DIR to the directory to install into"
	install_dir=$HOME/.local/bin
fi

tmp=$(mktemp -d 2>/dev/null || mktemp -d -t "$name")

tag=${GT_VERSION:-}
if [ -n "$tag" ]; then
	case $tag in
	v*) ;;
	*) tag=v$tag ;;
	esac
else
	latest_url=$base/$owner/$repo/releases/latest
	location=$(latest_location "$latest_url")
	location=${location%%#*}
	location=${location%%\?*}
	tag=${location##*/}
	[ -n "$tag" ] || fail "$latest_url redirected to $location, which names no release"
fi
case $tag in
*[!0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz._+-]*)
	fail "invalid release tag: $tag"
	;;
esac
version=${tag#v}

asset='gt_'"${os}"'_'"${arch}"'.tar.gz'
asset_url=$base/$owner/$repo/releases/download/$tag/'gt_'"${os}"'_'"${arch}"'.tar.gz'
checksums='checksums.txt'
checksums_url=$base/$owner/$repo/releases/download/$tag/'checksums.txt'

say "installing $tag for $os/$arch"

status=$(fetch "$asset_url" "$tmp/asset") || fail "downloading $asset_url failed"
case $status in
200) ;;
404) fail "release $tag has no asset $asset" ;;
*) fail "downloading $asset_url answered HTTP $status" ;;
esac

status=$(fetch "$checksums_url" "$tmp/checksums") || fail "downloading $checksums_url failed"
case $status in
200) ;;
404) fail "release $tag has no checksums file $checksums" ;;
*) fail "downloading $checksums_url answered HTTP $status" ;;
esac

signature=$checksums.minisig
signature_url=$checksums_url.minisig
status=$(fetch "$signature_url" "$tmp/checksums.minisig") || fail "downloading $signature_url failed"
case $status in
200) ;;
404) fail "release $tag has no signature $signature" ;;
*) fail "downloading $signature_url answered HTTP $status" ;;
esac

# The checksums file is believed only once its signature verifies under one of the trusted keys.
# Without minisign the signature cannot be checked, and the checksum alone is enough only when the
# user says so, through GT_ALLOW_UNSIGNED=1 or a "y" or "yes" typed at the terminal; with
# neither, the install stops. The prompt reads /dev/tty because under `curl | sh` standard input
# is the script itself, and /dev/tty is usable only when opening it succeeds: a process with no
# controlling terminal fails to open it even though it exists.
if command -v minisign >/dev/null 2>&1; then
	verified=
	for key in 'RWRMQyTJ3+9FEWzwCqoO1GAdxkPkGhapxVK3Q5C+2b336T0k7lnFrysy'; do
		if minisign -V -q -P "$key" -m "$tmp/checksums" -x "$tmp/checksums.minisig" >/dev/null 2>&1; then
			verified=1
			break
		fi
	done
	[ -n "$verified" ] || fail "the signature $signature does not verify $checksums under any trusted key; nothing was installed"
else
	warn "minisign is not installed, so the signature of $checksums cannot be checked"
	if [ "${GT_ALLOW_UNSIGNED:-}" = 1 ]; then
		warn "GT_ALLOW_UNSIGNED=1: installing on the checksum alone"
	elif (: </dev/tty) 2>/dev/null; then
		printf '%s: install %s verified by its checksum alone? [y/N] ' "$name" "$tag" >/dev/tty
		answer=
		read -r answer </dev/tty || answer=
		case $answer in
		[yY] | [yY][eE][sS]) ;;
		*) fail "the install was declined; nothing was installed. Install minisign to check the signature, or set GT_ALLOW_UNSIGNED=1 to install on the checksum alone" ;;
		esac
	else
		fail "the signature cannot be checked and there is no terminal to ask; nothing was installed. Install minisign to check the signature, or set GT_ALLOW_UNSIGNED=1 to install on the checksum alone"
	fi
fi

expected=$(listed_sha256 "$tmp/checksums" "$asset")
case $expected in
'') fail "$checksums lists no checksum for $asset" ;;
conflict) fail "$checksums lists two different checksums for $asset" ;;
esac
actual=$(sha256 "$tmp/asset")
[ "$actual" = "$expected" ] || fail "checksum mismatch for $asset: $checksums lists $expected, the download is $actual"

mkdir "$tmp/extract"
tar -xzf "$tmp/asset" -C "$tmp/extract" || fail "extracting $asset failed"
count=$(find "$tmp/extract" -type f -name "$name" -exec printf . \;)
case $count in
.) ;;
'') fail "$asset holds no file named $name" ;;
*) fail "$asset holds more than one file named $name" ;;
esac
find "$tmp/extract" -type f -name "$name" -exec mv {} "$tmp/binary" \;
binary=$tmp/binary

mkdir -p "$install_dir"
stage=$(mktemp "$install_dir/.$name.XXXXXX")
cp "$binary" "$stage"
chmod 755 "$stage"
mv -f "$stage" "$install_dir/$name"
stage=
say "installed $install_dir/$name"

on_path=
want_dir=$(trim_slash "$install_dir")
path_rest=${PATH:-}
path_more=1
while [ -n "$path_more" ]; do
	case $path_rest in
	*:*)
		entry=${path_rest%%:*}
		path_rest=${path_rest#*:}
		;;
	*)
		entry=$path_rest
		path_more=
		;;
	esac
	if [ "$(trim_slash "$entry")" = "$want_dir" ]; then
		on_path=1
	fi
done
if [ -z "$on_path" ]; then
	warn "$install_dir is not on PATH; add it to run $name by name"
fi

# completion_target SHELL selects where the completion script of gt
# is installed for SHELL: zsh, bash, fish or powershell.
#
# On success it sets COMPLETION_PATH to the file, COMPLETION_NOTE to what the user has to do for
# the shell to load it ("" when nothing), prints COMPLETION_PATH and returns 0. With no home
# directory where the target needs one, it prints nothing and returns 1; for any other SHELL it
# prints nothing and returns 2. Both variables are "" on failure. It writes no file.
_ci_clean() {
	_ci_in=$1
	_ci_root=
	case $_ci_in in /*) _ci_root=/ ;; esac
	_ci_out=
	_ci_pop=0
	_ci_rest=$_ci_in
	_ci_more=1
	while [ -n "$_ci_more" ]; do
		case $_ci_rest in
		*/*)
			_ci_el=${_ci_rest%%/*}
			_ci_rest=${_ci_rest#*/}
			;;
		*)
			_ci_el=$_ci_rest
			_ci_more=
			;;
		esac
		case $_ci_el in
		'' | .) ;;
		..)
			if [ "$_ci_pop" -gt 0 ]; then
				case $_ci_out in
				*/*) _ci_out=${_ci_out%/*} ;;
				*) _ci_out= ;;
				esac
				_ci_pop=$((_ci_pop - 1))
			elif [ -z "$_ci_root" ]; then
				_ci_out=${_ci_out:+$_ci_out/}..
			fi
			;;
		*)
			_ci_out=${_ci_out:+$_ci_out/}$_ci_el
			_ci_pop=$((_ci_pop + 1))
			;;
		esac
	done
	_ci_out=$_ci_root$_ci_out
	_ci_clean_out=${_ci_out:-.}
}

completion_target() {
	COMPLETION_PATH=
	COMPLETION_NOTE=
	_ci_name='gt'
	_ci_home=${HOME:-}
	case ${1:-} in
	zsh)
		_ci_prefix=${HOMEBREW_PREFIX:-}
		if [ -z "$_ci_prefix" ] && command -v brew >/dev/null 2>&1; then
			_ci_prefix=$(brew --prefix 2>/dev/null) || _ci_prefix=
		fi
		if [ -n "$_ci_prefix" ]; then
			_ci_clean "$_ci_prefix/share/zsh/site-functions"
			if [ -d "$_ci_clean_out" ] && [ -w "$_ci_clean_out" ]; then
				_ci_clean "$_ci_prefix/share/zsh/site-functions/_$_ci_name"
				COMPLETION_PATH=$_ci_clean_out
			fi
		fi
		if [ -z "$COMPLETION_PATH" ]; then
			[ -n "$_ci_home" ] || return 1
			_ci_clean "$_ci_home/.zsh/completions"
			_ci_dir=$_ci_clean_out
			_ci_clean "$_ci_home/.zsh/completions/_$_ci_name"
			COMPLETION_PATH=$_ci_clean_out
			COMPLETION_NOTE="add $_ci_dir to fpath before compinit runs, as in fpath=($_ci_dir \$fpath) in ~/.zshrc"
		fi
		;;
	bash)
		if [ -n "${XDG_DATA_HOME:-}" ]; then
			_ci_base=$XDG_DATA_HOME
		elif [ -n "$_ci_home" ]; then
			_ci_base=$_ci_home/.local/share
		else
			return 1
		fi
		_ci_clean "$_ci_base/bash-completion/completions/$_ci_name"
		COMPLETION_PATH=$_ci_clean_out
		;;
	fish | powershell)
		if [ -n "${XDG_CONFIG_HOME:-}" ]; then
			_ci_base=$XDG_CONFIG_HOME
		elif [ -n "$_ci_home" ]; then
			_ci_base=$_ci_home/.config
		else
			return 1
		fi
		if [ "$1" = fish ]; then
			_ci_clean "$_ci_base/fish/completions/$_ci_name.fish"
			COMPLETION_PATH=$_ci_clean_out
		else
			_ci_clean "$_ci_base/powershell/Completions/$_ci_name.ps1"
			COMPLETION_PATH=$_ci_clean_out
			COMPLETION_NOTE="dot-source $COMPLETION_PATH from \$PROFILE, as in . '$COMPLETION_PATH'"
		fi
		;;
	*)
		return 2
		;;
	esac
	printf '%s\n' "$COMPLETION_PATH"
}

# install_completion installs the completion script of the binary for the user's login shell.
# Every failure is a warning: the binary is already in place.
install_completion() {
	if [ -z "${SHELL:-}" ]; then
		warn "SHELL is not set; skipping the shell completion"
		return 0
	fi
	shell_name=$(basename "$SHELL")
	if completion_target "$shell_name" >/dev/null; then
		:
	else
		case $? in
		1) warn "no home directory for the $shell_name completion; skipping it" ;;
		*) warn "no completion for the shell $shell_name; skipping it" ;;
		esac
		return 0
	fi
	completion_dir=$(dirname "$COMPLETION_PATH")
	if ! mkdir -p "$completion_dir"; then
		warn "cannot create $completion_dir; skipping the shell completion"
		return 0
	fi
	if ! completion_stage=$(mktemp "$completion_dir/.$name-completion.XXXXXX"); then
		completion_stage=
		warn "cannot write to $completion_dir; skipping the shell completion"
		return 0
	fi
	if ! "$install_dir/$name" completion "$shell_name" >"$completion_stage"; then
		rm -f "$completion_stage"
		completion_stage=
		warn "$name completion $shell_name failed; skipping the shell completion"
		return 0
	fi
	chmod 644 "$completion_stage" || :
	if ! mv -f "$completion_stage" "$COMPLETION_PATH"; then
		rm -f "$completion_stage"
		completion_stage=
		warn "cannot write $COMPLETION_PATH; skipping the shell completion"
		return 0
	fi
	completion_stage=
	say "installed the $shell_name completion in $COMPLETION_PATH"
	if [ -n "$COMPLETION_NOTE" ]; then
		say "$COMPLETION_NOTE"
	fi
}

if [ "${GT_NO_COMPLETION:-}" != 1 ]; then
	install_completion
fi
