#!/bin/sh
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

# Assembles everything the catalog origin serves into one directory: the
# install and uninstall scripts, a landing page, and the module catalog
# generated from the tags that exist.
#
# Both workflows that publish to that origin run this same script, because a
# deployment replaces the whole site. A deployment that assembled only half of
# it would take the other half down: publishing a script change would remove
# the catalog, and publishing a catalog would remove the install scripts the
# README tells people to use.
#
# The catalog is regenerated rather than carried forward for the same reason it
# is generated at all: it is a function of the tags that exist, so nothing that
# is published can disagree with what was released.
#
#	./scripts/assemble-site.sh site
#
# Reading the release page needs gh authenticated, which in a workflow is the
# run's own token in GH_TOKEN.
set -eu

site="${1:-site}"
root="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)"

mkdir -p "${site}"
# The generator is run from the repository root, so a relative site path would
# otherwise be resolved against the wrong directory.
site="$(CDPATH='' cd -- "${site}" && pwd)"
cp "${root}/scripts/install.sh" "${root}/scripts/install.ps1" \
	"${root}/scripts/uninstall.sh" "${root}/scripts/uninstall.ps1" "${site}/"

# A landing page, so someone who opens the host in a browser finds out what
# these files are rather than a directory listing or a 404. It is a file rather
# than a heredoc so it can be opened in a browser and edited as a page; nothing
# else on this origin depends on it.
# The page names the command the shell is released as, which is chosen at
# build time (CLI_NAME, as in the Makefile and .goreleaser.yaml).
cli_name="${CLI_NAME:-choreo}"
case "${cli_name}" in
*[!A-Za-z0-9._-]*)
	echo "CLI_NAME must be a plain command name, not ${cli_name}" >&2
	exit 1
	;;
esac
sed "s/{{CLI_NAME}}/${cli_name}/g" "${root}/scripts/site/index.html" >"${site}/index.html"

input="$(mktemp)"
trap 'rm -f "${input}"' EXIT
(cd "${root}" && go run ./cmd/choreo-catalog-input -repo . -out "${input}")
(cd "${root}" && go run ./cmd/choreo-catalog -input "${input}" -out "${site}" -repo .)

echo "assembled the site into ${site}"
