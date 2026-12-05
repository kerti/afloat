#!/bin/sh
# Writes the licence notices the image's binary and bundled frontend owe, to
# stdout. Run by the Dockerfile's build stages, so the file always matches the
# build; nothing is committed and nothing is checked for drift (#220 Part C).
# POSIX sh plus the toolchain each stage already has: node and npm in the
# frontend stage, go in the backend stage. No dependency is added.
#
#   third-party-notices.sh frontend <frontend-dir>   npm production tree, Workbox, font, shadcn
#   third-party-notices.sh go <backend-dir>          Go modules linked into ./cmd/afloat, Go itself
set -eu

die() {
	echo "third-party-notices: $*" >&2
	exit 1
}

rule() {
	printf '\n================================================================================\n%s\n================================================================================\n\n' "$1"
}

# Prints the licence, copying and notice files of a directory, or says there
# are none so a gap is visible in the output rather than silent.
license_files() {
	found=0
	for f in "$1"/LICEN[CS]E* "$1"/COPYING* "$1"/NOTICE* "$1"/licen[cs]e* "$1"/copying* "$1"/notice*; do
		[ -f "$f" ] || continue
		case " $seen " in *" $f "*) continue ;; esac
		seen="$seen $f"
		found=1
		printf -- '--- %s ---\n' "$(basename "$f")"
		cat "$f"
		printf '\n'
	done
	[ "$found" = 1 ] || printf '(no licence file is shipped in this package)\n\n'
}

go_notices() {
	cd "$1"
	raw=$(mktemp)
	list=$(mktemp)
	trap 'rm -f "$raw" "$list"' EXIT
	# Its own status, not the pipeline's: sort would hide a go list failure.
	go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/afloat >"$raw" ||
		die "go list failed"
	sort -u "$raw" >"$list"
	[ -s "$list" ] || die "go list named no modules; the binary links at least one"
	printf 'Go modules linked into the afloat binary\n'
	while read -r path version dir; do
		seen=""
		rule "$path $version"
		license_files "$dir"
	done <"$list"
	rule "Go standard library and runtime ($(go env GOVERSION))"
	cat "$(go env GOROOT)/LICENSE"
}

frontend_notices() {
	cd "$1"
	list=$(mktemp)
	trap 'rm -f "$list"' EXIT
	# npm ls exits non-zero for problems such as an unmet peer dependency while
	# still printing the tree, so the status is not the test: an empty list or
	# one without react is. A stub that fails and prints nothing fails that.
	npm ls --omit=dev --all --parseable >"$list" 2>/dev/null || true
	[ -s "$list" ] || die "npm ls printed nothing"
	grep -q '/node_modules/react$' "$list" || die "npm ls does not list react"
	# A package the lockfile marks dev or devOptional is in the tree only as an
	# optional peer of a production package (typescript, via i18next): it is
	# not installed for a production consumer and nothing of it is bundled.
	prod=$(mktemp)
	trap 'rm -f "$list" "$prod"' EXIT
	sort -u "$list" | node -e '
const lock = require(process.argv[1]).packages;
const root = process.cwd();
for (const dir of require("fs").readFileSync(0, "utf8").split("\n").filter(Boolean)) {
  if (dir === root) continue;
  const e = lock[dir.slice(root.length + 1)];
  if (!e || e.dev || e.devOptional) continue;
  console.log(dir);
}' "$(pwd)/package-lock.json" >"$prod"
	[ -s "$prod" ] || die "no production packages after the lockfile filter"
	printf 'npm packages in the frontend production dependency tree (npm ls --omit=dev --all)\n'
	while read -r dir; do
		seen=""
		spdx=$(node -p 'const p=require(process.argv[1]);p.name+" "+p.version+" ("+(p.license||"no licence field")+")"' "$dir/package.json")
		rule "$spdx"
		license_files "$dir"
	done <"$prod"

	rule 'Addendum: what ships in the build without being a production dependency'
	printf 'Workbox, emitted by vite-plugin-pwa into the service worker and its runtime chunks.\n'
	printf 'The packages below are the ones the built files name; the list is read from them.\n\n'
	pkgs=$(
		{
			grep -oh 'workbox:[a-z-]*:[0-9.]*' dist/*.js | cut -d: -f2 | sed 's/^/workbox-/'
			ls dist/assets 2>/dev/null | grep -o '^workbox-window' || true
		} | sort -u
	)
	[ -n "$pkgs" ] || {
		echo "no Workbox markers found in dist: the addendum would be wrong" >&2
		exit 1
	}
	for p in $pkgs; do
		[ -f "node_modules/$p/package.json" ] || die "dist names $p but node_modules/$p/package.json is missing"
		version=$(node -p 'require(process.argv[1]).version' "$(pwd)/node_modules/$p/package.json")
		seen=""
		rule "$p ($version)"
		license_files "node_modules/$p"
	done

	rule 'Addendum: Tailwind CSS (build tool; its generated base styles are in the bundled stylesheet)'
	[ -f node_modules/tailwindcss/package.json ] || die "node_modules/tailwindcss is missing"
	printf 'tailwindcss %s\n\n' "$(node -p 'require(process.argv[1]).version' "$(pwd)/node_modules/tailwindcss/package.json")"
	[ -f node_modules/tailwindcss/LICENSE ] || die "node_modules/tailwindcss/LICENSE is missing"
	cat node_modules/tailwindcss/LICENSE

	rule 'Addendum: react-remove-scroll-bar (bundled; its package ships no licence file)'
	cat <<'RRSBEOF'
MIT License

Copyright (c) 2025 Anton Korzunov <thekashey@gmail.com>

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
RRSBEOF

	rule 'Addendum: Plus Jakarta Sans (font files bundled by hand)'
	cat src/styles/fonts/OFL.txt

	rule 'Addendum: shadcn/ui (component code under src/components/ui, copied in by the shadcn CLI)'
	cat <<'SHADCN'
MIT License

Copyright (c) 2023 shadcn

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
SHADCN
}

case "${1:-}" in
go) go_notices "${2:?backend dir}" ;;
frontend) frontend_notices "${2:?frontend dir}" ;;
*)
	echo "usage: $0 go <backend-dir> | frontend <frontend-dir>" >&2
	exit 2
	;;
esac
