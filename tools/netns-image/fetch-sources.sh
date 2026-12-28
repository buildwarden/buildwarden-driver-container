#!/bin/sh
# Downloads the source of the network isolation image, as the file sources pins it,
# into a directory, and checks every file. A release runs it, so that none is
# published with a link that is dead, and whoever pushes a release's tag runs
# it to keep the copy that the release offers for three years
# (docs/releasing.md).
#
# Output, for each recipe:
#   <dir>/<recipe>-<version>/recipe/  the whole recipe directory of Alpine's
#                                     aports at the pinned commit
#   <dir>/<recipe>-<version>/<file>   each upstream file
#   <dir>/licenses/<recipe>-<path>    the licence texts in them
# A file already there is checked and not downloaded again.
#
# Dependencies: curl, git, tar with xz and bzip2, sha512sum or shasum
# Usage: tools/netns-image/fetch-sources.sh <dir>

set -eu

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
APORTS="https://github.com/alpinelinux/aports"

if [ $# -ne 1 ] || [ -z "$1" ]; then
    echo "Usage: $0 <dir>" >&2
    exit 2
fi
mkdir -p "$1/licenses"
DIR="$(cd "$1" && pwd)"
CLONE="$(mktemp -d)"
trap 'rm -rf "$CLONE"' EXIT

fail() {
    echo "Error: $*" >&2
    exit 1
}

# fetch_recipe NAME VERSION COMMIT: git checks what it fetches against the
# commit. The recipe must be the version pinned.
fetch_recipe() {
    echo "Alpine's recipe $1 $2..."
    git init -q "$CLONE/$1"
    git -C "$CLONE/$1" remote add origin "$APORTS"
    git -C "$CLONE/$1" fetch -q --depth 1 --filter=blob:none origin "$3" ||
        fail "$APORTS does not give the commit $3"
    git -C "$CLONE/$1" checkout -q FETCH_HEAD -- "main/$1" ||
        fail "the commit $3 of $APORTS has no main/$1"
    rm -rf "$OUT/recipe"
    cp -R "$CLONE/$1/main/$1" "$OUT/recipe"
    if ! grep -qx "pkgver=${2%-r*}" "$OUT/recipe/APKBUILD" ||
        ! grep -qx "pkgrel=${2##*-r}" "$OUT/recipe/APKBUILD"; then
        fail "the commit $3 of $APORTS builds another version of $1 than $2"
    fi
}

# fetch_file SHA512 URL: the recipe must give the file that sum.
fetch_file() {
    FILE="$OUT/${2##*/}"
    grep -q "^$1  " "$OUT/recipe/APKBUILD" ||
        fail "$OUT/recipe/APKBUILD does not give the sum pinned for $2"
    if [ ! -f "$FILE" ]; then
        echo "Downloading $2..."
        if ! curl -fL --no-progress-meter --retry 3 -o "$FILE.part" "$2"; then
            echo "Error: $2 cannot be downloaded" >&2
            GONE=1
            return
        fi
        mv "$FILE.part" "$FILE"
    fi
    # macOS ships shasum but not sha512sum.
    if command -v sha512sum >/dev/null 2>&1; then
        sum="$(sha512sum <"$FILE")"
    else
        sum="$(shasum -a 512 <"$FILE")"
    fi
    [ "${sum%% *}" = "$1" ] ||
        fail "$FILE is not the file tools/netns-image/sources pins: its SHA-512 is ${sum%% *}"
}

# Set when a file cannot be had. The rest are still tried, so that one run names
# every file that is gone.
GONE=""
# The commands in the loop read nothing: its input is the file sources.
while read -r kind a b c _; do
    case "$kind" in
    '' | '#'*) ;;
    recipe | linked)
        NAME="$a"
        OUT="$DIR/$a-$b"
        mkdir -p "$OUT"
        fetch_recipe "$a" "$b" "$c" </dev/null
        ;;
    file) fetch_file "$a" "$b" </dev/null ;;
    license)
        [ -f "$FILE" ] || continue
        # The path without the archive's own top directory
        text="$(echo "${a#*/}" | tr / -)"
        tar -xOf "$FILE" "$a" >"$DIR/licenses/$NAME-$text" </dev/null ||
            fail "$FILE has no $a"
        ;;
    *) fail "tools/netns-image/sources has a line that starts with $kind" ;;
    esac
done <"$SCRIPT_DIR/sources"
[ -z "$GONE" ] || fail "a release must link and offer every file above"

echo "Every pinned source file is in $DIR"
