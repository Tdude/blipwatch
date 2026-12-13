#!/bin/sh
# Removes what one version of blipwatch has installed or built in this folder, so the other can be
# used alone. Usage:
#   scripts/clean.sh python|go            show what would be removed
#   scripts/clean.sh python|go --yes      remove it
#   add --docker to also stop and remove that version's container and image
# Never touched: data/ (accounts, rules, recordings), .env, Docker volumes, the source of either
# version, and the caches uv and Go keep outside this folder for all projects.
set -eu

cd "$(dirname "$0")/.."
version="${1:-}"
[ $# -gt 0 ] && shift
really=no
docker=no
for word in "$@"; do
    case "$word" in
        --yes) really=yes ;;
        --docker) docker=yes ;;
        *) version="" ;;
    esac
done

case "$version" in
    python)
        paths=".venv .pytest_cache $(find src tests scripts -type d -name __pycache__ 2>/dev/null | tr '\n' ' ')"
        compose="compose.yaml"
        ;;
    go)
        paths="blipwatch blipwatch.exe dist"
        compose="compose.go.yaml"
        ;;
    *)
        sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'
        exit 2
        ;;
esac

found=""
for path in $paths; do
    [ -e "$path" ] && found="$found $path"
done

if [ -z "$found" ] && [ "$docker" = no ]; then
    echo "nothing of the $version version to remove here"
    exit 0
fi
for path in $found; do
    echo "$([ "$really" = yes ] && echo removing || echo would remove): $path ($(du -sh "$path" | cut -f1 | tr -d ' '))"
done
[ "$docker" = yes ] && echo "$([ "$really" = yes ] && echo removing || echo would remove): the container and image of $compose (its volume is kept)"

if [ "$really" = no ]; then
    echo "nothing removed. Run again with --yes to remove."
    exit 0
fi
for path in $found; do
    rm -rf -- "$path"
done
if [ "$docker" = yes ]; then
    docker compose -f "$compose" down --rmi local
fi
echo "done. data/ and .env are as they were."
