#!/bin/sh
# Places the pinned pymysql and psycopg 3 (LGPL-3.0, psycopg.org) wheels of requirements.txt in the package with their licenses; needs pip and the index, or AB_DB_WHEELS.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
dest=${1:?usage: package.sh <agent.d/db>}
. "$here/../package-tree.sh"
package_begin "$dest"
mkdir -p "$dest"
install -m 0755 "$here/db.py" "$dest/db.py"
install -m 0644 "$here/agent.json" "$here/env.dist" "$here/../../../LICENSE.md" "$dest/"
install -d -m 0755 "$dest/licenses"
install -m 0644 "$here/../../../licenses/NOTICE.md" "$dest/licenses/NOTICE.md"

mkdir -p "$dest/support/agents/shared" "$dest/support/lib"
install -m 0644 "$here/../shared/metadata.py" "$here/../shared/provider_http.py" "$dest/support/agents/shared/"
install -m 0644 "$here/../VERSION" "$dest/support/agents/VERSION"
install -m 0644 "$here/../protocol.json" "$dest/support/agents/protocol.json"
# The drivers come from the pinned wheels in requirements.txt, never from the host's
# site-packages, whose metadata varies by machine (J67). The wheels match the archive's
# platform (GOOS/GOARCH, as src/package.sh sets them; the build host's otherwise) for
# every CPython from 3.10 to 3.14, so any of those python3 can load psycopg; each ABI's
# extension has its own file name, and the bundled libpq is shared. AB_DB_WHEELS names a
# directory of those wheels for an offline build; otherwise they are fetched once into
# ~/.cache/agent-bus/db-wheels and taken from there, still hash-checked, by later builds.
# AB_DB_REQUIREMENTS replaces the pin file (tests).
os=${GOOS:-$(go env GOOS)}
arch=${GOARCH:-$(go env GOARCH)}
case "$os/$arch" in
  linux/amd64) platforms="manylinux_2_17_x86_64" ;;
  linux/arm64) platforms="manylinux_2_28_aarch64" ;;
  darwin/amd64) platforms="macosx_10_9_x86_64 macosx_10_13_x86_64 macosx_10_15_x86_64" ;;
  darwin/arm64) platforms="macosx_11_0_arm64" ;;
  *) echo "db/package.sh: no driver wheels for $os/$arch" >&2; exit 1 ;;
esac
wheels=$dest/.wheels  # inside the stage, so a failed build removes it too
cache=${AB_DB_WHEELS:-${XDG_CACHE_HOME:-$HOME/.cache}/agent-bus/db-wheels}
for minor in 10 11 12 13 14; do
  set -- --disable-pip-version-check --quiet --no-deps --only-binary=:all: --require-hashes \
    --implementation cp --python-version "3.$minor" --abi "cp3$minor" \
    -r "${AB_DB_REQUIREMENTS:-$here/requirements.txt}"
  for platform in $platforms; do set -- --platform "$platform" "$@"; done
  if ! python3 -m pip download --no-index --find-links "$cache" --dest "$wheels" "$@" 2>/dev/null; then
    [ -z "${AB_DB_WHEELS:-}" ] || { echo "db/package.sh: $AB_DB_WHEELS lacks a pinned wheel for CPython 3.$minor on $os/$arch" >&2; exit 1; }
    mkdir -p "$cache"
    python3 -m pip download --dest "$cache" "$@"
    python3 -m pip download --no-index --find-links "$cache" --dest "$wheels" "$@"
  fi
done
# A wheel is a zip of files placed as they are; a file two wheels share must be identical.
python3 -I - "$dest/support/lib" "$wheels"/*.whl <<'PY'
import sys, zipfile
from pathlib import Path
target, seen = Path(sys.argv[1]), {}
for wheel in sys.argv[2:]:
    with zipfile.ZipFile(wheel) as z:
        for info in z.infolist():
            name = info.filename
            # The generated C sources differ per ABI and are not run.
            if info.is_dir() or name.endswith('.c'):
                continue
            if name.startswith('/') or '..' in Path(name).parts or '.data/' in name:
                sys.exit(f'db/package.sh: {wheel} holds {name}, which is not placed as is')
            body = z.read(info)
            # Per-ABI build records (RECORD, WHEEL, the auditwheel SBOM) may differ; code, libraries and licenses may not.
            record = '.dist-info/' in name and '/licenses/' not in name and not name.endswith(('LICENSE', 'LICENSE.txt', 'METADATA'))
            if seen.setdefault(name, body) != body and not record:
                sys.exit(f'db/package.sh: {name} differs between wheels')
            path = target / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(body)
            path.chmod(0o755 if (info.external_attr >> 16) & 0o111 else 0o644)
PY
rm -rf "$wheels"
find "$dest/support/lib" \( -name __pycache__ -o -name '*.pyc' -o -name RECORD -o -name INSTALLER -o -name direct_url.json -o -name REQUESTED \) -prune -exec rm -rf {} +
cp "$here/NOTICE" "$dest/NOTICE"
package_commit
