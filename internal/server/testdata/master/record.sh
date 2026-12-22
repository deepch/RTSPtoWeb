#!/bin/sh
# Records the answers of RTSPtoWeb master (ce4559e) to the API steps, the
# golden files of api_golden_test.go. Usage, from a master build:
#   record.sh <master-binary> <config.json> <steps.json> > golden.json
# The config is copied to a temporary directory, master saves into it.
set -eu
bin=$1 cfg=$2 steps=$3
dir=$(mktemp -d)
cp "$cfg" "$dir/config.json"
(cd "$dir" && exec "$bin" -config config.json >"$dir/log" 2>&1) &
pid=$!
trap 'kill $pid 2>/dev/null; wait $pid 2>/dev/null; rm -rf "$dir"' EXIT
sleep 1
kill -0 $pid || { cat "$dir/log" >&2; exit 1; }
n=$(jq length "$steps")
i=0
echo "["
while [ $i -lt $n ]; do
	step=$(jq -c ".[$i]" "$steps")
	method=$(echo "$step" | jq -r .method)
	path=$(echo "$step" | jq -r .path)
	set -- -s -o "$dir/body" -D "$dir/head" -w '%{http_code}' -X "$method"
	if [ "$(echo "$step" | jq 'has("body")')" = true ]; then
		echo "$step" | jq -j .body >"$dir/req"
		set -- "$@" -H 'Content-Type: application/json' --data-binary "@$dir/req"
	fi
	if [ "$(echo "$step" | jq 'has("user")')" = true ]; then
		set -- "$@" -u "$(echo "$step" | jq -r .user):$(echo "$step" | jq -r .password)"
	fi
	code=$(curl "$@" "http://127.0.0.1:18083$path")
	ctype=$(grep -i '^content-type:' "$dir/head" | sed 's/^[^:]*: *//' | tr -d '\r' || true)
	[ $i -gt 0 ] && echo ","
	echo "$step" | jq --argjson code "$code" --arg ctype "$ctype" --rawfile resp "$dir/body" \
		'. + {code: $code, content_type: $ctype, response: $resp}'
	i=$((i + 1))
done
echo "]"
