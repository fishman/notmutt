#!/usr/bin/env python3
# Helpers for scripts/docs-screenshots.sh.
#   fixture ROOT REPO   build the fabricated maildirs under ROOT (no real mail)
#   shot DISPLAY OUT    grab the X display and write an optimised PNG
import os
import sys
from email.message import EmailMessage
from email.utils import format_datetime
from datetime import datetime, timedelta, timezone

BASE = datetime(2026, 11, 26, 9, 0, tzinfo=timezone.utc)  # fixed: screenshots stay reproducible
MAX_BYTES = 200 * 1024
seq = [0]


def maildir(root, name):
    d = os.path.join(root, name, "alpha", "INBOX")
    for sub in ("cur", "new", "tmp"):
        os.makedirs(os.path.join(d, sub), exist_ok=True)
    return d


def write(d, mid, when, frm, subj, body, refs=(), html=False):
    seq[0] += 1
    m = EmailMessage()
    m["From"] = f"{frm} <{frm.split()[0].lower()}@example.com>"
    m["To"] = "Alpha Team <team@example.com>"
    m["Subject"] = subj
    m["Date"] = format_datetime(when)
    m["Message-ID"] = f"<{mid}@example.com>"
    if refs:
        m["In-Reply-To"] = f"<{refs[-1]}@example.com>"
        m["References"] = " ".join(f"<{r}@example.com>" for r in refs)
    m.set_content(body, subtype="html" if html else "plain")
    ts = int(when.timestamp())
    with open(os.path.join(d, "cur", f"{ts}.{seq[0]}.fixture:2,S"), "wb") as f:
        f.write(bytes(m))


def branch(d, prefix, depth, parents, t):
    """Depth 0..7; two children at levels 2, 4 and 6 (the thread-tree fixture)."""
    t[0] += timedelta(minutes=10)
    write(d, prefix, t[0], "Acme Dev", f"Roadmap review ({prefix})", "Fixture body.\n", parents)
    if depth == 7:
        return
    for k in ("a", "b") if depth + 1 in (2, 4, 6) else ("a",):
        branch(d, prefix + k, depth + 1, parents + [prefix], t)


PLAIN = [
    ("Alpha QA", "plain0", "Release checklist for 1.0", """Hi all,

Before we tag 1.0 I would like to walk through the checklist once:

  1. the filter engine runs clean in dry-run on a copy of the mailbox
  2. staged tag ops survive a refresh (apply and undo both work)
  3. the docs site builds without warnings

Anything missing? I will collect answers until Friday.

Thanks,
Alpha QA
"""),
    ("Atlas Ops", "plain1", "Re: Release checklist for 1.0", """Alpha QA wrote:
> Before we tag 1.0 I would like to walk through the checklist once:
>
>   1. the filter engine runs clean in dry-run on a copy of the mailbox
>   2. staged tag ops survive a refresh (apply and undo both work)
>   3. the docs site builds without warnings

Two additions from the ops side: the packaging recipes need a version bump,
and the man pages must be regenerated before the tag.

-- 
Atlas Ops
"""),
    ("Alpha QA", "plain2", "Re: Release checklist for 1.0", """Atlas Ops wrote:
> Alpha QA wrote:
> > 2. staged tag ops survive a refresh (apply and undo both work)
>
> Two additions from the ops side: the packaging recipes need a version
> bump, and the man pages must be regenerated before the tag.

Good catch, added both. I also checked the refresh case: pending ops
render immediately and stay staged until you apply them with `$`.

Thanks,
Alpha QA
"""),
]


def fixture(root, repo):
    d = maildir(root, "mail")
    t = [BASE]
    # oldest first: the desc index lists the branch tree, then the plain
    # conversation (row 31), the chain and the flat thread
    write(d, "flat0", t[0], "Alpha QA", "Weekly sync agenda", "Fixture body.\n")
    for i in range(1, 5):
        t[0] += timedelta(minutes=10)
        write(d, f"flat{i}", t[0], f"Reply{i} Dev", "Re: Weekly sync agenda", "Fixture body.\n", ["flat0"])
    chain = []
    for i in range(8):
        t[0] += timedelta(minutes=10)
        write(d, f"chain{i}", t[0], "Atlas Ops", f"Migration notes (step {i})", "Fixture body.\n", chain)
        chain.append(f"chain{i}")
    refs = []
    for frm, mid, subj, body in PLAIN:
        t[0] += timedelta(minutes=20)
        write(d, mid, t[0], frm, subj, body, refs)
        refs.append(mid)
    branch(d, "B", 0, [], t)
    h = maildir(root, "mail-html")
    with open(os.path.join(repo, "src/testdata/html/semianalysis.html"), encoding="utf-8") as f:
        write(h, "newsletter0", BASE, "Atlas Research", "Weekly semiconductor newsletter", f.read(), html=True)


def shot(display, out):
    from PIL import Image, ImageGrab

    im = ImageGrab.grab(xdisplay=display).convert("RGB")
    for colors in (256, 128, 64, 32):
        im.quantize(colors=colors, method=Image.Quantize.FASTOCTREE, dither=Image.Dither.NONE).save(out, optimize=True)
        if os.path.getsize(out) <= MAX_BYTES:
            break
    print(f"{out}: {im.size[0]}x{im.size[1]}, {colors} colors, {os.path.getsize(out) // 1024} KB")


if __name__ == "__main__":
    cmd, *args = sys.argv[1:]
    if cmd == "shot":
        shot(*args)
    elif cmd == "fixture":
        fixture(*args)
    else:
        sys.exit(__doc__)
