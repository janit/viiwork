#!/usr/bin/env bash
# Print a release's notes: the body of its "## VERSION" section in
# CHANGELOG.md, up to the next "## " heading, with leading and trailing blank
# lines trimmed and each paragraph or list item joined onto one line: GitHub
# renders every newline in a release body as a line break, so the changelog's
# wrapping would show. Code blocks and tables are kept as they are. Fails when
# the section is missing or empty, so a release is never published with notes
# that say nothing.
#
#	scripts/release-notes.sh VERSION [CHANGELOG]
#
# The release workflow uses it for the notes of a new release, and
# release-sign.sh for the notes of a signed one. docs/releases.md.
set -euo pipefail
if [ $# -lt 1 ] || [ $# -gt 2 ]; then
	echo "usage: release-notes.sh VERSION [CHANGELOG]" >&2
	exit 2
fi
tag=$1
changelog=${2:-CHANGELOG.md}
if ! printf '%s' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$'; then
	echo "release-notes.sh: not a release version: $tag" >&2
	exit 2
fi
notes=$(awk -v h="## $tag" '
	$0 == h { on = 1; next }
	on && /^## / { exit }
	on { print }
' "$changelog" | awk '
	# Unwrap: a line continues the one before it unless either is blank, a
	# heading, a table row or a fence, or it starts a list item.
	/^ *```/ { flush(); print; fence = !fence; next }
	fence { print; next }
	/^$/ || /^#/ || /^\|/ { flush(); print; next }
	{
		t = $0; sub(/^ +/, "", t)
		if (buf != "" && t !~ /^([-*+]|[0-9]+\.) /) { buf = buf " " t; next }
		flush(); buf = $0
	}
	function flush() { if (buf != "") print buf; buf = "" }
	END { flush() }
' | sed -e '/./,$!d' | sed -e ':a' -e '/^\n*$/{$d;N;ba' -e '}')
if [ -z "$notes" ]; then
	echo "release-notes.sh: no \"## $tag\" section with text in $changelog" >&2
	exit 1
fi
printf '%s\n' "$notes"
