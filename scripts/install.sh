#!/usr/bin/env bash
# Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
#
# WSO2 LLC. licenses this file to you under the Apache License,
# Version 2.0 (the "License"); you may not use this file except
# in compliance with the License.
# You may obtain a copy of the License at
#
# http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing,
# software distributed under the License is distributed on an
# "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
# KIND, either express or implied.  See the License for the
# specific language governing permissions and limitations
# under the License.

# Installs the choreo shell on macOS, Linux, and WSL.
#
#	curl -fsSL <install url> | bash            # newest stable release
#	curl -fsSL <install url> | bash -s v0.1.0  # a pinned release
#
# This script is meant to be read before it is run, so it stays flat and boring:
# one function per step, no indirection, and nothing that needs elevated
# privileges. It downloads an archive from a published release, verifies it
# against the checksum file published beside it, and refuses to install anything
# that fails that check.
#
# The artifact names, the checksum file, and the tag resolution it depends on are
# documented in docs/reference/release-artifacts.md.
#
# Variables it reads:
#
#	CHOREO_HOME                  State root to install into. Default ~/.choreo.
#	CHOREO_CLI_PRERELEASE=true   Resolve the newest prerelease, not the newest
#	                           stable release.
#	CHOREO_CLI_NO_PROFILE=1      Install without editing any shell profile or
#	                           setting up tab completion.
#	CHOREO_REPLACE_OLD_CLI=1     Remove an earlier Choreo CLI found in the state
#	                           root without asking.
#	CHOREO_NO_INPUT=1            Ask nothing; an earlier Choreo CLI then stops
#	                           the install unless CHOREO_REPLACE_OLD_CLI=1.
#	CHOREO_CLI_RELEASE_BASE_URL  Where releases are downloaded from.
#	CHOREO_CLI_RELEASE_API_URL
#	CHOREO_CLI_TTY               Where a question is answered from. Default
#	                           /dev/tty.
#	                           The last three are overridden by the tests; users
#	                           have no reason to set them.

set -euo pipefail

RELEASE_BASE_URL="${CHOREO_CLI_RELEASE_BASE_URL:-https://github.com/wso2/wso2-cli/releases}"
RELEASE_API_URL="${CHOREO_CLI_RELEASE_API_URL:-https://api.github.com/repos/wso2/wso2-cli/releases}"

BLOCK_BEGIN='# >>> choreo cli >>>'
BLOCK_END='# <<< choreo cli <<<'

# The paths the cleanup removes are global rather than local to main, because the
# EXIT trap runs after main's locals have gone out of scope: a local would leave
# the trap with an unset name and the files on disk.
#
# STAGED_BINARY is the partly-installed binary beside its final path. It is
# cleaned up too, because it lands in the user's own bin directory rather than in
# a temporary one, so an interrupted run would otherwise leave it there.
TEMP_DIR=''
STAGED_BINARY=''

cleanup() {
	# Guarded rather than relying on rm to shrug at an empty operand: a run that
	# fails before the download directory exists would otherwise put rm's own
	# complaint on stderr in front of the error that actually stopped it. The `--`
	# keeps a path that begins with a dash from being read as an option.
	[ -n "${TEMP_DIR:-}" ] && rm -rf -- "$TEMP_DIR"
	[ -n "${STAGED_BINARY:-}" ] && rm -f -- "$STAGED_BINARY"
	return 0
}

# A signal has to end the run. Cleaning up and then carrying on would install
# from an interrupted download, and bash resumes after a signal handler unless
# the handler exits.
on_signal() {
	cleanup
	printf '\ninterrupted; nothing was installed.\n' >&2
	exit 130
}

fail() {
	printf 'error: %s\n' "$1" >&2
	exit 1
}

# require_tools fails before anything is downloaded when a tool this script
# cannot work without is missing, naming the tool rather than failing later with
# whatever error the missing command happens to produce.
require_tools() {
	local tool
	for tool in curl mktemp uname grep awk tr; do
		command -v "$tool" >/dev/null 2>&1 ||
			fail "this installer needs ${tool}, which is not on PATH."
	done
}

