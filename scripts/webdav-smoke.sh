#!/bin/sh
set -eu

: "${SMOKE_DAV_URL:?set the account DAV base URL, such as https://example.com/dav/alice/}"
: "${SMOKE_DAV_USER:?set the DAV username}"
: "${SMOKE_DAV_PASSWORD:?set the DAV password}"

authorization=$(printf '%s:%s' "$SMOKE_DAV_USER" "$SMOKE_DAV_PASSWORD" | base64 | tr -d '\r\n')
collection=${SMOKE_DAV_URL%/}/zotero/
scratch=$(mktemp -d "${TMPDIR:-/tmp}/webdav-smoke.XXXXXXXXXX")
probe=$collection${scratch##*/}.prop
created=0

dav_curl() {
    printf 'header = "Authorization: Basic %s"\n' "$authorization" |
        curl --disable --config - --proto '=http,https' --silent --show-error \
            --connect-timeout 5 --max-time 20 "$@"
}

cleanup() {
    if [ "$created" -eq 1 ]; then
        dav_curl --fail --output /dev/null --request DELETE "$probe" ||
            printf 'Could not remove the smoke probe %s\n' "$probe" >&2
    fi
    # Remove the directory wholesale: rmdir fails on anything the test leaves
    # behind, and a cleanup failure would mask the smoke result.
    rm -rf "$scratch"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

expect() {
    expected=$1
    method=$2
    shift 2
    actual=$(dav_curl --request "$method" --output "$scratch/response" --write-out '%{http_code}' "$@")
    if [ "$actual" != "$expected" ]; then
        printf '%s returned HTTP %s, expected %s\n' "$method" "$actual" "$expected" >&2
        exit 1
    fi
}

expect 200 OPTIONS --dump-header "$scratch/headers" "$collection"
if ! grep -qi '^DAV:' "$scratch/headers"; then
    printf 'OPTIONS response is missing the DAV header\n' >&2
    exit 1
fi
expect 207 PROPFIND --header 'Depth: 0' "$collection"
expect 404 GET "$probe"

printf '<properties version="1"><mtime>1</mtime></properties>\n' >"$scratch/payload"
expect 201 PUT --header 'If-None-Match: *' --upload-file "$scratch/payload" "$probe"
created=1
expect 200 GET "$probe"
if ! cmp -s "$scratch/payload" "$scratch/response"; then
    printf 'Downloaded probe differs from the uploaded file\n' >&2
    exit 1
fi
expect 204 DELETE "$probe"
created=0
expect 404 GET "$probe"

printf 'WebDAV smoke test passed\n'
