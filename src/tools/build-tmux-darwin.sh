#!/usr/bin/env bash
# Build the tmux that macOS releases carry in tools/tmux: one universal
# (arm64 + x86_64) binary with libevent and ncurses linked statically, so it
# needs only macOS's own libSystem and libresolv. Runs on a Mac with Xcode's command line tools; no
# Homebrew, no sudo. Everything stays under WORK.
#
#   src/tools/build-tmux-darwin.sh WORK OUTPUT
#
# Tarballs already in WORK/src with the pinned hash are used as they are.
# TMUX_ARCHS narrows the slices (default "arm64 x86_64").
set -euo pipefail

TMUX_VERSION=3.8
TMUX_URL=https://github.com/tmux/tmux/releases/download/$TMUX_VERSION/tmux-$TMUX_VERSION.tar.gz
TMUX_SHA256=e79c699c7e949dccd0a4a125e17b8d1261e311b16979dbc8eb34542f3966d82e
LIBEVENT_VERSION=2.1.13-stable
LIBEVENT_URL=https://github.com/libevent/libevent/releases/download/release-$LIBEVENT_VERSION/libevent-$LIBEVENT_VERSION.tar.gz
LIBEVENT_SHA256=f7e9383b8c0baa81b687e5b5eecc01beefaf1b19b64151d95ed61647fe7a315c
NCURSES_VERSION=6.6
NCURSES_URL=https://ftp.gnu.org/gnu/ncurses/ncurses-$NCURSES_VERSION.tar.gz
NCURSES_SHA256=355b4cbbed880b0381a04c46617b7656e362585d52e9cf84a67e2009b749ff11

die() { echo "build-tmux-darwin: $*" >&2; exit 1; }

[ $# -eq 2 ] || die "usage: $0 WORK OUTPUT"
[ "$(uname -s)" = Darwin ] || die "runs only on macOS"
mkdir -p "$1"
work=$(cd "$1" && pwd)
output=$2
archs=${TMUX_ARCHS:-arm64 x86_64}
jobs=$(sysctl -n hw.ncpu)
# The oldest macOS the slices may need. It must not exceed the oldest one the
# release supports (Go's darwin minimum, and docs/platforms/macos.md); a newer
# build host must not raise it, which the minos check below enforces.
export MACOSX_DEPLOYMENT_TARGET=11.0

fetch() { # name url sha256
	local file=$work/src/$1 got
	mkdir -p "$work/src"
	if [ ! -f "$file" ]; then
		curl -fsSL --proto =https --retry 3 -o "$file.part" "$2"
		mv "$file.part" "$file"
	fi
	got=$(shasum -a 256 "$file" | cut -d' ' -f1)
	[ "$got" = "$3" ] || die "$1: sha256 $got, want $3"
}

fetch "tmux-$TMUX_VERSION.tar.gz" "$TMUX_URL" "$TMUX_SHA256"
fetch "libevent-$LIBEVENT_VERSION.tar.gz" "$LIBEVENT_URL" "$LIBEVENT_SHA256"
fetch "ncurses-$NCURSES_VERSION.tar.gz" "$NCURSES_URL" "$NCURSES_SHA256"

unpack() { # tarball dir
	rm -rf "$2"
	mkdir -p "$2"
	tar -xzf "$work/src/$1" -C "$2" --strip-components=1
}

slices=()
for arch in $archs; do
	case $arch in
	arm64) host=aarch64-apple-darwin ;;
	x86_64) host=x86_64-apple-darwin ;;
	*) die "unknown arch $arch" ;;
	esac
	build=$work/build/$arch
	prefix=$build/prefix
	export CC="clang -arch $arch" BUILD_CC=clang
	# Only this prefix's libraries: a Homebrew pkg-config or library on the
	# build host must not be linked.
	export PKG_CONFIG_LIBDIR=$prefix/lib/pkgconfig PKG_CONFIG_PATH=
	export CPPFLAGS="-I$prefix/include/ncursesw -I$prefix/include" LDFLAGS="-L$prefix/lib"

	unpack "libevent-$LIBEVENT_VERSION.tar.gz" "$build/libevent"
	(cd "$build/libevent" && ./configure --host="$host" --prefix="$prefix" \
		--disable-shared --enable-static --disable-openssl --disable-mbedtls \
		--disable-samples --disable-libevent-regress --disable-debug-mode >"$build/libevent.log" 2>&1 &&
		make -j"$jobs" >>"$build/libevent.log" 2>&1 && make install >>"$build/libevent.log" 2>&1) ||
		die "libevent ($arch) failed; see $build/libevent.log"

	# A separate libtinfow is what tmux finds first; terminfo comes from
	# the system's /usr/share/terminfo, or TERMINFO (kitty sets it).
	unpack "ncurses-$NCURSES_VERSION.tar.gz" "$build/ncurses"
	(cd "$build/ncurses" && ./configure --host="$host" --prefix="$prefix" \
		--without-shared --with-normal --with-termlib --without-debug --without-cxx \
		--without-cxx-binding --without-ada --without-manpages --without-progs \
		--without-tests --disable-db-install --enable-pc-files \
		--with-pkg-config-libdir="$prefix/lib/pkgconfig" \
		--with-default-terminfo-dir=/usr/share/terminfo \
		--with-terminfo-dirs=/usr/share/terminfo >"$build/ncurses.log" 2>&1 &&
		make -j"$jobs" >>"$build/ncurses.log" 2>&1 && make install >>"$build/ncurses.log" 2>&1) ||
		die "ncurses ($arch) failed; see $build/ncurses.log"
	# tmux's configure appends -lncurses beside the tinfow it found; point
	# that name at our static ncursesw, so the SDK's libncurses dylib is
	# never linked.
	ln -sf libncursesw.a "$prefix/lib/libncurses.a"

	unpack "tmux-$TMUX_VERSION.tar.gz" "$build/tmux"
	# macOS configure demands a choice for utf8proc and jemalloc: neither,
	# so no further dependency, at the cost of macOS's rougher width for
	# emoji. The default TERM is fixed, so both slices agree whatever the
	# build host's terminfo, on a name every macOS terminfo carries.
	(cd "$build/tmux" && ./configure --host="$host" --prefix="$prefix" \
		--disable-utf8proc --disable-jemalloc --with-TERM=screen-256color \
		>"$build/tmux.log" 2>&1 && make -j"$jobs" >>"$build/tmux.log" 2>&1) ||
		die "tmux ($arch) failed; see $build/tmux.log"
	slices+=("$build/tmux/tmux")