detect_os() {
	local os
	os="$(uname -s | tr '[:upper:]' '[:lower:]')"
	case "$os" in
	linux | darwin) printf '%s\n' "$os" ;;
	*) fail "unsupported operating system: ${os}. This installer supports macOS, Linux, and WSL." ;;
	esac
}

# detect_arch maps what the machine calls itself onto the architecture names the
# release artifacts use. An unrecognised machine is a refusal: guessing would
# download an archive built for another processor.
detect_arch() {
	local machine
	machine="$(uname -m | tr '[:upper:]' '[:lower:]')"
	case "$machine" in
	x86_64 | amd64) printf 'amd64\n' ;;
	aarch64 | arm64) printf 'arm64\n' ;;
	armv6l | armv7l | armv8l | arm) printf 'arm\n' ;;
	i386 | i486 | i586 | i686 | x86) printf '386\n' ;;
	*) fail "unsupported architecture: ${machine}. Supported: x86_64, arm64, arm, i386." ;;
	esac
}

archive_extension() {
	case "$1" in
	darwin) printf 'zip\n' ;;
	*) printf 'tar.gz\n' ;;
	esac
}

# resolve_version reports the release tag to install.
#
# An explicit argument wins. Otherwise the newest stable tag comes from the
# redirect on the release page's /latest, which needs no API token and is not
# rate limited; the prerelease opt-in has to read the release listing instead,
# because /latest deliberately skips prereleases.
resolve_version() {
	local requested="${1:-}"
	if [ -n "$requested" ]; then
		printf '%s\n' "$requested"
		return
	fi

	local tag
	if [ "${CHOREO_CLI_PRERELEASE:-}" = "true" ]; then
		# The listing is newest first, and each release is read as the text between
		# one "tag_name" key and the next: the tag is the first quoted value in that
		# span and the release's own "prerelease" flag falls inside it. Splitting
		# this way rather than on braces is what makes it survive the nested objects
		# a real release carries.
		# Each failure is caught here rather than left to `set -e`, which would
		# abort with curl's own exit status and no indication of which step failed.
		local listing
		listing="$(curl -fsSL "$RELEASE_API_URL")" ||
			fail "could not read the release listing at ${RELEASE_API_URL}."
		tag="$(printf '%s' "$listing" | awk '
			BEGIN { RS = "\"tag_name\""; found = 0 }
			NR > 1 && !found && $0 ~ /"prerelease"[[:space:]]*:[[:space:]]*true/ {
				if (match($0, /"[^"]+"/)) {
					print substr($0, RSTART + 1, RLENGTH - 2)
					found = 1
				}
			}')"
		[ -n "$tag" ] || fail "no prerelease was found at ${RELEASE_API_URL}."
	else
		# The effective URL after the redirect ends in the tag.
		local resolved
		resolved="$(curl -fsSL -o /dev/null -w '%{url_effective}' "${RELEASE_BASE_URL}/latest")" ||
			fail "could not reach ${RELEASE_BASE_URL}/latest to find the newest release."
		tag="${resolved##*/}"
		[ -n "$tag" ] && [ "$tag" != "latest" ] ||
			fail "could not determine the latest release from ${RELEASE_BASE_URL}/latest."
	fi
	printf '%s\n' "$tag"
}

