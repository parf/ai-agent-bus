#!/usr/bin/env bash
# Exercise clean.sh in throwaway repositories under tmp/, never on the real one.
# Run: bash .ai-team/tests/clean-test.sh [clean.sh]
#      bash .ai-team/tests/clean-test.sh --mutants [case]   (each mutant must fail its named case; fields split at @, \n is a line break)
set -uo pipefail
self=$(readlink -f "$0")
tree=$(cd "$(dirname "$self")/../.." && pwd)
script=$tree/.ai-team/clean.sh
mkdir -p "$tree/tmp"
d=$(mktemp -d "$tree/tmp/clean-test.XXXXXX") || exit 2
trap 'rm -rf "$d"' EXIT

if [[ ${1:-} == --mutants ]]; then
  bad=0
  while IFS=@ read -r want from to; do
    [[ -n $want && $want == ${2:-*} ]] || continue
    FROM=$from TO=$to python3 -c 'import os,sys
s=open(sys.argv[1]).read(); a=os.environ["FROM"].replace("\\n","\n")
sys.exit("mutant applies %d times: %s" % (s.count(a), a)) if s.count(a) != 1 else open(sys.argv[2],"w").write(s.replace(a,os.environ["TO"]))' "$script" "$d/mutant.sh" || { bad=1; continue; }
    bash -n "$d/mutant.sh" || { echo "BROKEN $want"; bad=1; continue; }
    if bash "$self" "$d/mutant.sh" >"$d/out" 2>&1 || ! grep -q "^FAIL $want:" "$d/out"; then
      echo "SURVIVED $want: $from"; bad=1
    else
      echo "KILLED $want"
    fi
  done <<'EOF'
