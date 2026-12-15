# Bulk Actions on the Transaction List — Design

**Date:** 2026-12-15
**Status:** Approved
**Repos:** `finny` (Go API) and `finny-web` (React SPA)
**Follows:** step 7 of
[`2026-12-13-rbac-membership-and-polish-design.md`](2026-12-13-rbac-membership-and-polish-design.md)

## Goal

Select several transactions on the list and act on them at once: set their
status, delete them, or export them. Today every one of these is one
transaction at a time, which is slow after an import of a few hundred rows.

## Principles

- **Only rows you chose.** The user ticks rows that are on screen. There is no
  "everything matching this filter": a filter can match rows nobody has looked
  at.
- **Same rules as one at a time.** A bulk action checks the same permission,
  applies the same status rules, and writes the same audit entries as doing it
  row by row. Two paths with different rules is how a policy gets bypassed.
- **All or nothing.** A bulk request changes every row it names or none of
  them.

## Scope

| Action | Who | Endpoint |
|---|---|---|
| Set status | the roles allowed to set that status | `PATCH /transactions/status` |
| Delete | managers and owners (`transactions:delete`) | `POST /transactions/delete` |
| Export | everyone (`export:run`) | `ids` on `POST /export` and `POST /export/download` |

Out of scope:
- **Editing fields in bulk**, such as one description for many rows. It would
  re-infer every row's status, which is hard to predict.