# verify_checksum refuses anything whose SHA-256 does not match the checksum
# published beside it. It runs before extraction, so a substituted or truncated
# download never becomes a file on disk, let alone an executable one.
#
# A machine with neither checksum tool is a refusal rather than a skipped check:
# installing an unverified executable is the outcome this exists to prevent.
verify_checksum() {
	local directory="$1" archive="$2"
	local expected actual

	# The filename is compared exactly rather than searched for. A substring match
	# would accept the hash of any longer name that ends in this one — a
	# `<archive>.sig` line listed first would hand over the wrong hash entirely —
	# and that is a verification bypass, not a cosmetic difference. The leading
	# marker sha256sum writes for binary mode is stripped before comparing.
	expected="$(awk -v want="$archive" '
		{ name = $2; sub(/^\*/, "", name) }
		name == want { print $1; exit }' "${directory}/checksums.txt" || true)"
	[ -n "$expected" ] ||
		fail "checksums.txt does not list ${archive}, so the download cannot be verified."

	if command -v sha256sum >/dev/null 2>&1; then
		actual="$(sha256sum "${directory}/${archive}" | awk '{print $1}')"
	elif command -v shasum >/dev/null 2>&1; then
		actual="$(shasum -a 256 "${directory}/${archive}" | awk '{print $1}')"
	else
		fail 'this installer needs sha256sum or shasum to verify the download, and found neither.'
	fi

	# Hex case is not part of the value, so it is normalised away rather than left
	# to turn a matching digest into a spurious refusal.
	expected="$(printf '%s' "$expected" | tr '[:upper:]' '[:lower:]')"
	actual="$(printf '%s' "$actual" | tr '[:upper:]' '[:lower:]')"

	if [ "$expected" != "$actual" ]; then
		printf 'error: checksum mismatch for %s\n  expected %s\n  actual   %s\n' \
			"$archive" "$expected" "$actual" >&2
		fail 'refusing to install an archive that failed verification.'
	fi
	printf 'Checksum verified.\n'
}

extract() {
	local directory="$1" archive="$2" into="$3"
	case "$archive" in
	*.tar.gz)
		command -v tar >/dev/null 2>&1 ||
			fail 'this installer needs tar to extract the download, which is not on PATH.'
		tar -xzf "${directory}/${archive}" -C "$into"
		;;
	*.zip)
		command -v unzip >/dev/null 2>&1 ||
			fail 'this installer needs unzip to extract the download, which is not on PATH.'
		unzip -q "${directory}/${archive}" -d "$into"
		;;
	*) fail "unrecognised archive format: ${archive}." ;;
	esac
}

# detect_profile reports the shell profile to wire PATH in, or nothing when it
# cannot tell. It prefers the interactive rc file for the running shell, because
# that is the file a user's own shell reads.
detect_profile() {
	local shell_name="${SHELL##*/}"
	local candidate

	case "$shell_name" in
	zsh) for candidate in "$HOME/.zshrc" "$HOME/.zprofile"; do
		[ -f "$candidate" ] && printf '%s\n' "$candidate" && return
	done ;;
	bash) for candidate in "$HOME/.bashrc" "$HOME/.bash_profile"; do
		[ -f "$candidate" ] && printf '%s\n' "$candidate" && return
	done ;;
	esac

	for candidate in "$HOME/.profile" "$HOME/.bashrc" "$HOME/.bash_profile" "$HOME/.zshrc"; do
		[ -f "$candidate" ] && printf '%s\n' "$candidate" && return
	done
}

# wire_path exports the state root and puts the binary directory on PATH for
# future shells.
#
# The state root is exported, not just used: an installation under a non-default
# CHOREO_HOME would otherwise leave the installed shell reading its state from the
# default root, so the binary and its state would disagree about where they live.
#
# The block is delimited and greppable so that a second run can recognise its own
# work rather than appending a duplicate, and so that removing it later is an
# exact operation rather than a judgement call about which lines were ours.
#
# An existing block whose paths differ is replaced rather than left alone. Leaving
# it would silently keep a previous install's directory on PATH, which is how a
# re-run into a new state root ends up running the old binary.
wire_path() {
	local state_root="$1" bin_dir="$2" profile="$3"

	if grep -qF "$BLOCK_BEGIN" "$profile" 2>/dev/null; then
		if grep -qF "\"${bin_dir}:\$PATH\"" "$profile" 2>/dev/null; then
			printf 'PATH is already wired in %s.\n' "$profile"
			return
		fi
		remove_block "$profile"
		printf 'Replaced an earlier choreo block in %s.\n' "$profile"
	fi

	{
		printf '\n%s\n' "$BLOCK_BEGIN"
		printf 'export CHOREO_HOME="%s"\n' "$state_root"
		printf 'export PATH="%s:$PATH"\n' "$bin_dir"
		printf '%s\n' "$BLOCK_END"
	} >>"$profile"
	printf 'Added %s to PATH in %s.\n' "$bin_dir" "$profile"
}

