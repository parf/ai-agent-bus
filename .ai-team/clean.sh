#!/usr/bin/env bash
# Remove one registered worktree of the calling team role, and nothing else.
# Rules: Plans/Team.v2/roles/common.md#worktree-cleanup. Tests: .ai-team/tests/clean-test.sh
set -uo pipefail
usage() {
  cat <<'EOF'
usage: .ai-team/clean.sh /full/path/of/the/worktree [--remove] [--discard-uncommitted] [--discard-ignored] [--unmerged]

Shows the worktree and what goes with it. It removes nothing without --remove.
Only the calling role's own worktree is accepted: tmp/ab-<role>-* on a branch
ab-<role>/*, or on no branch.

  --remove               check everything again now, then remove it with git worktree remove
  --discard-uncommitted  accept changed and untracked files, and lose them; only this passes
                         --force to git worktree remove
  --discard-ignored      accept ignored files, such as notes and build output, and lose them
  --unmerged             accept commits that are not on main; the branch is never deleted

No option lifts the other refusals. One of them: another worktree or git checkout
inside this one, because removing this folder would delete it too. Ignored links are
only listed; what they point to stays. Python's caches are only listed too: a *.pyc file,
or a __pycache__ folder with nothing else in it.

The checks overlap on purpose: where one misses, a later one or git itself may still refuse.
The search for checkouts inside runs again just before the removal. What another program
writes after that moment, or any file it writes after the list above was made, can still
be lost, so stop your own programs there first.

The role is the session's own bus name (AGENT_BUS_NAME, the same in AGENT_BUS_SESSION_FILE).
That stops mistakes, not a session that fakes its environment.
The last line after a removal is for your checkpoint: path, branch, commit, time.
EOF
}
refuse() { echo "clean.sh: refused: $1" >&2; exit 1; }

path="" remove=0 discard=0 discard_ignored=0 unmerged=0
for arg in "$@"; do
  case $arg in
    --remove) remove=1 ;;
    --discard-uncommitted) discard=1 ;;
    --discard-ignored) discard_ignored=1 ;;
    --unmerged) unmerged=1 ;;
    -h|--help) usage; exit 0 ;;
    -*) echo "clean.sh: unknown option $arg" >&2; usage >&2; exit 2 ;;
    *) [[ -z $path ]] || { echo "clean.sh: one worktree at a time" >&2; exit 2; }; path=$arg ;;
  esac
done
[[ -n $path ]] || { usage >&2; exit 2; }

# A caller's GIT_DIR or GIT_WORK_TREE would point every check at another repository.
while read -r v; do unset "$v"; done < <(compgen -e GIT_)
here=$(cd "$(dirname "$(readlink -f "$0")")" && pwd) || exit 1

# Every registered worktree: path, HEAD, branch, locked. The first is the main checkout.
paths=() heads=() branches=() locks=()
read_worktrees() {
  local field n=-1 list
  list=$(git -C "$here" worktree list --porcelain -z | tr '\0\n' '\n\1'; exit "${PIPESTATUS[0]}") || return 1
  paths=() heads=() branches=() locks=()
  while IFS= read -r field; do
    case $field in
      "worktree "*) n=$((n + 1)); paths[n]=${field#worktree }; heads[n]="" branches[n]="" locks[n]=0 ;;
      "HEAD "*) heads[n]=${field#HEAD } ;;
      "branch "*) branches[n]=${field#branch refs/heads/} ;;
      locked*) locks[n]=1 ;;
    esac
  done <<<"$list"
  ((n >= 0))
}
read_worktrees || refuse "cannot read git worktree list"
main=${paths[0]}

name=${AGENT_BUS_NAME:-}
[[ -n $name ]] || refuse "this session has no bus name (AGENT_BUS_NAME), so its role is unknown; a Codex or OpenCode shell never has one, so remove your worktree by hand there"
[[ -n ${AGENT_BUS_SESSION_FILE:-} ]] || refuse "this session has no AGENT_BUS_SESSION_FILE, so its bus name $name cannot be checked"
filed=$(jq -er .AGENT_BUS_NAME "$AGENT_BUS_SESSION_FILE" 2>/dev/null) || refuse "cannot read the bus name in AGENT_BUS_SESSION_FILE"
[[ $filed == "$name" ]] || refuse "AGENT_BUS_NAME is $name, but the session file says $filed"
[[ $name =~ ^#ab-([a-z0-9]+)$ ]] && awk -v r="${BASH_REMATCH[1]}" '$1 == r { ok = 1 } END { exit !ok }' "$main/.ai-team/roster" \
  || refuse "$name is not a role in .ai-team/roster"
role=${name#\#}

[[ $path == /* ]] || refuse "$path is not a full path"
[[ $(realpath -m -- "$path") == "$path" ]] || refuse "$path is a link, goes through one, or is not written plainly"
[[ $path != "$main/tmp" ]] || refuse "$path is the shared tmp/ itself"
dir=${path#"$main/tmp/"}
[[ $dir != "$path" && $dir != */* ]] || refuse "$path is not directly under $main/tmp/"
at=-1
for i in "${!paths[@]}"; do [[ ${paths[i]} == "$path" ]] && at=$i; done
((at > 0)) || refuse "$path is not a registered worktree"
branch=${branches[at]} head=${heads[at]}
[[ $dir == "$role-"* ]] || refuse "$path is not $role's: its name does not start with $role-"
[[ -z $branch || $branch == "$role/"* ]] || refuse "$path is on $branch, which is not a branch of $role"
((!locks[at])) || refuse "$path is locked; see git worktree list --verbose"
[[ -d $path ]] || refuse "$path is registered, but its folder is missing"
# Without its own .git the folder would be read as part of the main checkout.
[[ $(git -C "$path" rev-parse --show-toplevel 2>/dev/null) == "$path" ]] || refuse "$path is not a working checkout: its .git is missing or broken"