relative@[[ $path == /* ]] || refuse@[[ $path == /* ]] || path=$main/$path; [[ -n $path ]] || refuse
link@[[ $(realpath -m -- "$path") == "$path" ]]@true
linked-folder@[[ $(realpath -m -- "$path") == "$path" ]]@[[ ! -L $path ]]
tmp-itself@[[ $path != "$main/tmp" ]]@true
outside@[[ $dir != "$path" && $dir != */* ]]@dir=${path##*/}; true
nested@[[ $dir != "$path" && $dir != */* ]]@[[ $dir != "$path" ]]
unregistered@((at > 0)) ||@((at > 0)) || ((at = 1)) ||
other-role-path@[[ $dir == "$role-"* ]]@true
longer-role@[[ $dir == "$role-"* ]]@[[ $dir == "$role"* ]]
other-role-branch@[[ -z $branch || $branch == "$role/"* ]]@true
no-name@name=${AGENT_BUS_NAME:-}@name=${AGENT_BUS_NAME:-#ab-w2b}
no-session-file@[[ -n ${AGENT_BUS_SESSION_FILE:-} ]] || refuse "this session has no AGENT_BUS_SESSION_FILE@[[ -n ${AGENT_BUS_SESSION_FILE:-} ]] || refuse "unknown
name-mismatch@[[ $filed == "$name" ]]@true
not-in-roster@$1 == r { ok = 1 }@{ ok = 1 }
locked@((!locks[at]))@true
missing-folder@[[ -d $path ]]@true
broken-git@rev-parse --show-toplevel 2>/dev/null) == "$path" ]]@rev-parse --show-toplevel 2>/dev/null) ]]
nested-ignored@[[ $other != "$path/"* ]]@true
nested-visible@[[ $other != "$path/"* ]]@true
nested-repo-ignored@[[ -z $found ]]@true
nested-repo-visible@[[ -z $found ]]@true
nested-repo-ignored@-mindepth 2 -name@-mindepth 2 -maxdepth 2 -name
search-fails@-print -quit) || refuse@-print -quit) || true || refuse
late-worktree@no_checkout_inside\nforce=()@force=()
late-repo@no_checkout_inside\nforce=()@force=()
late-worktree@  read_worktrees || refuse "cannot read git worktree list"\n  for@  for
ignored@[[ -z $ignored ]] || ((discard_ignored))@true
ignored@((discard_ignored)) ||@((discard_ignored || discard || unmerged)) ||
flags-apart@[[ -z $changed ]] || ((discard))@[[ -z $changed ]] || ((discard || discard_ignored))
discard-ignored@--discard-ignored) discard_ignored=1@--discard-ignored) discard_ignored=0
ignored-odd-name@elif [[ -L $path/$file &&@elif [[ ( -n $links || -L $path/$file ) &&
node-modules@elif [[ -L $path/$file &&@elif [[ -z $path &&
python-cache@if python_cache "$path/$file"@if false
cache-with-note@! \( -type f -name '*.pyc' \) -print@-name none -print
cache-with-link@! \( -type f -name@! \( -name
cache-is-link@&& ${file##*/} != __pycache__ ]]@]]
cache-is-link@[[ ! -L $file ]] || return 1@true
pyc-is-link@[[ ! -L $file ]] || return 1@true
pyc-is-link@ && $file != *.pyc@
cache-is-file@[[ -d $file && -z $other ]]@[[ -z $other ]]
pyc-is-folder@*.pyc) [[ -f $file ]]@*.pyc) true
cache-with-repo@[[ -z $found ]]@true
status-fails@--ignored) || refuse@--ignored) || true || refuse
uncommitted@[[ -z $changed ]] || ((discard)) || refuse@[[ -z $changed ]] || refuse=1 || refuse
untracked@--untracked-files=all@--untracked-files=no
hidden-untracked@--untracked-files=all @
unmerged@[[ -z $missing ]] || ((unmerged)) || refuse@[[ -z $missing ]] || refuse=1 || refuse
merge-commit@[[ -z $merges ]] || missing+=@[[ -z $merges ]] || merges+=
landed@cherry -v refs/heads/main "$head"@log --format='+ %H' "refs/heads/main..$head"
flags-apart@[[ -z $missing ]] || ((unmerged))@[[ -z $missing ]] || ((unmerged || discard))
flags-apart@[[ -z $changed ]] || ((discard))@[[ -z $changed ]] || ((discard || unmerged))
shows-only@((remove)) || {@true || {
discard@force=(--force)@force=()
git-env@unset "$v"@true
last-line@echo "removed worktree $path@echo "removed worktree"; : "$path
two-paths@{ echo "clean.sh: one worktree at a time" >&2; exit 2; }@true
EOF
  exit "$bad"
fi

[[ -z ${1:-} ]] || script=$(readlink -f "$1")
for v in $(compgen -e GIT_) $(compgen -e AGENT_BUS_); do unset "$v"; done
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
g() { git -C "$repo" -c user.name=t -c user.email=t@example.com "$@"; }
fail=0 count=0
bad() { echo "FAIL $label: $1"; fail=1; }

# begin: a fresh repository with one landed worktree of this role, one of another role, and one stale entry.
begin() {
  label=$1 count=$((count + 1)) repo=$d/$count/repo name='#ab-w2b' filed='#ab-w2b' cwd=$d
  mkdir -p "$repo/.ai-team" "$repo/tmp"
  git init -q -b main "$repo"
  cp "$script" "$repo/.ai-team/clean.sh"
  printf 'w2b x Worker\nw2b2 x Worker\nw2a x Worker\n' >"$repo/.ai-team/roster"
  printf 'tmp/\nnode_modules\n__pycache__\n*.pyc\n' >"$repo/.gitignore"
  g add . && g commit -qm base
  own=$repo/tmp/ab-w2b-one other=$repo/tmp/ab-w2a-one stale=$repo/tmp/ab-w2a-stale
  g worktree add -q -b ab-w2b/one "$own"
  g worktree add -q -b ab-w2a/one "$other"
  g worktree add -q -b ab-w2a/stale "$stale" && rm -rf "$stale"
}
commit() { echo "$2" >"$1/$2" && git -C "$1" add "$2" && git -C "$1" -c user.name=t -c user.email=t@example.com commit -qm "add $2"; }
clean() {
  local file=()
  [[ -z $filed ]] || { printf '{"AGENT_BUS_NAME":"%s"}' "$filed" >"$d/session.json"; file=(AGENT_BUS_SESSION_FILE="$d/session.json"); }
  before=$(g worktree list --porcelain)
  out=$(cd "$cwd" && env ${name:+AGENT_BUS_NAME="$name"} "${file[@]}" "${extra[@]}" bash "$repo/.ai-team/clean.sh" "$@" 2>&1); rc=$?
}
extra=()
shim() { # words of a git call, then what runs in its place or before it
  mkdir "$d/$count/bin"
  printf '#!/bin/bash\nif [[ " $* " == *%q* ]]; then %s; fi\nexec %q "$@"\n' "$1" "$2" "$(command -v git)" >"$d/$count/bin/git"
  chmod +x "$d/$count/bin/git"; extra=(PATH="$d/$count/bin:$PATH")
}
refused() { # words of the reason, then the arguments
  local why=$1; shift
  clean "$@"
  [[ $rc == 1 && $out == *"clean.sh: refused: "*"$why"* ]] || bad "rc $rc, wanted a refusal saying \"$why\": $out"
  [[ $(g worktree list --porcelain) == "$before" ]] || bad "the list of worktrees changed"
  [[ -d $other && -d $repo/tmp ]] || bad "a folder went away"
}
removed() { # path, then the arguments
  local gone=$1; shift
  clean "$@"
  [[ $rc == 0 && ! -e $gone ]] || bad "rc $rc, not removed: $out"
  g worktree list --porcelain | grep -qxF "worktree $gone" && bad "still registered"
  [[ -d $other ]] || bad "another role's worktree went away"
  g worktree list --porcelain | grep -qxF "worktree $stale" || bad "a stale entry was pruned"
}

begin relative; cwd=$repo; refused "not a full path" tmp/ab-w2b-one --remove
begin link; ln -s "$own" "$repo/tmp/ab-w2b-link"; refused "is a link" "$repo/tmp/ab-w2b-link" --remove
begin linked-folder; ln -s "$repo/tmp" "$repo/way"; refused "is a link" "$repo/way/ab-w2b-one" --remove
begin tmp-itself; refused "shared tmp/ itself" "$repo/tmp" --remove
begin outside; g worktree add -q -b ab-w2b/out "$d/$count/ab-w2b-out"; refused "not directly under" "$d/$count/ab-w2b-out" --remove
begin main-checkout; refused "not directly under" "$repo" --remove
begin nested; g worktree add -q -b ab-w2b/in "$repo/tmp/ab-w2b-x/in"; refused "not directly under" "$repo/tmp/ab-w2b-x/in" --remove
begin unregistered; mkdir "$repo/tmp/ab-w2b-plain"; refused "not a registered worktree" "$repo/tmp/ab-w2b-plain" --remove
[[ -d $repo/tmp/ab-w2b-plain ]] || bad "the folder went away"
begin other-role-path; g worktree add -q --detach "$repo/tmp/gate"; refused "is not ab-w2b's" "$repo/tmp/gate" --remove
begin longer-role; g worktree add -q --detach "$repo/tmp/ab-w2b2-one"; refused "is not ab-w2b's" "$repo/tmp/ab-w2b2-one" --remove
begin other-role-branch; g worktree add -q -b ab-w2a/two "$repo/tmp/ab-w2b-two"; refused "not a branch of ab-w2b" "$repo/tmp/ab-w2b-two" --remove
begin no-name; name=""; refused "no bus name" "$own" --remove
begin no-session-file; filed=""; refused "has no AGENT_BUS_SESSION_FILE" "$own" --remove
begin name-mismatch; filed='#ab-w2a'; refused "the session file says #ab-w2a" "$own" --remove
begin not-in-roster; name='#ab-zz' filed='#ab-zz'; refused "not a role in" "$own" --remove
begin locked; g worktree lock "$own"; refused "is locked" "$own" --remove --discard-uncommitted --unmerged
begin missing-folder; rm -rf "$own"; refused "its folder is missing" "$own" --remove
begin broken-git; rm "$own/.git"; refused "is not a working checkout" "$own" --remove --discard-uncommitted
begin nested-ignored; git -C "$own" worktree add -q -b ab-w2a/victim tmp/ab-w2a-victim; echo staged >"$own/tmp/ab-w2a-victim/work"; git -C "$own/tmp/ab-w2a-victim" add work
refused "holds another registered worktree, $own/tmp/ab-w2a-victim" "$own" --remove --discard-uncommitted --discard-ignored --unmerged
[[ -f $own/tmp/ab-w2a-victim/work ]] || bad "the other role's staged work went away"
begin nested-visible; git -C "$own" worktree add -q -b ab-w2a/victim inner; echo staged >"$own/inner/work"; git -C "$own/inner" add work
refused "holds another registered worktree, $own/inner" "$own" --remove --discard-uncommitted --discard-ignored --unmerged
[[ -f $own/inner/work ]] || bad "the other role's staged work went away"
begin nested-repo-ignored; git init -q "$own/tmp/deep/repo"
refused "holds another git checkout, $own/tmp/deep/repo" "$own" --remove --discard-uncommitted --discard-ignored --unmerged
[[ -d $own/tmp/deep/repo/.git ]] || bad "the nested repository went away"
begin nested-repo-visible; git init -q "$own/repo"
refused "holds another git checkout, $own/repo" "$own" --remove --discard-uncommitted --discard-ignored --unmerged
[[ -d $own/repo/.git ]] || bad "the nested repository went away"
begin ignored; mkdir "$own/tmp"; echo x >"$own/tmp/notes"; refused "--discard-ignored loses them" "$own" --remove --discard-uncommitted --unmerged
[[ $out == *"  tmp/"* && -f $own/tmp/notes ]] || bad "the ignored folder was not shown, or went away"
begin ignored-odd-name; mkdir "$own/tmp"; echo x >"$own/tmp/a"; ln -s tmp "$own/node_modules"; refused "--discard-ignored loses them" "$own" --remove
begin ignored-in-untracked; mkdir "$own/new"; echo x >"$own/new/file"; mkdir "$own/new/tmp"; echo x >"$own/new/tmp/notes"
refused "--discard-ignored loses them" "$own" --remove --discard-uncommitted
begin cache-with-note; mkdir "$own/__pycache__"; echo x >"$own/__pycache__/a.pyc"; echo x >"$own/__pycache__/notes"; refused "--discard-ignored loses them" "$own" --remove
begin cache-with-link; mkdir "$own/__pycache__"; ln -s "$other/.gitignore" "$own/__pycache__/a.pyc"; refused "--discard-ignored loses them" "$own" --remove
begin cache-is-link; ln -s "$other" "$own/__pycache__"; refused "--discard-ignored loses them" "$own" --remove
begin cache-is-file; echo x >"$own/__pycache__"; refused "--discard-ignored loses them" "$own" --remove
begin pyc-is-link; ln -s "$other/.gitignore" "$own/a.pyc"; refused "--discard-ignored loses them" "$own" --remove
begin pyc-is-folder; mkdir "$own/a.pyc"; echo x >"$own/a.pyc/notes"; refused "--discard-ignored loses them" "$own" --remove
begin cache-with-repo; git init -q "$own/__pycache__"; refused "holds another git checkout, $own/__pycache__" "$own" --remove --discard-ignored
begin status-fails; shim ' --ignored ' 'exit 128'; refused "cannot read the ignored files" "$own" --remove; extra=()
begin search-fails; mkdir -p "$own/tmp/closed"; chmod 0 "$own/tmp/closed"; refused "cannot search" "$own" --remove --discard-ignored; chmod 700 "$own/tmp/closed"
# The commit line is printed between the two searches: something appears inside just then.
begin late-worktree; shim ' log -1 ' "$(printf '%q -C %q worktree add -q -b ab-w2a/victim tmp/late' "$(command -v git)" "$own")"
clean "$own" --remove; [[ $rc == 1 && $out == *"holds another registered worktree, $own/tmp/late"* && -e $own/tmp/late/.git ]] || bad "rc $rc: $out"; extra=()
begin late-repo; shim ' log -1 ' "$(printf '%q init -q %q' "$(command -v git)" "$own/tmp/late")"
refused "holds another git checkout, $own/tmp/late" "$own" --remove; extra=()
begin uncommitted; echo x >>"$own/.gitignore"; refused "--discard-uncommitted loses them" "$own" --remove
[[ $out == *" M .gitignore"* ]] || bad "the changed file was not shown"
begin untracked; mkdir "$own/new"; echo x >"$own/new/file"; refused "--discard-uncommitted loses them" "$own" --remove
[[ $out == *"?? new/file"* ]] || bad "the untracked file was not shown"
begin hidden-untracked; g config status.showUntrackedFiles no; echo x >"$own/file"; refused "--discard-uncommitted loses them" "$own" --remove
begin unmerged; commit "$own" work; refused "--unmerged accepts that" "$own" --remove
[[ $out == *"add work"* ]] || bad "the commit was not shown"
begin merge-commit; commit "$repo" onmain # a merge whose parents are both on main, which git cherry does not list
git -C "$own" reset -q --hard "$(g commit-tree -p main -p main~1 -m "own merge" 'main^{tree}')"
refused "--unmerged accepts that" "$own" --remove
begin flags-apart; commit "$own" work; refused "--unmerged accepts that" "$own" --remove --discard-uncommitted
echo x >"$own/file"; refused "--discard-uncommitted loses them" "$own" --remove --unmerged --discard-ignored
begin two-paths; clean "$own" "$other" --remove; [[ $rc == 2 && -d $own && -d $other ]] || bad "rc $rc: $out"
begin unknown-option; clean "$own" --remove --force; [[ $rc == 2 && -d $own ]] || bad "rc $rc: $out"

begin shows-only; clean "$own"
[[ $rc == 0 && -d $own && $out == *"worktree: $own"*"branch: ab-w2b/one"*"Nothing was removed."* ]] || bad "rc $rc: $out"
begin checked-again; clean "$own"; echo x >"$own/late"; refused "--discard-uncommitted loses them" "$own" --remove
begin last-line; removed "$own" "$own" --remove
[[ $(tail -n 1 <<<"$out") =~ ^"removed worktree $own, branch ab-w2b/one, commit "[0-9a-f]{9}", "[0-9]{4}-[0-9]{2}-[0-9]{2}\ [0-9:]{5}$ ]] || bad "last line: $(tail -n 1 <<<"$out")"
g show-ref -q --verify refs/heads/ab-w2b/one || bad "the branch was deleted"
begin landed; commit "$own" work; commit "$repo" before; g cherry-pick ab-w2b/one >/dev/null; removed "$own" "$own" --remove
begin detached; g worktree add -q --detach "$repo/tmp/ab-w2b-read"; removed "$repo/tmp/ab-w2b-read" "$repo/tmp/ab-w2b-read" --remove
begin discard; echo x >"$own/file"; removed "$own" "$own" --remove --discard-uncommitted
begin discard-ignored; mkdir "$own/tmp"; echo x >"$own/tmp/notes"; removed "$own" "$own" --remove --discard-ignored
begin accept-unmerged; commit "$own" work; removed "$own" "$own" --remove --unmerged
begin node-modules; mkdir "$repo/node_modules"; echo keep >"$repo/node_modules/kept"; ln -s "$repo/node_modules" "$own/node_modules"; removed "$own" "$own" --remove
[[ $out == *"ignored links, whose targets stay: 1"*node_modules* ]] || bad "the ignored link was not shown: $out"
[[ -f $repo/node_modules/kept ]] || bad "what the link points to went away"
begin python-cache; mkdir "$own/__pycache__"; echo x >"$own/__pycache__/a.pyc"; echo x >"$own/b.pyc"; removed "$own" "$own" --remove
[[ $out == *"ignored files, lost on removal: none"*"Python caches, lost on removal: 2"*"  __pycache__/"*"  b.pyc"* ]] || bad "the caches were not shown apart: $out"
begin git-env; git init -q "$d/$count/elsewhere"; extra=(GIT_DIR="$d/$count/elsewhere/.git"); removed "$own" "$own" --remove; extra=()

((fail)) || echo "clean-test: $count cases passed"
exit "$fail"