# remove_block deletes this installer's block from a profile, in place, leaving
# every other line byte for byte as it was. The rewrite goes through a temporary
# file beside the profile so an interrupted run cannot truncate it.
remove_block() {
	local profile="$1" staged
	staged="${profile}.choreo-install.$$"
	awk -v begin="$BLOCK_BEGIN" -v end="$BLOCK_END" '
		$0 == begin { inside = 1; next }
		$0 == end { inside = 0; next }
		!inside { print }' "$profile" >"$staged"
	mv "$staged" "$profile"
}

print_manual_path_instructions() {
	local state_root="$1" bin_dir="$2" reason="$3"
	printf '\n%s\n' "$reason"
	printf 'Add these lines to your shell profile to run the Choreo CLI by name:\n\n'
	printf '    export CHOREO_HOME="%s"\n' "$state_root"
	printf '    export PATH="%s:$PATH"\n' "$bin_dir"
}

# completion_lines reports the profile lines that load tab completion for the
# running shell, or nothing for a shell the CLI cannot complete in. zsh needs
# compinit first, which a plain zsh profile never runs.
#
# They run the installed binary by its path, as `completion install` writes
# them: the shell evaluates what the command prints, so running it by name
# would evaluate whatever same-named program comes first on PATH.
completion_lines() {
	local binary="$1" quoted
	case "${SHELL##*/}" in
	zsh | bash)
		quoted="'$(printf '%s' "$binary" | sed "s/'/'\\\\''/g")'"
		if [ "${SHELL##*/}" = zsh ]; then
			printf 'autoload -Uz compinit && compinit\n[[ -x %s ]] && source <(%s completion zsh)\n' "$quoted" "$quoted"
		else
			# shellcheck disable=SC2016 # the $( ) is for the profile to run.
			printf '[ -x %s ] && eval "$(%s completion bash)"\n' "$quoted" "$quoted"
		fi
		;;
	fish)
		quoted="'$(printf '%s' "$binary" | sed -e 's/\\/\\\\/g' -e "s/'/\\\\'/g")'"
		printf 'test -x %s; and %s completion fish | source\n' "$quoted" "$quoted"
		;;
	esac
}

print_manual_completion_instructions() {
	local binary="$1" lines line
	lines="$(completion_lines "$binary")"
	[ -n "$lines" ] || return 0
	printf '\nFor tab completion, add this to your shell profile too:\n\n'
	while IFS= read -r line; do
		printf '    %s\n' "$line"
	done <<<"$lines"
}

# set_up_completion has the installed shell add tab completion to the profile,
# inside the block wire_path wrote when that is a file the shell reads
# interactively. zsh completion always goes in .zshrc, so a PATH block in
# .zprofile gets a second block there. The shell owns that edit, so this script
# and a user running it by hand make the same one.
#
# A failure is a warning: the CLI is installed and on PATH either way, and
# completion is one command away. Standard input is closed, because under
# `curl | bash` it is the rest of this script.
set_up_completion() {
	local state_root="$1" binary="$2" cli_name="$3"
	printf '\n'
	if ! CHOREO_HOME="$state_root" "$binary" completion install </dev/null; then
		printf 'warning: tab completion was not set up. Set it up later with: %s completion install\n' "$cli_name" >&2
	fi
}

# The earlier Choreo CLI, installed from cli.choreo.dev, lives at the path this
# one installs to, ~/.choreo/bin/choreo, and its replacement is the WSO2
# Developer Platform CLI (wdp). See docs/adr/0030-the-cli-is-rebranded-as-choreo.md.
WDP_INSTALL_COMMAND='curl -o- https://raw.githubusercontent.com/wso2/wdp-cli/main/scripts/install.sh | bash'
# The completion line the earlier installer added, matched as it wrote it.
# shellcheck disable=SC2016 # the variables are the profile's to expand.
OLD_COMPLETION_LINE='[ -f $CHOREO_DIR/bin/choreo-completion ] && source $CHOREO_DIR/bin/choreo-completion'

# old_choreo_cli_found reports whether the earlier Choreo CLI is installed in the
# state root. It reads the disk rather than running the binary: only the earlier
# CLI writes .auth/ and last-update-check.json, and only this one writes cli/.
old_choreo_cli_found() {
	local root="$1"
	[ -f "${root}/bin/choreo" ] || return 1
	[ -d "${root}/cli" ] && return 1
	[ -d "${root}/.auth" ] || [ -f "${root}/last-update-check.json" ]
}