done

mkdir -p "$(dirname "$output")"
lipo -create "${slices[@]}" -output "$output"
strip -S "$output"
chmod 0755 "$output"

# Proof: no third-party library is dynamic, in any slice. Only libSystem and
# libresolv (base64), both part of every macOS, may be linked.
allowed_libs="/usr/lib/libSystem.B.dylib /usr/lib/libresolv.9.dylib"
check_linkage() { # otool -L output on stdin; names each library outside the allowlist
	local lib bad=
	while read -r lib; do
		case " $allowed_libs " in
		*" $lib "*) ;;
		*) bad="$bad $lib" ;;
		esac
	done < <(awk '$NF !~ /:$/ { print $1 }' | sort -u)
	[ -z "$bad" ] || { echo "links outside the allowlist:$bad"; return 1; }
}
linkage=$(otool -L -arch all "$output") || die "otool -L $output failed"
grep -q '/usr/lib/libSystem.B.dylib' <<<"$linkage" || die "$output does not link libSystem"
problem=$(check_linkage <<<"$linkage") || die "$output $problem"
for arch in $archs; do
	lipo "$output" -verify_arch "$arch" || die "$output has no $arch slice"
done

# Proof: no slice needs a macOS newer than the deployment target. minos is
# LC_BUILD_VERSION's, or LC_VERSION_MIN_MACOSX's version on an older linker.
minos_of() { # arch -> the slice's minimum macOS
	# awk reads to the end, never exit: under pipefail an early exit would
	# leave otool to die of SIGPIPE.
	otool -l -arch "$1" "$output" | awk '
		/cmd LC_BUILD_VERSION/ { b = 1 } b && !found && $1 == "minos" { print $2; found = 1 }
		/cmd LC_VERSION_MIN_MACOSX/ { v = 1 } v && !found && $1 == "version" { print $2; found = 1 }'
}
version_above() { # a b -> true when version a is above b, numerically
	awk -v a="$1" -v b="$2" 'BEGIN {
		n = split(a, x, "."); m = split(b, y, "."); k = n > m ? n : m
		for (i = 1; i <= k; i++) { if (x[i] + 0 > y[i] + 0) exit 0; if (x[i] + 0 < y[i] + 0) exit 1 }
		exit 1 }'
}
for arch in $archs; do
	minos=$(minos_of "$arch")
	[ -n "$minos" ] || die "$output ($arch) names no minimum macOS"
	! version_above "$minos" "$MACOSX_DEPLOYMENT_TARGET" ||
		die "$output ($arch) needs macOS $minos, above the target $MACOSX_DEPLOYMENT_TARGET"
done

# Run test: the version, then a session on a private socket.
[ "$("$output" -V)" = "tmux $TMUX_VERSION" ] || die "$output -V: $("$output" -V)"
sock=$work/tmux-test.sock
"$output" -S "$sock" -f /dev/null new-session -d -s build-check 'sleep 30'
"$output" -S "$sock" has-session -t build-check
"$output" -S "$sock" kill-server
rm -f "$sock"

echo "$output: tmux $TMUX_VERSION ($(lipo -archs "$output")), $(shasum -a 256 "$output" | cut -d' ' -f1)"
