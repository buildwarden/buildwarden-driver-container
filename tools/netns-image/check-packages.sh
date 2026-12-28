#!/bin/sh
# Holds the network isolation image a release built to the source the release
# offers: the packages in it are those of the recipes that the file sources
# pins, at those versions and commits, and no others. Its Containerfile names no
# versions, so apk add takes what Alpine has that day; when Alpine has moved
# one, the release stops here, and nothing is published until sources and
# source-offer.txt have moved too (docs/releasing.md).
#
# Usage: tools/netns-image/check-packages.sh <installed>...
#   <installed>  the image's /lib/apk/db/installed, one for each architecture

set -eu

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

if [ $# -eq 0 ]; then
    echo "Usage: $0 <installed>..." >&2
    exit 2
fi
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

awk '$1 == "recipe" { print $2, $3, $4 }' "$SCRIPT_DIR/sources" | sort >"$TMP/pinned"
for db; do
    # One record for each package, each line a letter, a colon and a value.
    awk '
        function end() { if (o != "") print o, v, c; o = "" }
        /^o:/ { o = substr($0, 3) }
        /^V:/ { v = substr($0, 3) }
        /^c:/ { c = substr($0, 3) }
        /^$/ { end() }
        END { end() }' "$db" | sort -u >"$TMP/image"
    if ! diff "$TMP/pinned" "$TMP/image"; then
        echo "Error: $db is not of the packages tools/netns-image/sources pins:" \
            "< is pinned, > is in the image. Pin what is in the image there, and" \
            "offer it in source-offer.txt" >&2
        exit 1
    fi
    echo "$db: the packages of $(wc -l <"$TMP/image" | tr -d ' ') recipes, each pinned"
done