# explain_wdp names the earlier Choreo CLI's replacement and how to install it.
# It does not install it: that is the person's choice.
explain_wdp() {
	printf '\nThe WSO2 Developer Platform CLI (wdp) replaces the earlier Choreo CLI. To install it:\n\n'
	printf '    %s\n\n' "$WDP_INSTALL_COMMAND"
}

# remove_old_profile_lines deletes, from each shell profile the earlier
# installer may have written, the three lines it added and the two comments
# around them, where they match exactly. Every other line stays byte for byte,
# and the profile is copied aside first.
remove_old_profile_lines() {
	local root="$1" profile backup staged
	for profile in "$HOME/.bashrc" "$HOME/.bash_profile" "$HOME/.zshrc" "$HOME/.zprofile" "$HOME/.profile"; do
		[ -f "$profile" ] || continue
		grep -qxF "export CHOREO_DIR=${root}" "$profile" ||
			grep -qxF "export PATH=${root}/bin:\$PATH" "$profile" ||
			grep -qxF "${OLD_COMPLETION_LINE}" "$profile" ||
			continue
		if [ ! -w "$profile" ]; then
			printf 'warning: %s is not writable; remove the earlier Choreo CLI'"'"'s lines from it yourself.\n' "$profile" >&2
			continue
		fi
		backup="${profile}.choreo-old-cli.$(date +%Y%m%d%H%M%S).bak"
		cp -p "$profile" "$backup"
		staged="${profile}.choreo-install.$$"
		# The two comments go only beside a line that goes, so a block the
		# person commented out keeps its markers.
		awk -v dir="export CHOREO_DIR=${root}" -v path="export PATH=${root}/bin:\$PATH" \
			-v completion="${OLD_COMPLETION_LINE}" '
			function ours(line) { return line == dir || line == path || line == completion }
			{ line[NR] = $0 }
			END {
				for (n = 1; n <= NR; n++) {
					if (ours(line[n])) continue
					if (line[n] == "# choreo cli" && n < NR && ours(line[n + 1])) continue
					if (line[n] == "# choreo cli end" && n > 1 && ours(line[n - 1])) continue
					print line[n]
				}
			}' "$profile" >"$staged"
		mv "$staged" "$profile"
		printf 'Removed the earlier Choreo CLI'"'"'s lines from %s (a copy is at %s).\n' "$profile" "$backup"
	done
}


# remove_old_choreo_cli deletes the earlier Choreo CLI's binary, completion
# script, sign-in and update check, and its profile lines.
remove_old_choreo_cli() {
	local root="$1"
	rm -f -- "${root}/bin/choreo" "${root}/bin/choreo-completion" "${root}/last-update-check.json"
	rm -rf -- "${root}/.auth"
	remove_old_profile_lines "$root"
	printf 'Removed the earlier Choreo CLI from %s.\n' "$root"
}

# replace_old_choreo_cli runs before anything is downloaded. When the earlier
# Choreo CLI is in the state root, this install would overwrite its binary, so a
# person is asked first, through the terminal because under `curl | bash`
# standard input is this script. With no one to ask, the install stops and
# deletes nothing, unless CHOREO_REPLACE_OLD_CLI=1 says to go ahead.
replace_old_choreo_cli() {
	local root="$1" tty="${CHOREO_CLI_TTY:-/dev/tty}" answer=''
	old_choreo_cli_found "$root" || return 0

	printf '\nAn earlier Choreo CLI, installed from cli.choreo.dev, is at %s.\n' "${root}/bin/choreo"
	printf 'This Choreo CLI installs to the same path, so the earlier one is removed first:\n'
	printf 'its binary, completion script, sign-in and update check, and the lines its\n'
	printf 'installer added to your shell profile.\n'

	if [ "${CHOREO_REPLACE_OLD_CLI:-}" = 1 ]; then
		remove_old_choreo_cli "$root"
		explain_wdp
		return 0
	fi
	if [ "${CHOREO_NO_INPUT:-}" = 1 ] || ! { : <"$tty"; } 2>/dev/null; then
		explain_wdp
		fail 'there was no one to ask before removing the earlier Choreo CLI, so nothing was changed. Run again in a terminal, or with CHOREO_REPLACE_OLD_CLI=1 to remove it without asking.'
	fi

	printf '\nRemove the earlier Choreo CLI and continue? [y/N] ' >&2
	read -r answer <"$tty" || answer=''
	case "$answer" in
	y | Y | yes | Yes | YES)
		remove_old_choreo_cli "$root"
		explain_wdp
		;;
	*)
		explain_wdp
		fail 'the earlier Choreo CLI was left in place, so nothing was installed.'
		;;
	esac
}

