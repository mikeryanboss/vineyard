### 2026-12-01T12:48
[DECISION] One script, `scripts/shot`, instead of more prose: the old recipe named the font only as a fix after the fact, and the PR #81 and #82 screenshots skipped it. DejaVu Sans Mono because the devcontainer installs it (`fonts-dejavu-core`) and Fedora ships it; the script finds the file under `/usr/share/fonts`, since the two put it in different directories. Line height 1 closes the gaps freeze otherwise leaves in vertical borders.

### 2026-12-01T12:49
[VERIFY] Rendered the #82 dialog and settings captures and the #81 session list with `scripts/shot` (freeze v0.2.2 from `.grapes/93/tmp/bin`): borders unbroken, columns aligned, dialog whole (`.grapes/95/tmp/*.png`). `scripts/shot` without arguments prints usage, exit 2; with `FREEZE=/nonexistent`, exit 127. PASS.
