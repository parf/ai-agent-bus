#!/bin/bash
# Check the version requirements of every ELF file in a staged Linux build.
set -euo pipefail
export LC_ALL=C
root=${1:?usage: check-linux-glibc.sh STAGED_DIRECTORY}
floor=2.39

if ! command -v readelf >/dev/null 2>&1; then
    echo "Linux staged builds require readelf (GNU binutils) to check the glibc $floor floor" >&2
    exit 1
fi

find -H "$root" -type f -print0 | while IFS= read -r -d '' path; do
    exec {input}<"$path"
    IFS= read -r -d '' -n 4 -u "$input" magic || :
    exec {input}<&-
    [ "$magic" = $'\177ELF' ] || continue

    if ! metadata=$(readelf --wide --dynamic --version-info -- "$path"); then
        printf 'cannot inspect glibc version needs of %s\n' "$path" >&2
        exit 1
    fi
    if ! newer=$(awk -v floor="$floor" '
        BEGIN { count = split(floor, ceiling, /[.]/) }
        $2 == "(VERNEED)" { has_dynamic_needs = 1 }
        /^Version [^ ]+ section / { in_needs = ($2 == "needs") }
        in_needs && $2 == "Name:" {
            saw_need = 1
            if ($3 !~ /^GLIBC_[0-9]+([.][0-9]+)+$/) next
            parts = split(substr($3, 7), version, /[.]/)
            for (i = 1; i <= parts || i <= count; i++) {
                delta = (version[i] + 0) - (ceiling[i] + 0)
                if (delta < 0) break
                if (delta > 0) {
                    print $3
                    exit
                }
            }
        }
        END { if (has_dynamic_needs && !saw_need) exit 1 }
    ' <<<"$metadata"); then
        printf 'cannot read GNU version needs of %s\n' "$path" >&2
        exit 1
    fi
    if [ -n "$newer" ]; then
        printf '%s requires %s, above the Linux release limit GLIBC_%s\n' "$path" "$newer" "$floor" >&2
        exit 1
    fi
done
