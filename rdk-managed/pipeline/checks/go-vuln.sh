#!/usr/bin/env bash
# go-vuln.sh: asks Go's vulnerability database about every Go module that git tracks,
# with govulncheck. It fails for a vulnerability that the code can reach, in a dependency
# or in Go's own library, and only mentions one that it cannot. The packages in
# rdk-managed count, as they are what is deployed. Run it with code-checks.sh. Generated
# by rdk: do not edit.
#
# .govulncheck-accept, in the root of the repository, has the vulnerabilities that the
# project accepts for now, one on each line: GO-2026-1234 2026-12-31 the reason. The date
# is the last day that it is accepted. Empty lines and lines that begin with # do not count.
#
# GOVULNDB can be the URL of another copy of the database.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=../checks-lib.sh
. "$here/../checks-lib.sh"

version=v1.11.0
accept_file=.govulncheck-accept

trap 'exit 130' INT
need jq
work=$(mktemp -d) || stop "could not make a temporary directory"
trap 'rm -rf -- "$work"' EXIT

# --- what is accepted ---

# accepted has an id and a date on each line.
accepted=
line_format='^(GO-[0-9]{4}-[0-9]+)[[:space:]]+([0-9]{4}-[0-9]{2}-[0-9]{2})[[:space:]]+[^[:space:]]'
if [ -e "$accept_file" ]; then
  number=0
  bad=
  while IFS= read -r line || [ -n "$line" ]; do
    number=$((number + 1))
    line=${line%$'\r'}
    case $line in
      *[![:space:]]*) ;;
      *) continue ;;
    esac
    case $line in '#'*) continue ;; esac
    if ! [[ $line =~ $line_format ]]; then
      bad+="$accept_file:$number: a line is an id, a date and a reason, such as: GO-2026-1234 2026-12-31 there is no release with the fix yet"$'\n'
      continue
    fi
    id=${BASH_REMATCH[1]}
    until=${BASH_REMATCH[2]}
    if ! jq -en --arg day "$until" '($day | strptime("%Y-%m-%d") | mktime | strftime("%Y-%m-%d")) == $day' >/dev/null 2>&1; then
      bad+="$accept_file:$number: there is no day $until"$'\n'
      continue
    fi
    case $accepted in
      *"$id "*) bad+="$accept_file:$number: $id is there twice"$'\n' ;;
      *) accepted+="$id $until"$'\n' ;;
    esac
  done <"$accept_file"
  if [ -n "$bad" ]; then
    printf '%s' "$bad"
    stop "$accept_file cannot be used: correct the lines above"
  fi
fi
today=$(date -u +%Y-%m-%d)

# --- govulncheck ---

go_modules
if [ -z "$modules" ]; then
  echo "no go.mod is tracked by git, so there is no Go code to check"
  exit 0
fi

# install_govulncheck sets govulncheck to the program, built with the Go version that the
# module in the current directory uses: one that was built with an older Go cannot read
# the code of a newer one. Go checks it with the checksum database.
install_govulncheck() {
  local go dir new
  go=$(go env GOVERSION) || return 1
  case $go in
    go[0-9]*) go=${go%%[ -]*} ;;
    *) go=local ;; # built from Go's own sources
  esac
  dir=$(tools_dir) || return 1
  govulncheck=$dir/govulncheck-$version-$go/govulncheck
  [ ! -x "$govulncheck" ] || return 0
  echo "installing govulncheck $version, with $go"
  # Beside its place and then moved, as another run may be doing the same.
  new=$(mktemp -d "$dir/.new.XXXXXX") || return 1
  if ! (cd "$new" && GOTOOLCHAIN=$go+auto GOFLAGS='' GOWORK=off GOBIN=$new go install "golang.org/x/vuln/cmd/govulncheck@$version") ||
    ! mkdir -p "$(dirname "$govulncheck")" || ! mv -f -- "$new/govulncheck" "$govulncheck"; then
    rm -rf -- "$new"
    return 1
  fi
  rm -rf -- "$new"
}

