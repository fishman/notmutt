#!/usr/bin/env bash
# Regenerates the docs screenshots (docs/assets/screenshots/*.png) from a
# fabricated mailbox, in a real Kitty window on a virtual X display (Kitty
# graphics - the HTML pager's inline images - only show in a real terminal).
#
#   scripts/docs-screenshots.sh setup   user-space install of kitty, Xvfb and an
#                                       emoji font into $SHOTS_PREFIX (no sudo;
#                                       skip when kitty/Xvfb are on PATH)
#   scripts/docs-screenshots.sh         capture every screenshot
#
# Needs: a built notmutt ($NOTMUTT, default ./notmutt) and the notmuch CLI on
# PATH, python3 with Pillow, network for the pager shot (the newsletter's
# remote images are fetched like a user would).
#
# The PNGs are stored with git-lfs (.gitattributes tracks
# docs/assets/screenshots/*.png): run `git lfs install --local` once per
# clone, or the files commit as plain blobs. Shots are 1000px wide, 1x,
# palette-quantised to stay under ~200KB.
set -euo pipefail

REPO=$(cd "$(dirname "$0")/.." && pwd)
OUT=${OUT:-$REPO/docs/assets/screenshots}
WORK=${WORK:-${TMPDIR:-/tmp}/notmutt-shots}
PREFIX=${SHOTS_PREFIX:-$HOME/.cache/notmutt-shots}
NOTMUTT=${NOTMUTT:-$REPO/notmutt}
PY=$REPO/scripts/docs-screenshots.py
W=1000 H=800 DISP=:97 SOCK=$WORK/kitty.sock