# Removing the folder deletes everything in it, another checkout and its staged work included.
no_checkout_inside() {
  local other found
  read_worktrees || refuse "cannot read git worktree list"
  for other in "${paths[@]}"; do
    [[ $other != "$path/"* ]] || refuse "$path holds another registered worktree, $other"
  done
  found=$(find "$path" -mindepth 2 -name .git -print -quit) || refuse "cannot search $path for other checkouts"
  [[ -z $found ]] || refuse "$path holds another git checkout, ${found%/.git}"
}
no_checkout_inside

changed=$(git -C "$path" status --porcelain --untracked-files=all --ignore-submodules=none) || refuse "cannot read git status in $path"
listed=$(git -C "$path" status --porcelain --untracked-files=normal --ignored) || refuse "cannot read the ignored files in $path"
# Python's own cache: a plain *.pyc file, or a __pycache__ folder that holds nothing else.
python_cache() {
  local file=${1%/} other
  [[ ! -L $file ]] || return 1
  case ${file##*/} in
    *.pyc) [[ -f $file ]] ;;
    __pycache__) other=$(find "$file" -mindepth 1 ! \( -type f -name '*.pyc' \) -print -quit) && [[ -d $file && -z $other ]] ;;
    *) return 1 ;;
  esac
}
ignored="" links="" caches=""
while IFS= read -r file; do
  [[ $file == '!! '* ]] || continue
  file=${file#'!! '}
  # A name git had to quote is not found here, so it counts as a file.
  if python_cache "$path/$file"; then caches+=${caches:+$'\n'}$file
  elif [[ -L $path/$file && $file != *.pyc && ${file##*/} != __pycache__ ]]; then links+=${links:+$'\n'}$file
  else ignored+=${ignored:+$'\n'}$file; fi
done <<<"$listed"
missing=$(git -C "$main" cherry -v refs/heads/main "$head") || refuse "cannot compare $head with main"
missing=$(sed -n 's/^+ //p' <<<"$missing")
# git cherry leaves out merges, which can hold work of their own.
merges=$(git -C "$main" log --merges --format='%H %s (merge)' "refs/heads/main..$head") || refuse "cannot compare $head with main"
[[ -z $merges ]] || missing+=${missing:+$'\n'}$merges

show() { # title, lines
  [[ -n $2 ]] || { echo "$1: none"; return; }
  echo "$1: $(wc -l <<<"$2")"
  head -n 20 <<<"$2" | sed 's/^/  /'
  [[ $(wc -l <<<"$2") -le 20 ]] || echo "  ..."
}
echo "worktree: $path"
echo "branch: ${branch:-none (detached)}"
echo "commit: $(git -C "$main" log -1 --format='%h %s' "$head")"
show "changed or untracked files, lost on removal" "$changed"
show "ignored files, lost on removal" "$ignored"
show "ignored links, whose targets stay" "$links"
show "Python caches, lost on removal" "$caches"
show "commits not on main" "$missing"

[[ -z $changed ]] || ((discard)) || refuse "it has changed or untracked files; --discard-uncommitted loses them"
[[ -z $ignored ]] || ((discard_ignored)) || refuse "it has ignored files; --discard-ignored loses them"
[[ -z $missing ]] || ((unmerged)) || refuse "it has commits that are not on main; --unmerged accepts that"
((remove)) || { echo "Nothing was removed. Add --remove to remove this worktree."; exit 0; }

no_checkout_inside
force=()
[[ -z $changed ]] || force=(--force)
git -C "$main" worktree remove "${force[@]}" -- "$path" || refuse "git did not remove $path"
echo "removed worktree $path, branch ${branch:-none}, commit ${head:0:9}, $(date '+%Y-%m-%d %H:%M')"