# The skill a coding agent reads to run this CLI is never installed by this
# script: that is choreo skill install, which the user runs. Once they have, an
# upgrade updates it, so the skill stays the version this binary ships. It is
# installed when skills.json, the record of what choreo skill install wrote, is
# in the state root (docs/adr/0031-an-embedded-skill-copied-into-coding-agents.md).
#
# A failure is a warning: the CLI is installed either way, and the update is
# one command away. Standard input is closed, so a skill folder changed since
# it was installed is refused rather than asked about.
skill_step() {
	local state_root="$1" binary="$2" cli_name="$3" result
	if [ ! -f "${state_root}/skills.json" ]; then
		printf '\nTo let your coding agent (Claude Code, Codex, Cursor, ...) use Choreo, run:\n'
		printf '    %s skill install\n' "$cli_name"
		return 0
	fi
	if ! result="$(CHOREO_HOME="$state_root" "$binary" skill update --no-input --output json </dev/null 2>/dev/null)"; then
		printf 'warning: the choreo-cli skill was not updated. Update it with: %s skill update\n' "$cli_name" >&2
		return 0
	fi
	case "$result" in
	*'"status": "updated"'* | *'"status": "installed"'*)
		printf '\nUpdated the choreo-cli skill for your coding agents. Restart them to load it.\n'
		;;
	*)
		printf '\nThe choreo-cli skill for your coding agents is already this version.\n'
		;;
	esac
}