setup() {
	mkdir -p "$PREFIX/debs" "$PREFIX/xroot" "$PREFIX/xdg/fonts"
	local tag
	tag=$(curl -sI https://github.com/kovidgoyal/kitty/releases/latest | sed -n 's#^[Ll]ocation:.*/tag/\(v[0-9.]*\).*#\1#p')
	curl -sL "https://github.com/kovidgoyal/kitty/releases/download/$tag/kitty-${tag#v}-x86_64.txz" | tar -xJ -C "$PREFIX" --one-top-level=kitty
	(cd "$PREFIX/debs" && apt-get download xvfb x11-xkb-utils libxfont2 libfontenc1 libunwind8 libxcvt0 libxkbfile1 libpixman-1-0 libxshmfence1 fonts-noto-color-emoji)
	for f in "$PREFIX"/debs/*.deb; do dpkg-deb -x "$f" "$PREFIX/xroot"; done
	cp "$PREFIX"/xroot/usr/share/fonts/truetype/noto/*Emoji* "$PREFIX/xdg/fonts/"
	# Xvfb runs "<dir>/xkbcomp" with a compiled-in dir (/usr/bin); without root
	# point it at /tmp/xkb (same length) in a patched copy
	mkdir -p /tmp/xkb && ln -sf "$PREFIX/xroot/usr/bin/xkbcomp" /tmp/xkb/xkbcomp
	python3 - "$PREFIX" <<'EOF'
import sys
p = sys.argv[1] + "/xroot/usr/bin/Xvfb"
b = bytearray(open(p, "rb").read())
i = b.find(b"/usr/bin\x00")
b[i:i + 8] = b"/tmp/xkb"
open(sys.argv[1] + "/Xvfb", "wb").write(b)
EOF
	chmod +x "$PREFIX/Xvfb"
}

start_display() {
	if command -v Xvfb >/dev/null; then
		Xvfb "$DISP" -screen 0 "${W}x${H}x24" -nolisten tcp &
	else
		LD_LIBRARY_PATH=$PREFIX/xroot/usr/lib/x86_64-linux-gnu "$PREFIX/Xvfb" "$DISP" -screen 0 "${W}x${H}x24" \
			-nolisten tcp -xkbdir /usr/share/X11/xkb &
	fi
	XVFB=$!
	sleep 2
}

kt() { kitty @ --to "unix:$SOCK" "$@"; }

# launch CFGDIR NOTMUCH_CONFIG: notmutt in a fresh fixed-size dark kitty window
launch() {
	rm -rf "$WORK/xdg" "$SOCK"
	DISPLAY=$DISP LIBGL_ALWAYS_SOFTWARE=1 XDG_DATA_HOME=$PREFIX/xdg XDG_CACHE_HOME=$WORK/xdg/cache XDG_STATE_HOME=$WORK/xdg/state \
		NOTMUTT_CONFIG=$1 NOTMUCH_CONFIG=$2 kitty --config NONE --listen-on "unix:$SOCK" \
		-o allow_remote_control=socket-only -o remember_window_size=no -o initial_window_width=$W -o initial_window_height=$H \
		-o hide_window_decorations=yes -o window_padding_width=0 -o confirm_os_window_close=0 -o enable_audio_bell=no \
		-o font_size=11 -o background='#282c34' -o foreground='#abb2bf' -o cursor_blink_interval=0 \
		sh -c 'sleep 2; exec "$0"' "$NOTMUTT" & # the app's graphics probe (50ms) needs a kitty that already listens
	KITTY=$!
	until [ -S "$SOCK" ]; do sleep 0.3; done
}

# wait_for REGEX: poll the window text (30s)
wait_for() {
	for _ in $(seq 100); do
		kt get-text 2>/dev/null | grep -Eq "$1" && return
		sleep 0.3
	done
	echo "timed out waiting for: $1; window text:" >&2
	kt get-text >&2 || true
	return 1
}

keys() { kt send-text -- "$1"; }
shot() { sleep "${2:-1.5}"; python3 "$PY" shot "$DISP" "$OUT/$1.png"; }
quit() { kill "$KITTY" 2>/dev/null || true; wait "$KITTY" 2>/dev/null || true; }

capture() {
	mkdir -p "$OUT" "$WORK"
	rm -rf "$WORK/fx"
	python3 "$PY" fixture "$WORK/fx" "$REPO"
	for db in mail mail-html; do
		printf '[database]\npath=%s\n[user]\nname=Alpha\nprimary_email=alpha@example.com\n[new]\ntags=inbox;unread\n' "$WORK/fx/$db" >"$WORK/nm-$db"
		NOTMUCH_CONFIG=$WORK/nm-$db notmuch new >/dev/null
	done
	for c in cfg cfg-html; do
		mkdir -p "$WORK/$c" && chmod 700 "$WORK/$c"
		printf '[accounts.alpha]\nfolder = "alpha"\n' >"$WORK/$c/accounts.toml" # kitty graphics is probed automatically
	done
	printf '[pager]\ndefault-view = "html"\n' >"$WORK/cfg-html/pager.toml"

	start_display
	trap 'quit; kill $XVFB 2>/dev/null || true' EXIT

	launch "$WORK/cfg" "$WORK/nm-mail"
	wait_for 'Roadmap review'
	# a stock libnotmuch walk ships no reference chains: one retag + refresh
	# makes the per-thread fetch build the tree (REFSFROMTERMS builds skip this)
	NOTMUCH_CONFIG=$WORK/nm-mail notmuch tag +docs '*'
	keys '='
	wait_for '┌─'
	shot threaded-index
	keys '30j' # row 31: the plain conversation's newest message
	keys $'\r'
	wait_for 'Good catch'
	shot pager-plain
	quit

	launch "$WORK/cfg-html" "$WORK/nm-mail-html"
	wait_for 'semiconductor'
	keys $'\r'
	sleep 2
	keys $'\ei' # alt+i: load remote images
	sleep 8      # the fetches land, the images seat
	keys '18j'   # scroll the first chart to mid-window
	shot pager-html-images 4
	keys 'r'     # reply: the HTML mail's quote arrives as markdown
	wait_for 'wrote:'
	shot reply-markdown 3
	quit
}

case "${1:-}" in
setup) setup ;;
"")
	export PATH=$PREFIX/kitty/bin:$PATH
	capture
	;;
*) echo "usage: $0 [setup]" >&2; exit 2 ;;
esac
