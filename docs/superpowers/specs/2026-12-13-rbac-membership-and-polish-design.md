# RBAC, Membership and Everyday Polish — Design

**Date:** 2026-12-13
**Status:** Awaiting approval
**Repos:** `finny` (Go API) and `finny-web` (React SPA)
**Research:** [`docs/research/2026-12-13-rbac-membership.md`](../../research/2026-12-13-rbac-membership.md),
[`docs/research/2026-12-13-toasts-and-keyboard.md`](../../research/2026-12-13-toasts-and-keyboard.md)

## Goal

Make finny usable by a whole company: several people per organization, each
with a role that limits what they can do, invited by link rather than created
by hand. Polish the everyday screens along the way: feedback after each action,
keyboard navigation through the transaction list.

Today finny runs one instance per company. The long-term goal is a self-serve
SaaS, so nothing here should assume a single tenant.

## Principles

- **Use established libraries over code of our own** where one fits. This
  replaces the roadmap's "a dependency must beat a few lines of our own" rule
  for the libraries chosen below. Each was checked for current releases.
- **One source of truth for each fact.** Who has which role lives in the
  `memberships` table. What each role may do lives in one Casbin policy file.
- **If a rule doesn't fit the library, suspect the design first.** Every
  permission rule is in Casbin. Our own code keeps only rules about the data,
  such as "an organization always has an owner".

## New dependencies

| Library | Where | Purpose | Version checked |
|---|---|---|---|
| `github.com/casbin/casbin/v3` | finny | Permission checks | v3.12.0 (2026-11-21) |
| `github.com/go-chi/httprate` | finny | Rate limiting | v0.16.1 (2026-10-08) |
| `sqlc` (tool, not a runtime dependency) | finny | Generates type-safe Go from SQL, trial on new tables | v1.31.1 (2026-04-22) |
| `sonner` | finny-web | Toasts | 2.0.8 |
| `react-aria-components` | finny-web | Accessible dialogs, menus, selects | 1.23.0 (2026-12-02) |
| `axe-core` (dev only) | finny-web | Automated accessibility checks in tests | 4.14.1 |

Considered and rejected:
- **modb.** It describes itself as experimental, and nothing has been pushed since January 2025.
- **OpenFGA, SpiceDB, Cerbos.** Each runs as a separate service, which is too much for four fixed roles.
- **gorbac.** It has no tagged v3 release.
- **react-hook-form + zod.** The forms are few and small.
- **date-fns.** `Intl` already handles formatting.
- **List virtualization.** The list already loads in pages of 50.
- **`eslint-plugin-jsx-a11y`.** It doesn't support ESLint 10 yet.

## Roles and permissions

There are four organization roles. The instance-wide `users.is_admin` keeps
the name **admin**, and it grants no access to any organization's books.

| Role | In short |
|---|---|
| **Owner** | Everything. |
| **Manager** | Everything except managing owners and deleting the organization. |
| **Accountant** | Day-to-day bookkeeping. Cannot delete, cannot manage people. |
| **Viewer** | Read and export only. |

| Action | Owner | Manager | Accountant | Viewer |
|---|:-:|:-:|:-:|:-:|
| View transactions, documents, backends | ✅ | ✅ | ✅ | ✅ |
| Export (preview and download zip) | ✅ | ✅ | ✅ | ✅ |
| View the members list | ✅ | ✅ | ✅ | ✅ |
| Edit description | ✅ | ✅ | ✅ | — |
| Set status pending / complete | ✅ | ✅ | ✅ | — |
| Set status no_invoice / draft | ✅ | ✅ | — | — |
| Import CSV, create transaction | ✅ | ✅ | ✅ | — |
| Upload / attach document | ✅ | ✅ | ✅ | — |
| View the audit log | ✅ | ✅ | ✅ | — |
| Delete transaction or document | ✅ | ✅ | — | — |
| Manage storage backends | ✅ | ✅ | — | — |
| Rename organization | ✅ | ✅ | — | — |
| Invite / change role / remove: manager, accountant, viewer | ✅ | ✅ | — | — |
| Invite / change role / remove: owner | ✅ | — | — | — |
| Delete organization | ✅ | — | — | — |

### Casbin

- **Model and policy.** Both are embedded in the binary with `go:embed`, and
  Casbin gets no database tables of its own.
- **Checks.** Each check is `Enforce(role, resource, action)`. The role comes
  from the membership row that `RequireOrg` already loads on every request.
