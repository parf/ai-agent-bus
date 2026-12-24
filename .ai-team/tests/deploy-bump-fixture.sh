# Sourced by the deploy-bump-*-test.sh files: the script under test, their scratch folder, and what keeps both out of every real checkout.
here=$(cd "$(dirname "$0")" && pwd)
script=$(realpath "${1:-$here/../deploy-bump.sh}")
# One that names a checkout by its path would write there, not into the scratch repository it is called in.
if grep -nE 'REPO="?/|:-"?/' "$script"; then echo "FAIL $script names a checkout by its path: not run"; exit 1; fi
unset DEPLOY_REPO
root=$(cd "$here/../.." && pwd); mkdir -p "$root/tmp"
base=$(mktemp -d "$root/tmp/deploy-bump-test.XXXXXX") || exit 1
# The scratch repositories lie inside a real checkout: git must never look for one above them.
export GIT_CEILING_DIRECTORIES=$root/tmp
place() { mkdir -p "$1/.ai-team" && install -m 0755 "$script" "$1/.ai-team/deploy-bump.sh"; } # the script works only from inside the checkout it lies in
