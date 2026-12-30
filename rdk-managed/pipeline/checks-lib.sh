# shellcheck shell=bash
# Shared by the code checks in checks/, which source it from the root of the repository,
# and by install-tool.sh. People's laptops use it too, so it keeps to bash 3.2. Generated
# by rdk: do not edit.

checks_lib_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=lib.sh
. "$checks_lib_dir/lib.sh"

# config is where rdk's own settings for the tools are.
# shellcheck disable=SC2034 # used by the scripts that source this file
config=$checks_lib_dir/config

# tools_dir prints the directory that the tools are kept in: the job's temporary one in
# the pipeline, and the user's cache on a laptop, where it can be deleted at any time.
tools_dir() {
  local dir=${XDG_CACHE_HOME:-}
  if [ -n "${RUNNER_TEMP:-}" ]; then
    dir=$RUNNER_TEMP/rdk-tools
  else
    case $dir in
      /*) ;;
      *) dir=${HOME:?HOME is not set}/.cache ;;
    esac
    dir=$dir/rdk/tools
  fi
  mkdir -p -- "$dir" || return 1
  printf '%s\n' "$dir"
}

# fetch_tools <tool>... installs tools at the same time, so that tool, after it, has
# nothing to wait for.
fetch_tools() {
  local name pid pids='' failed=no
  for name in "$@"; do
    "$checks_lib_dir/install-tool.sh" "$name" >/dev/null &
    pids+=" $!"
  done
  for pid in $pids; do wait "$pid" || failed=yes; done
  [ "$failed" = no ] || exit 1 # each has said what is wrong
}

# tool <tool> prints the path of a tool, which it installs if it is not there. One that is
# on the PATH is not used: the results are then the same everywhere.
tool() { "$checks_lib_dir/install-tool.sh" "$1"; }

# advise <tool> <path> prints how to name a tool in advice: its path on a laptop, where it
# can be run, and its name in the pipeline, whose path is of no use to who reads the log.
advise() { if [ -n "${RUNNER_TEMP:-}" ]; then printf '%s' "$1"; else printf '%s' "$2"; fi; }

# module_file <directory> prints the go.mod of a module, as "." alone says little.
module_file() { if [ "$1" = . ]; then echo go.mod; else echo "$1/go.mod"; fi; }

# forget_settings <prefix>... unsets the environment variables that begin with these. A
# tool that reads its options from them would do something else on each computer.
forget_settings() {
  local prefix name
  for prefix in "$@"; do
    for name in $(compgen -e "$prefix" || true); do unset "$name"; done
  done
}

# read_accepted <file> <expression for an id> <a line as an example> reads the file in the root
# of the repository that has the vulnerabilities that the project accepts for now. Each line
# is an id, the last day that it is accepted, and a reason. It sets accepted to an id and a
# day on each line.
read_accepted() {
  local file=$1 format='^('$2')[[:space:]]+([0-9]{4}-[0-9]{2}-[0-9]{2})[[:space:]]+[^[:space:]]'
  local number=0 bad='' line id until
  accepted=
  [ -e "$file" ] || return 0
  while IFS= read -r line || [ -n "$line" ]; do
    number=$((number + 1))
    line=${line%$'\r'}
    case $line in
      *[![:space:]]*) ;;
      *) continue ;;
    esac
    case $line in '#'*) continue ;; esac
    if ! [[ $line =~ $format ]]; then
      bad+="$file:$number: a line is an id, a date and a reason, such as: $3"$'\n'
      continue
    fi
    id=${BASH_REMATCH[1]}
    until=${BASH_REMATCH[$((${#BASH_REMATCH[@]} - 1))]} # the ids can have groups of their own
    if ! jq -en --arg day "$until" '($day | strptime("%Y-%m-%d") | mktime | strftime("%Y-%m-%d")) == $day' >/dev/null 2>&1; then
      bad+="$file:$number: there is no day $until"$'\n'
      continue
    fi
    case $'\n'$accepted in
      *$'\n'"$id "*) bad+="$file:$number: $id is there twice"$'\n' ;;
      *) accepted+="$id $until"$'\n' ;;
    esac
  done <"$file"
  if [ -n "$bad" ]; then
    printf '%s' "$bad"
    stop "$file cannot be used: correct the lines above"
  fi
}

# accepted_until <id> prints the last day that an id is accepted, or nothing.
accepted_until() {
  local name day
  while read -r name day; do if [ "$name" = "$1" ]; then echo "$day"; fi; done <<<"$accepted"
}

# own_config <file>... sets own to the first of these that is in the root of the
# repository, and to nothing if none is, and says whose settings are used.
# shellcheck disable=SC2034 # own is for the scripts that source this file
own_config() {
  local file
  own=
  for file in "$@"; do
    if [ -f "$file" ]; then
      own=$file
      echo "using this repository's own settings, $file"
      return 0
    fi
  done
  echo "using rdk's settings, as there is no $1"
}

# tracked_files <pathspec>... sets files to the files that git tracks and that are here,
# in the repository. Those in rdk-managed, testdata and vendor directories are left out,
# and so are links, as what they lead to is either tracked itself or not here.
tracked_files() {
  need git
  local file list
  files=()
  list=$(mktemp) || stop "could not make a temporary file"
  if ! git ls-files -z -- "$@" >"$list"; then
    rm -f -- "$list"
    stop "git could not list the files of $PWD"
  fi
  while IFS= read -r -d '' file; do
    case /$file in
      /rdk-managed/* | */testdata/* | */vendor/*) continue ;;
    esac
    if [ -f "$file" ] && [ ! -L "$file" ]; then files+=("$file"); fi
  done <"$list"
  rm -f -- "$list"
}

# go_modules sets modules to the directory of every Go module, one on each line. A module
# is a go.mod that git tracks, so not one that is ignored, and not one in a testdata or
# vendor directory.
go_modules() {
  need git
  local list file dir
  modules=
  list=$(git -c core.quotePath=false ls-files -- go.mod '*/go.mod') || stop "git could not list the files of $PWD"
  while IFS= read -r file; do
    case /$file in
      / | */testdata/* | */vendor/*) continue ;;
      '/"'*) stop "a directory with a go.mod has a name that this cannot read, so it was not checked: $file" ;; # git quotes such a name
    esac
    if [ ! -f "$file" ]; then
      echo "$file is in git but not here, so it was skipped"
      continue
    fi
    need go
    dir=$(dirname "$file")
    modules+=$dir$'\n'
  done <<<"$list"
}
