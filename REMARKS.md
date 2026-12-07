# Mr. Code — owner remarks / fix list

Recorded from the owner's notes. Each item is a real complaint to fix.

## 1. File/scan limits
- `read_file` caps at **1024 KB (1 MiB)** — too small for big files; make it configurable or larger, and clearly say when truncated.
- `search_files` caps at **5000 files** — raise/configurable; report truncation instead of failing silently.

## 2. Missing tools / helpers
- `pyright-langserver` not installed; other language servers, helpers, and compilers ("complainers"?) missing.
- `.CFUserTextEncoding`, `.DS_Store`, and other home/dotfile junk shows up in listings — filter it.
- Doctor should clearly report which language servers / helpers are missing and how to install them.

## 3. Skills
- Uses skills (note; verify skill loading is clear).

## 4. Rendering of model messages/output (major)
- "Planning is perfect, but rendering is messy." The model's message/output is the worst: it just fills the screen with the **same color, same block**.
- Must be **organized and designed** so you can tell at a glance what each thing is (message vs reasoning vs tool call vs tool output vs approval vs notice).
- "UI is important to understand and know what this is from this." Do this properly.
- People like **familiar and easy, organized** layouts.

## 5. Selection and copy (major)
- Can't **select text from the screen and copy it** (mouse is captured in fullscreen).
- Make native selection + copy work. Give a way to toggle mouse so both scrolling and selection are possible.

## 6. Screen style
- Needs a new rendering style; current is "horrible."
- Familiar, easy, organized is the goal.

## 7. Approval scope
- Approvals work, but **"always allow" should cover the whole directory**, not require a new approval per file.
- When the owner approves an edit in a directory, further edits in that directory should not re-prompt.
