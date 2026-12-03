#!/bin/sh
set -eu
here=$(cd "$(dirname "$0")" && pwd)
target=${1:?usage: package.sh <agent.d/linear>}
. "$here/../package-tree.sh"
package_begin "$target"
install -m 0755 "$here/linear.py" "$dest/"
install -m 0644 "$here/queries.py" "$here/agent.json" "$here/env.dist" "$here/../../../LICENSE.md" "$dest/"
install -d -m 0755 "$dest/licenses" "$dest/support/agents/shared"
install -m 0644 "$here/../../../licenses/NOTICE.md" "$dest/licenses/NOTICE.md"
install -m 0644 "$here/../shared/metadata.py" "$here/../shared/provider_http.py" "$dest/support/agents/shared/"
install -m 0644 "$here/../VERSION" "$here/../protocol.json" "$dest/support/agents/"
package_commit