- **Rules that depend on a value** put that value into the resource name, so
  they stay plain role-and-resource rules:
  - **Members.** Acting on a member needs `members:<their role>`, and
    inviting as role X needs `members:X`. Changing a role from A to B needs
    both `members:A` and `members:B`.
  - **Transaction status.** Setting a status needs
    `transaction_status:<status>`.
- **The rest of the resources:** `transactions`, `documents`, `backends`,
  `import`, `export`, `members`, `audit`, `org`.
- **Enforcement.** A `RequirePermission(resource, action)` middleware guards
  each route. Checks that depend on a value, such as a member's role or the
  new status, call the enforcer from the handler. It replaces both
  `RequireOwner` and `transaction.OwnerOnlyStatus`.
- **Default deny.** Unknown roles, resources and actions are all refused.

### Rules kept in our own code

These are rules about the data, not permissions:
- **An organization always keeps at least one active owner.** Removing a
  member and changing a role both go through the existing
  locked owner count (`lockActiveMembers`).
- **An active member can't be added again.** Adding is insert-only. A revoked
  member can be re-added; an active one is refused with `MEMBER_EXISTS`.

There is no re-read of the acting user's role inside the transaction. The
middleware already reads it fresh on every request.

### Ownership transfer

There's no separate feature for this. An owner promotes someone else to owner,
then steps down.

## Invites

- **Creating one.** The inviter gives an email and a role, and must hold the
  permission for that role (`members:<role>`). The server returns a link,
  which the inviter copies. Email delivery comes later.
- **The token.**
  - Made with `crypto/rand.Text()`, and only its SHA-256 hash is stored
    (`auth.HashToken`).
  - It goes in the URL **fragment** (`/invite#<token>`), so it never reaches
    server logs.
  - The invite page sends `Referrer-Policy: no-referrer`.
- **Validity.** An invite can be used once and expires after 7 days. It is
  bound to the organization, the role and the email.
- **Limits.**
  - At most one pending invite per organization and email: a partial unique
    index on `(org_id, lower(email))` over pending invites.
  - Inviting someone again replaces their old invite.
  - Inviting an email that is already an active member is refused.
- **Managing them.** Owners and managers see the pending invites and can
  cancel them.
- **Accepting.**
  - Runs under `SELECT … FOR UPDATE` and is rate-limited.
  - If the email already has an account, the person signs in, and the
    account's email must match the invite. Otherwise they choose a username
    and password.
  - Every failure returns one generic `INVITE_INVALID`, so a failed attempt
    reveals nothing about why.
- **Storage.** The invites store is the **sqlc trial** (see Delivery).

## Accounts and login

- **Usernames.** They cannot contain `@`, which a CHECK constraint enforces.
- **Login.** It accepts either email or username, compared case-insensitively.
- **Unique indexes** on `lower(email)` and `lower(username)` replace the
  case-sensitive ones.
- **The migration checks first.** Before it adds the new constraints, it
  looks for collisions and usernames containing `@`, and stops with a clear
  list if it finds any.
- **Passwords** need at least 8 characters and at most 72 bytes, which is
  bcrypt's limit. That applies to invite sign-up and to passwords an admin
  sets. There's no breached-password list.
- **Login timing.** When the user doesn't exist, login still runs bcrypt
  against a fixed dummy hash, so response time no longer reveals which
  accounts exist.

## Deleting an organization

- **Who.** Owners only. It is a soft delete: `organizations.deleted_at`.
- **Effect.** A deleted organization disappears from `GET /orgs`, and
  `RequireOrg` refuses it with `ORG_FORBIDDEN`.
- **Restore.** Only the instance admin can restore one, and there's no grace
  period.
- **No purge.** Books are never purged. Portuguese law (CIVA art. 52) requires
  keeping them for 10 years. This is not legal advice.

## Instance admin audit

Actions the instance admin takes go into a separate `instance_audit_log`
table: creating users, setting passwords and restoring organizations. This
table is the second **sqlc trial**.

## Hardening

- **Rate limiting** with `httprate`, by IP address and by login name. It
  covers `/auth/login`, `/auth/refresh` and invite acceptance. The counts are
  kept in memory; SaaS would need the Redis backend.
- **Headers on every response:** `X-Content-Type-Options: nosniff`,
  `Referrer-Policy: no-referrer`, and `Cache-Control: no-store` on the API.
  Set with chi's `middleware.SetHeader`.
- **Size limit.** JSON request bodies are capped with chi's
  `middleware.RequestSize`. Uploads keep their own cap.
- **`govulncheck`** runs in finny's CI.
- **Dependabot** runs on both repos, covering Go modules, npm and GitHub
  Actions, with weekly grouped PRs.

## Frontend

### Toasts (`sonner`)

