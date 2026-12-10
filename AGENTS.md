# Contributor guidance

## Settings UI: it is TideMail's, and the old one is gone for good

The owner hated the original settings overlay: one flat, scrolling list of
every setting under small category headers, with a filled highlight bar. It was
replaced by a TideMail-style layout, and **it must not come back**.

Settings look and behave like TideMail's (`~/Projects/tidemail`,
`internal/ui/settings.go`, `soft_panel.go`, `form_render.go`):

- Two panes: a sidebar of sections (the current one in capitals and the accent
  color, the rest muted) and the rows of that section on the right.
- It is a floating panel (up to 100 columns wide, at most 21 rows of content),
  centered over the app. **Never make it full screen**; the owner does not
  want that.
- The focused row is marked with a `▌` rail and a brighter label, not a filled
  bar. Toggles read `● on` / `○ off`; pickers show the value with `‹›`; each row
  has a quiet `· hint` line under it saying what it does.
- Keys: up/down pick a section, right/enter steps into it, up/down pick a row,
  right/space change it forward, `-` changes it back, left or esc steps back
  out to the sections (esc also closes from the sections pane). Every row
  applies and saves as it changes.

Any new setting goes into a section in `internal/ui/settings.go` (declare its
field inside that section's range, add a label, a hint in `settings_view.go`,
and a value). Do not add a flat list, a category-header layout, or a different
look. When in doubt, open TideMail's settings and match it.

## Behavior of two-pane (categories + details) modals

This applies to Settings and to any other modal built the same way: a list of
categories on the left, the selected category's content on the right.

- **Left returns to the categories pane unless the cursor is editing text.**
  When a text field has focus, left/right move its caret; otherwise left
  always steps back out to the categories, and never changes a value.
- Esc steps back one level: from the details pane to the categories, then from
  the categories it closes the modal.
- Right (or enter) on a category steps into its details.
- With no text field, there is nothing to put left to use for, so changing a
  value uses right/space (forward) and `-` (back), not left.
- Up/down move within the focused pane and wrap inside it.

## Spelling

American spellings everywhere (`color`, not `colour`).