main() {
	require_tools

	local os arch extension version state_root bin_dir archive url
	os="$(detect_os)"
	arch="$(detect_arch)"
	extension="$(archive_extension "$os")"
	version="$(resolve_version "${1:-}")"

	state_root="${CHOREO_HOME:-$HOME/.choreo}"
	bin_dir="${state_root}/bin"

	# The profile block quotes these paths, so a root containing a quote, a dollar
	# or a backslash would write a line that means something other than the path it
	# came from. Refusing beats writing a profile that misbehaves later.
	#
	# A newline is the same problem with a sharper edge: a path may legally contain
	# one, and writing it into a profile would append whatever followed it as its
	# own line, which is arbitrary shell code in the user's profile.
	case "$state_root" in
	*'"'* | *'$'* | *'\'* | *'`'*)
		fail "the state root ${state_root} contains a character this installer cannot safely write into a shell profile."
		;;
	esac
	if [ "$state_root" != "$(printf '%s' "$state_root" | tr -d '\n\r')" ]; then
		fail 'the state root contains a line break, which cannot be written into a shell profile safely.'
	fi
	replace_old_choreo_cli "$state_root"

	archive="choreo-cli-${version}-${os}-${arch}.${extension}"
	url="${RELEASE_BASE_URL}/download/${version}/${archive}"

	printf 'Installing the Choreo CLI %s for %s/%s.\n' "$version" "$os" "$arch"

	# Everything downloaded lands in a temporary directory that is removed however
	# this script exits, so a failed verification leaves nothing behind to run.
	TEMP_DIR="$(mktemp -d 2>/dev/null || mktemp -d -t choreo-install)"
	trap cleanup EXIT
	trap on_signal INT TERM

	printf 'Downloading %s\n' "$url"
	curl -fSL --progress-bar -o "${TEMP_DIR}/${archive}" "$url" ||
		fail "could not download ${url}. Check that ${version} is a published release."
	curl -fsSL -o "${TEMP_DIR}/checksums.txt" "${RELEASE_BASE_URL}/download/${version}/checksums.txt" ||
		fail "could not download the checksum file for ${version}, so the archive cannot be verified."

	verify_checksum "$TEMP_DIR" "$archive"

	mkdir -p "${TEMP_DIR}/unpacked"
	extract "$TEMP_DIR" "$archive" "${TEMP_DIR}/unpacked"
	# The command's name is chosen when a release is built, so it is read from
	# the archive rather than assumed: the binary is the one file beside the
	# licence and notice.
	local cli_name='' entry
	for entry in "${TEMP_DIR}/unpacked"/*; do
		case "${entry##*/}" in
		LICENSE* | NOTICE* | README* | *.md) continue ;;
		esac
		[ -f "$entry" ] || continue
		[ -z "$cli_name" ] ||
			fail "the archive holds more than one candidate binary: ${cli_name} and ${entry##*/}."
		cli_name="${entry##*/}"
	done
	[ -n "$cli_name" ] ||
		fail "the archive did not contain the expected binary."

	mkdir -p "$bin_dir"
	# Installing over a running binary fails on some systems, and a partially
	# written one would be worse, so the new binary is staged beside its final path
	# and then renamed over it. The staging name carries this run's process id, so
	# two runs at once cannot stage onto each other, and it is inside the
	# destination directory so the rename is atomic rather than a copy across
	# filesystems.
	STAGED_BINARY="${bin_dir}/.choreo.install.$$"
	rm -rf "$STAGED_BINARY"
	mv "${TEMP_DIR}/unpacked/${cli_name}" "$STAGED_BINARY"
	chmod +x "$STAGED_BINARY"
	mv "$STAGED_BINARY" "${bin_dir}/${cli_name}"
	STAGED_BINARY=''
	printf 'Installed %s\n' "${bin_dir}/${cli_name}"

	# An earlier install under another name would otherwise stay on PATH and
	# never be updated again. The name installed is recorded so the uninstaller
	# knows what to remove; an install without the record is taken to be choreo.
	local previous_name
	previous_name="$(cat "${bin_dir}/.cli-name" 2>/dev/null || printf 'choreo')"
	case "$previous_name" in
	'' | */* | . | ..) previous_name=choreo ;;
	esac
	if [ "$previous_name" != "$cli_name" ] && [ -f "${bin_dir}/${previous_name}" ]; then
		rm -f "${bin_dir}/${previous_name}"
		printf 'Removed %s: the command is now %s.\n' "${bin_dir}/${previous_name}" "$cli_name"
	fi
	printf '%s\n' "$cli_name" >"${bin_dir}/.cli-name"

	if [ -n "${CHOREO_CLI_NO_PROFILE:-}" ]; then
		print_manual_path_instructions "$state_root" "$bin_dir" \
			'Left your shell profile untouched, as asked.'
		print_manual_completion_instructions "${bin_dir}/${cli_name}"
	else
		local profile
		# Detecting nothing is an ordinary outcome, not a failure: the `|| true`
		# keeps it from aborting the run under `set -e`, which would abandon an
		# already-installed binary over a profile this script chose not to guess at.
		profile="$(detect_profile || true)"
		if [ -z "$profile" ]; then
			print_manual_path_instructions "$state_root" "$bin_dir" \
				'No shell profile was detected, so none was edited.'
			print_manual_completion_instructions "${bin_dir}/${cli_name}"
		elif [ ! -w "$profile" ]; then
			# The binary is already installed by this point. Failing here would
			# abandon a working install over a file this script cannot write, and
			# report it as a bare permission error rather than as something the user
			# can act on.
			print_manual_path_instructions "$state_root" "$bin_dir" \
				"Your profile ${profile} is not writable, so it was left alone."
			print_manual_completion_instructions "${bin_dir}/${cli_name}"
		else
			wire_path "$state_root" "$bin_dir" "$profile"
			set_up_completion "$state_root" "${bin_dir}/${cli_name}" "$cli_name"
			printf '\nOpen a new terminal, or run: source %s\n' "$profile"
		fi
	fi

	skill_step "$state_root" "${bin_dir}/${cli_name}" "$cli_name"

	printf '\nThe Choreo CLI %s is installed. Run: %s --help\n' "$version" "$cli_name"
}

main "$@"