- **Selecting by filter.** See Principles.
- **Undo** for status changes or deletes. See [Feedback](#feedback).
- **Restoring deleted transactions.** That is a feature of its own (a trash
  view) and should cover single deletes too.

## API (`finny`)

### Rules shared by the three actions

- **`ids`:** a list of transaction UUIDs, 1 to 500 of them. Anything else is
  `400 BAD_REQUEST`. Duplicates are collapsed before anything else is checked.
- **Organization:** the IDs are looked up inside the request's organization
  only. An ID from another organization, a deleted one, or one that doesn't
  exist all count as not found, so the answer reveals nothing about other
  organizations.
- **Not found:** if any ID is not found, nothing changes. The answer is
  `404 TRANSACTIONS_NOT_FOUND`, with the missing IDs in an `ids` field on the
  error object:

  ```json
  { "error": { "code": "TRANSACTIONS_NOT_FOUND", "message": "2 transactions were not found.", "ids": ["…", "…"] } }
  ```

  `ErrorResponse` in the OpenAPI spec gains the optional `ids`.
- **Permission:** checked once, before any row is read, so a refusal is
  `403 ROLE_FORBIDDEN` with nothing changed.
- **Transaction:** status and delete run in one database transaction. The
  rows are locked in ID order, so two overlapping bulk requests cannot
  deadlock.
- **Audit:** one entry per changed row, in the same shape the single-row
  action writes. There is no batch ID.

### `PATCH /transactions/status`

Body: `{ "ids": [...], "status": "complete" }`. Answer: `204`.

- **Permission:** `transaction_status:<status>:set`, the same `allowStatus`
  check as `PATCH /transactions/{id}/status`.
- **Rules:** the same as the single endpoint. `complete` is allowed without a
  document, and the status counts as set by hand afterwards.
- A row already in the target status is still written and audited, as the
  single endpoint does today.

### `POST /transactions/delete`

Body: `{ "ids": [...] }`. Answer: `204`.

- **Permission:** `transactions:delete`.
- **Behaviour:** the same soft delete as `DELETE /transactions/{id}`. Each row
  gets `deleted_at`, and its document stays in storage.
- **Why `POST`:** some proxies and HTTP clients drop the body of a `DELETE`.

### Export by IDs

`POST /export` and `POST /export/download` accept `ids` instead of the date
range they take today. `ids` together with either date is `400 BAD_REQUEST`.
Without `ids` nothing changes: either end of the range is optional, and no
dates at all still exports the whole history, which the Export page relies
on.

- `transaction.ListFilter` gains an `IDs` field, and the store adds
  `id = ANY($n)`.
- The all-or-nothing rule applies: a missing ID is `404
  TRANSACTIONS_NOT_FOUND`, and nothing is built.
- The zip looks exactly like a date-range export: documents plus
  `email_body.txt`, oldest first.

### Tests

- Handler tests per endpoint:
  - every permission, by role
  - 1 and 500 IDs; 0 and 501 IDs
  - duplicate IDs
  - a missing ID, which changes nothing
  - both or neither of `ids` and the date range on export
- Isolation tests in `internal/storetest`: IDs from another organization are
  not found and nothing is changed in either organization.
- An audit test: one entry per row, the same as the single-row action.

## Frontend (`finny-web`)

### Selection

- **Separate from the opened row.** Clicking a row still opens the panel, and
  ticking a checkbox doesn't. You can check one transaction's details without
  losing a selection.
- **Ways to select:**
  - a checkbox on each row
  - Shift+click on a checkbox selects the range from the last one ticked
  - "Select all", the action bar's checkbox, selects every loaded row
- **Limit:** at most 500 rows. Selecting all with more loaded selects the
  first 500, and the bar says "500 selected (limit)".
- **When the selection clears:**
  - after an action succeeds
  - when the filter or search changes, since that can hide selected rows
  - when the organization changes
- **When it stays:**
  - when only the sort changes (the same rows, in another order)
  - after a `403 ROLE_FORBIDDEN`, so the user can see what was refused

### Keyboard

Only while the list has focus, like `j`/`k` today. That keeps every
single-key shortcut scoped to the list, within WCAG 2.1.4.

| Key | Does |
|---|---|
| `x` | Toggles the focused row |
| Shift+`j`/`k`, Shift+↑/↓ | Moves focus and adds the row it lands on |
| Ctrl/Cmd+A | Selects every loaded row, up to 500 |
| Escape | Clears the selection; with nothing selected, closes the panel as today |

### Action bar

While anything is selected, the action bar replaces the toolbar above the
list. It holds:
- the count ("12 selected")
- the actions the role may use
- Clear

Each action is shown only to roles that can use it, hidden rather than
disabled, as in the rest of the UI:

- **Export:** everyone. It downloads the zip straight away, with no preview.
- **Status:** a menu of the statuses the role may set. Viewers don't see it.
- **Delete:** managers and owners. A confirmation dialog asks
  "Delete 12 transactions? Their documents stay in storage." No typing is
  needed.

The checkboxes show for every role, since everyone can export.

### Feedback

- **Status:** "12 transactions marked Complete".
- **Delete:** "12 transactions deleted". If the open row was among them, the
  panel closes.
- **Export:** the download itself is the feedback; a failure raises an error
  toast.
- **No Undo.** Undoing a status change would mean restoring a different old
  status on each row: either the endpoint returns the old statuses, or a
  second endpoint takes a status per row. A status can be set back by hand,
  and a delete is confirmed first.
- **Not found:** the error toast says how many rows were not found, and the
  list refetches. The selection is kept, so the user can retry.
- **`ROLE_FORBIDDEN`:** permissions are refreshed, as single actions already
  do.

### Accessibility

- **Rows stay plain buttons with a roving tabindex** (see the step 6 spec).
  Each checkbox is a separate control next to its row button, outside the
  roving Tab stop, and is named after the row, e.g. "Select Continente,
  12 Mar".
- **Selection state:** the checkbox's own checked state carries it.
  `aria-selected` is not valid on a button, so rows don't get it.
  `aria-current` keeps marking the row open in the panel.
- **The action bar** is a labelled toolbar. Its count is a polite live region,
  so "12 selected" is announced as it changes.
- **axe checks:** the list with rows selected, the action bar, the status
  menu, and the delete dialog.

### Tests

- **Selection:**
  - click, Shift+click, `x`, Shift+`j`/`k`, Ctrl/Cmd+A, Escape
  - the 500 limit
  - clearing on filter and organization change; keeping it on sort change
- **Per role:** which actions are shown, and which statuses are offered.
- **Each action:** the request it sends, the toast, the selection clearing,
  and the cache refetching.
- **Failures:** 404 `TRANSACTIONS_NOT_FOUND` and 403 `ROLE_FORBIDDEN` keep the
  selection.
- **Delete:** the dialog, and the panel closing when its row was deleted.

## Delivery

Two PRs, the API first, so the frontend generates its client from the merged
spec:

- **7a, `finny`:**
  - the two endpoints and `ids` on export
  - `ListFilter.IDs`
  - the `ErrorResponse` change
  - OpenAPI updates and tests
- **7b, `finny-web`:**
  - regenerate the client with `npm run gen:api`
  - selection and keyboard
  - the action bar, the status menu and the delete dialog
  - tests and axe checks