- **Where.** Bottom-left, over the list and away from the panel's Save and
  Delete buttons (WCAG 2.4.11).
- **Behaviour.**
  - At most 3 show at once.
  - They're announced politely to screen readers and never take focus.
  - They pause on hover and while the browser tab is hidden.
  - They respect reduced-motion settings.
- **What uses them.** Success messages are triggered from the `mutate`
  callbacks. Errors stay inline.
- **Before adopting it,** check that it pauses on keyboard focus and never
  takes focus. If either check fails, report back before building our own.

### Keyboard navigation on the transaction list

- **Only while the list has focus:** `j`/`k`, ↑/↓, Home/End move focus, and
  Enter opens the focused row.
- **In the panel,** Esc closes it and returns focus to the row that was open.
- **Focus after changes.**
  - After a delete, focus moves to the next row.
  - After "Load more", focus moves to the first new row.
- **Row structure.** Rows stay plain buttons with a roving tabindex, so Tab
  reaches the list once. They don't become an ARIA listbox or grid.
- **No page-wide single-key shortcuts** (`/`, `e`, `?`), so there's no
  setting for them and no help dialog. That keeps us within WCAG 2.1.4.

### Permissions in the UI

- **Source.** `GET /orgs` returns the user's role and permission list for
  each organization.
- **Checks.** A `can('transactions:delete')` helper hides or disables
  controls. The server still enforces everything.
- **Losing access.** On `ORG_FORBIDDEN`, clear only that organization's
  cached data and switch to another organization.

### Components (`react-aria-components`)

- **New pieces:**
  - a members page: list, role picker, per-member actions menu, remove
    confirmation
  - an invite dialog that shows the link to copy
  - a pending-invites list
  - the invite acceptance page
  - organization settings: rename, and delete with a confirmation dialog
- **Replaced as part of this work:** the existing `Select` and
  `ConfirmButton`.

### Accessibility tests

An `axe-core` helper in Vitest fails a test on any violation. It runs on the
login, transactions, members and invite screens, and on each dialog.

## Delivery

Each step below is one PR. Steps 1 and 3 are small and are only in finny.

1. **finny — owner-demotion and login timing fix.**
   - `AddMember` becomes insert-only: re-adding a revoked member is allowed,
     an active one gets `MEMBER_EXISTS`.
   - Login runs the dummy bcrypt check for unknown users.
   - A store test checks that re-adding an active owner as accountant is
     refused and leaves the owner unchanged.
   - This stays hand-written SQL.
2. **finny-web — toasts and keyboard navigation**, plus the `axe-core`
   helper, starting with the transactions screen.
3. **Hardening.**
   - finny: rate limiting, headers, body size limit, `govulncheck`,
     Dependabot.
   - finny-web: Dependabot.

   This step comes before step 4, because invite acceptance needs the rate
   limiting.
4. **finny — roles and Casbin.**
   - A migration widens the role CHECK to add `manager` and `viewer`.
   - The Casbin model and policy are added, with `RequirePermission`.
     `RequireOwner` and `OwnerOnlyStatus` are removed.
   - `GET /orgs` returns the role and permissions.
   - New endpoints: list members, change a member's role.
   - Tests:
     - a table-driven test of every role × resource × action;
     - a `chi.Walk` test that every scoped route has a permission check;
     - a store test that the last owner can't be demoted.
5. **finny — invites, accounts, org delete, instance audit.**
   - Migrations: invites, case-insensitive email and username with the
     collision check, `organizations.deleted_at`, `instance_audit_log`.
   - sqlc is set up, reading the goose migrations as its schema and
     generating code for `database/sql`. It is used only for the invites and
     `instance_audit_log` stores.
   - New endpoints: invites, accepting an invite, renaming and deleting an
     organization, and the instance admin restoring one.
6. **finny-web — RBAC UI.**
   - permissions and `can()`
   - members page, invites, acceptance page, organization settings
   - React Aria for every dialog, menu and select
   - handling `ORG_FORBIDDEN`
   - axe tests on the new screens
7. **Bulk actions.** Set status, delete and export for selected rows. See
   [`2026-12-15-bulk-actions-design.md`](2026-12-15-bulk-actions-design.md).

After the sqlc trial, decide whether converting the other stores becomes its
own project. If it does, the transaction list query goes last, since its
filters, search and sort change at runtime.

The OpenAPI spec and `finny-web`'s generated types are updated in the same
step as each API change.

## Roadmap updates when this lands

Phase 3.5 already lists these items, so mark them done:
- rate limiting on login
- security headers
- JSON body size limits
- the password policy

Its "Third-party libraries to evaluate" list gets the outcome of this review.