# In JSON, govulncheck exits with 0 whatever it finds, so anything else is a failure to
# look. What it prints counts only if it is whole: the settings, what it looked at, and
# for each finding the vulnerability. Then this prints for each vulnerability a line of
# its id, whether the code reaches it, and what to say about it.
# shellcheck disable=SC2016 # jq's own variables
findings='
  def one_line: tostring | gsub("[\\s\\p{Cc}]+"; " ");
  if ([.[] | select(.config)] | length) != 1 or ([.[] | select(.SBOM)] | length) != 1 then error("it is not whole") else . end
  | if any(.[] | .config // empty; .scan_level != "symbol" or .scan_mode != "source") then error("it is another sort of scan") else . end
  | (reduce (.[] | .osv // empty) as $o ({}; .[$o.id] = $o)) as $known
  | [.[] | .finding // empty]
  | if any(.[]; (.osv | type) != "string" or $known[.osv] == null or (.trace | type) != "array" or .trace == []) then error("a finding is not whole") else . end
  | group_by(.osv)[]
  | .[0].osv as $id
  | ([.[] | select(.trace[0].function)]) as $called
  | ($called + .)[0] as $f
  | ($f.trace[0]) as $in
  | [ $id,
      (if $called == [] then "no" else "yes" end),
      ($known[$id].summary // $known[$id].details // "" | one_line | .[0:200]),
      "\($in.module)\(if $in.version then "@" + $in.version else "" end)",
      (if ($f.fixed_version // "") == "" then "no version has the fix yet"
       elif $in.module == "stdlib" then "fixed in Go \($f.fixed_version | ltrimstr("v")): raise the go line of go.mod"
       else "fixed in \($f.fixed_version): go get \($in.module)@\($f.fixed_version), then go mod tidy" end | one_line),
      ([$f.trace | reverse | .[] | select(.function) | "\(.package | split("/") | last).\(if .receiver then .receiver + "." else "" end)\(.function | sub("\\[.*"; ""))"]
        | (if length > 7 then .[0:3] + ["..."] + .[-3:] else . end) | join(" -> ") | one_line)
    ]
  | map(if . == "" then "-" else . end) | @tsv
'

# go_module checks the module in the current directory. It returns 1 if it could not. The
# lines go to the file found.
go_module() {
  local packages
  packages=$(go list ./...) || return 1
  if [ -z "$packages" ]; then
    echo "it has no Go packages yet, so there is nothing to check"
    return 0
  fi
  install_govulncheck || return 1
  if ! "$govulncheck" ${GOVULNDB:+-db "$GOVULNDB"} -format json ./... >"$work/json"; then
    echo "govulncheck could not look. It needs https://vuln.go.dev, and the modules in go.mod"
    return 1
  fi
  if ! jq -rs "$findings" "$work/json" >"$work/lines"; then
    echo "govulncheck gave an answer that this cannot read, so nothing is known about this module"
    return 1
  fi
  while IFS= read -r line; do printf '%s\t%s\n' "$1" "$line"; done <"$work/lines" >>"$work/found"
}

: >"$work/found"
failed=
while IFS= read -r dir; do
  [ -n "$dir" ] || continue
  echo "== the Go module of $(module_file "$dir")"
  (cd "$dir" && go_module "$dir" </dev/null) || failed+=" $(module_file "$dir")"
done <<<"$modules"

# --- what it found ---

reached=' '
unreached=' '
bad=' '
tab=$'\t'
while IFS=$tab read -r dir id called summary module fix trace; do
  [ -n "$dir" ] || continue
  if [ "$called" = no ]; then
    case $unreached in *" $id "*) ;; *) unreached+="$id " ;; esac
    continue
  fi
  case $reached in *" $id "*) ;; *) reached+="$id " ;; esac
  until=$(while read -r name day; do if [ "$name" = "$id" ]; then echo "$day"; fi; done <<<"$accepted")
  if [ -n "$until" ] && ! [[ $today > $until ]]; then
    echo "$id is accepted until $until: $summary"
    continue
  fi
  case $bad in *" $id "*) ;; *) bad+="$id " ;; esac
  printf '\n%s: %s\n' "$id" "$summary"
  [ -z "$until" ] || echo "  it was accepted until $until, which has passed"
  printf '  in %s, which the module of %s uses\n  %s\n  the code reaches it: %s\n  https://pkg.go.dev/vuln/%s\n' "$module" "$(module_file "$dir")" "$fix" "$trace" "$id"
done <"$work/found"

others=
for id in $unreached; do
  case $reached in *" $id "*) ;; *) others+=" $id" ;; esac
done
if [ -n "$others" ]; then echo "in modules that are used, but not reached by the code, so there is nothing to do:$others"; fi

if [ -z "$failed" ]; then
  while read -r id until; do
    [ -n "$id" ] || continue
    case $reached in *" $id "*) ;; *) echo "$accept_file has $id, which the code does not reach: the line can go" ;; esac
  done <<<"$accepted"
fi

how="To accept one for now, add a line to $accept_file: its id, the last day that you accept it, and the reason, such as: GO-2026-1234 2026-12-31 there is no release with the fix yet"
if [ -n "$failed" ]; then
  stop "these Go modules could not be checked for vulnerabilities:$failed. See above.$([ "$bad" = ' ' ] || printf ' And the code reaches:%s. Raise the versions, as above. %s' "${bad% }" "$how")"
fi
if [ "$bad" != ' ' ]; then
  stop "the code reaches vulnerabilities:${bad% }. Raise the versions, as above. $how"
fi
echo "the code reaches no vulnerability that is not accepted"
