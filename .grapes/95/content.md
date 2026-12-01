## Goal
PR screenshots line up: borders, dividers and columns sit where the terminal
draws them.

## Description
The screenshots in PRs #81 and #82 were rendered by `freeze` in a proportional
font, so text ran shorter than the borders around it and the dialog's dividers
drifted. `docs/development.md` gave the `freeze` command without a font and
mentioned the font only as a fix "if the PNG's borders do not line up", after
the fact. The recipe was also spread over three separate steps (colour fix,
render, font), and #82's dialog lost its bottom half to a `head -20` crop.

Put the rendering in one script, `scripts/shot`, that always passes a
monospace font, so following the recipe cannot fall back.

## Context
- `docs/development.md`, "Screenshots for Pull Requests": the recipe.
- `scripts/drive`: captures the screen (`screen 1 -e`); unchanged.
- `.devcontainer/Dockerfile` installs `fonts-dejavu-core` and `freeze`;
  DejaVu Sans Mono is at `/usr/share/fonts/truetype/dejavu/` on Debian and
  `/usr/share/fonts/dejavu-sans-mono-fonts/` on Fedora.
- `freeze` needs both `--font.family` and `--font.file`; the file alone still
  fell back once.

## Acceptance Criteria
- [x] `scripts/shot <capture.ansi> <shot.png>` renders with DejaVu Sans Mono,
  the colour-reset fix, a white background and line height 1, and fails when
  it finds no font file.
- [x] `docs/development.md` uses the script and says why not to call `freeze`
  directly, and not to crop through a dialog.
- [x] `docs/README.md` lists `scripts/shot`.

## Verify
Run from the worktree root, with captures of the #82 dialog and settings and
the #81 session list in `.grapes/95/tmp/`:
```bash
for f in dialog settings pr-list-two; do
  FREEZE=<freeze> scripts/shot .grapes/95/tmp/$f.ansi .grapes/95/tmp/$f.png
done
scripts/shot   # usage, exit 2
```

## Pass Criteria
Each PNG shows unbroken borders, aligned columns, and the dialog whole.
