# Contributor guidance

## Settings UI: it is TideMail's, and the old one is gone for good

The owner hated the original settings overlay: one flat, scrolling list of
every setting under small category headers, with a filled highlight bar. It was
replaced by a TideMail-style layout, and **it must not come back**.

Settings look and behave like TideMail's (`~/Projects/tidemail`,
`internal/ui/settings.go`, `soft_panel.go`, `form_render.go`):

- Two panes: a sidebar of sections (the current one in capitals and the accent
  color, the rest muted) and the rows of that section on the right.
- The focused row is marked with a `▌` rail and a brighter label, not a filled
  bar. Toggles read `● on` / `○ off`; pickers show the value with `‹›`; each row
  has a quiet `· hint` line under it saying what it does.
- Keys: up/down pick a section, right/enter steps into it, up/down pick a row,
  left/right change it, esc steps back out (and closes from the sections pane).
  Every row applies and saves as it changes.

Any new setting goes into a section in `internal/ui/settings.go` (declare its
field inside that section's range, add a label, a hint in `settings_view.go`,
and a value). Do not add a flat list, a category-header layout, or a different
look. When in doubt, open TideMail's settings and match it.

## Spelling

American spellings everywhere (`color`, not `colour`).
