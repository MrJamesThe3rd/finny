# Research: roles, permissions, invitations and membership lifecycle

Date: 2026-12-13. Scope: how to implement the already-decided four-role model,
invite links, ownership rules, org soft delete and case-insensitive login in
finny (Go/chi/Postgres 17) and finny-web (React/TanStack Query). Citations are
inline as `[n]` and listed under Sources. "Unverified" marks claims not
confirmed from a primary source.

## Summary

The decided design matches established practice: a single role → permission
table checked server-side, deny-by-default, is what NIST calls core RBAC and what
OWASP recommends. Sentry and Plausible ship the same pattern in source [1][2][13][14].
Invite tokens should follow the reset-token rules in OWASP's Forgot Password
cheat sheet. That means CSPRNG output, a short expiry, single use, a
`no-referrer` policy and rate limiting. GitLab stores only a keyed hash of its
invite tokens [3][15], which finny should copy because finny already does it
for refresh tokens. The rest of the work is in a few known gaps. First,
`AddMember`'s upsert can demote the last owner without taking the
last-owner lock. Second, login has a timing oracle for unknown users. Third, the
`users.email`/`username` uniqueness is case-sensitive. Fourth, bcrypt's 72-byte
limit sits under NIST's 64-character maximum, so it fits, but only just. For the
middle role's name, the strongest candidates are **manager** (Sentry) and
**administrator** (Stripe, Xero, Slack "Admin"), and "administrator" collides
with the instance admin.

## A. RBAC modelling

**Terminology.** In the NIST model, *users* are assigned *roles*, and roles are
assigned *permissions*, each an *operation* on an *object*. The model was
standardised as ANSI/INCITS 359 [1]. finny's fixed four roles are "core RBAC"
with an implicit hierarchy. There is no need for sessions, constraints or
user-defined roles.

**OWASP guidance** [2]:
- "Deny access by default."
- Validate permissions on every request, because one unchecked path is enough.
- Prefer global enforcement such as middleware.
- Never let client-side checks decide.
- Against IDOR, check authorisation per object, not per type. Obscured IDs are not
  a defence.
- Unit- and integration-test access-control logic.

OWASP leans towards ABAC/ReBAC for growth. With four fixed roles, RBAC is
proportionate and avoids "role explosion", so this concern does not apply yet.

**Prior art for the table:**
- Sentry defines `SENTRY_ROLES` as an ordered tuple of role → scope sets. A
  comment notes that a role "earlier in the chain cannot manage" later ones,
  which is exactly "invite only into a role you could assign" [13].
- Sentry also serialises the caller's scopes as an `access` list in the
  organization response so the UI can hide actions [16].
- Plausible enumerates `[:guest, :viewer, :editor, :admin, :owner, :billing]` as
  a closed Ecto enum [14].
- Gitea uses an ordered `AccessMode` (none/read/write/admin/owner) [17].

**Check placement in finny.** The existing split works and the table slots into
it. `RequireOrg` resolves the membership. A generic `RequirePermission(p)` would
replace `RequireOwner`. Where a rule depends on the target, such as "may this
actor demote *that* member?" or the `OwnerOnlyStatus` status transitions, the
check belongs in the handler or service, against the same table. Keep the
domain packages free of `org.Role`, as today, by passing a `Permission` or a
boolean.

**Recommendation for finny**
- `org.Permission` constants plus `var rolePermissions = map[Role]map[Permission]bool`, and a single `Can(role, perm) bool` that returns false for unknown roles and unknown permissions (deny by default).
- `middleware.RequirePermission(perm)` replaces `RequireOwner`, and both transaction status paths call `Can`.
- Add a rank function for "may assign role X": the actor may assign X only if `Can(actor, manage_members)` and X is not owner unless the actor is owner.
- Test exhaustively with a table-driven test over roles × permissions against a literal expected matrix. Add a router-level test that walks `chi.Walk` and fails if any scoped route lacks a permission middleware or an explicit allow-list entry.
- Expose `GET /api/v1/orgs/{current}/membership` (inside `RequireOrg`), returning `{role, permissions: [...]}`, or add `role` and `permissions` to each item of `GET /orgs`. The UI uses it only to hide controls, and every endpoint still enforces.

## B. Role naming (for the owner-minus-ownership role)

| Product | Top | Owner-like but restricted | Notes |
|---|---|---|---|
| Slack | Primary Owner | Owner; Admin | Owners are the same "except they can't delete or transfer" [18]. Admins manage members but have no billing access. |
| QuickBooks Online | Primary admin | Company admin | A company admin "can't change or reassign the primary admin role" [19]. |
| Stripe | Account owner / Super Administrator | Administrator | An Administrator "can't ... change the account owner" [20]. |
| Xero | Subscriber | Administrator (renamed from Advisor in a recent update) | "Advisor is now Administrator" [21]. Xero Central pages could not be fetched (unverified detail). |
| Sentry | Owner | Manager | Only owners can remove the organization or edit billing [22]. |
| GitLab | Owner | Maintainer | Maintainers cannot manage Owners or delete the group [23]. |
| GitHub | Owner | — (Member plus specialist roles) | [24] |
| Google Workspace | Super Admin | delegated admin roles | Recommends at least two super admins [25]. |

**Candidates:**
1. **manager** (Sentry). Its meaning, managing people and settings but not ownership, matches decision 1, and it does not collide with `is_admin`.
2. **administrator / org admin** (Stripe, Xero, Slack Admin, QuickBooks "Company admin"). This is the most familiar to accounting users, but it collides with instance admin (decision 5).
3. **co-owner** describes the role well, but no surveyed product uses it (unverified as a convention), and it implies "can touch owners".
4. **maintainer** (GitLab). It reads as developer jargon for a bookkeeping app.

## C. Invitation tokens

**Mechanics** (OWASP Forgot Password [3]):
- Generate tokens with a CSPRNG, long enough to resist brute force.
- Store them securely.
- Invalidate them on use and let them expire.
- Rate-limit token guessing.
- Set the `Referrer-Policy` to `no-referrer` on the page that carries the token.
- Build URLs from a configured base URL, never from the `Host` header.

Supporting sources:
- RFC 6750 §5.3: bearer tokens "SHOULD NOT be passed in page URLs", because URLs end up in history and logs [26]. An emailed link cannot avoid this, so it relies on single use and short expiry.
- MDN: the browser default is now `strict-origin-when-cross-origin`, which already strips paths cross-origin. `no-referrer` removes the header entirely [27].
- Go 1.24+ `crypto/rand.Text()` returns base32 with "at least 128 bits of randomness" [28]. finny targets Go 1.26.

**Real implementations:**
- *GitLab* generates `Devise.friendly_token` and stores only `OpenSSL::HMAC.hexdigest("SHA256", key, raw)`. It looks up by digest and nulls `invite_token` on accept [15][29]. When the signed-in user's verified email doesn't match, GitLab shows a prompt instead of auto-accepting [30].
- *Sentry* stores a `secrets.token_hex(32)` **in plaintext**, expires it after `INVITE_DAYS_VALID = 30`, and compares with `constant_time_compare` [31][32]. When a session email is used for matching, Sentry compares emails ASCII-case-insensitively (`emails_match`) [33].
- Cal.com could not be checked (the source search failed).

If only a SHA-256 hash is stored and the lookup is `WHERE token_hash = $1`, a timing attack on the index gains nothing: an attacker cannot choose hash prefixes. A constant-time compare matters only if raw tokens are stored, as Sentry does.

**Enumeration.** OWASP [4] asks for identical responses (body, status and timing) whether or not an account exists. Creating an invite must therefore not tell the inviter whether the email already has an account. The accept page is reachable only by token holders, so it may branch between "sign in" and "set username and password", as GitLab does [30].

**Recommendation for finny**
- Create an `invitations` table with `id`, `org_id`, `email` (case-insensitive, see F), `role`, `token_hash` UNIQUE, `invited_by`, `created_at`, `expires_at` (+7d), `accepted_at`, `accepted_by`, `revoked_at`. Add a partial unique index on `(org_id, lower(email)) WHERE accepted_at IS NULL AND revoked_at IS NULL`. A re-invite revokes the old row and inserts a new one in a single transaction.
- Generate the token with `rand.Text()` and store `auth.HashToken` (SHA-256), reusing the refresh-token helper. Return the raw link once on creation, never on list.
- Accept in a single transaction: `SELECT … FOR UPDATE` on the invite, then check the invite is unexpired and not revoked or accepted, and that the email matches the authenticated user (case-insensitive). Then upsert the membership, set `accepted_at`, and write the audit row.
- If a different user is signed in, return a distinct error such as `INVITE_EMAIL_MISMATCH` that names the invited email (masked). Offer "sign out and continue" rather than accepting.
- Invitee already an active member: refuse with `ALREADY_MEMBER` and mark the invite consumed. Role changes go through the role-change endpoint, not through invites. (This is a proposal; the user may prefer otherwise.)
- Serve the SPA accept route with `Referrer-Policy: no-referrer`. Put the token in the URL fragment (`/invite#t=…`) so it never reaches server access logs, then POST it.
- Rate-limit `POST /invitations/accept` and the lookup per IP. Return one generic `INVITE_INVALID` for unknown, expired, revoked and used tokens.
- Make invite creation look the same regardless of whether the email has an account.

## D. Ownership transfer and last-owner protection

- **GitHub** has no transfer primitive. You promote another member to owner, then remove yourself [34]. Owners should be "limited, but to no less than two people" [24].
- **Slack** has one Primary Owner. Only the Primary Owner can transfer the role, and the former holder becomes an Owner (Slack help, via search snippet; unverified page text) [35].
- **Google Workspace** recommends at least two super admins [25].

For finny, with multiple equal owners and decision 2, "transfer" is promote-then-optionally-demote-self, done in one transaction.

**Concurrency.** Postgres row locks: `FOR UPDATE` prevents other transactions from locking, modifying or deleting the row until commit. Deadlocks are avoided by locking "in a consistent order" [5]. `lockActiveMembers` already locks every active membership of the org, ordered by `created_at`, before revoking. That is correct and deadlock-safe.

**Gaps found in the code:**
- `Store.AddMember` (`internal/org/store/store.go`) is `INSERT … ON CONFLICT (user_id, org_id) DO UPDATE SET role = EXCLUDED.role`. Re-adding an existing sole owner as `accountant` demotes them **without** the lock or the last-owner check. This is a live bypass today.
- `RequireOwner` reads the actor's role before the transaction. A concurrently demoted owner can still act once. For owner-touching operations, re-read the actor's membership inside the locked set.

**Recommendation for finny**
- Add a dedicated `ChangeRole` and make `AddMember` insert-only (or reactivate only revoked rows). Every role change, revocation and transfer goes through `lockActiveMembers`, and the "≥1 active owner after the change" check runs on the locked snapshot.
- Re-verify the actor's own role inside the same locked transaction for operations on owners.
- Add a test that runs two concurrent "demote the other owner" transactions against real Postgres and asserts exactly one succeeds.

## E. Organization soft delete

No primary source surveyed documents a B2B grace-period pattern in detail. Slack only states that only the Primary Owner can delete [36], and Sentry only that owners can remove the organization [22]. The approach below is a design proposal.

**Retention (not legal advice).** Portugal's VAT code art. 52(1) requires books and supporting documents to be kept "durante os 10 anos civis subsequentes" [6]. DL 28/2019 art. 19 sets a general 10-year rule; that wording was confirmed only via secondary sources [37]. EU VAT Directive art. 247 leaves the invoice storage period to Member States (EUR-Lex could not be fetched; unverified). GDPR art. 17(3)(b) exempts erasure needed for a legal obligation (not fetched; unverified). The upshot is that "delete" must not hard-delete books.

**Recommendation for finny**
- Add `organizations.deleted_at` and `deleted_by`, plus an audit row. `RequireOrg`'s membership query joins `organizations` with `deleted_at IS NULL`, so a deleted org yields the same `ORG_FORBIDDEN` as "not yours". `ListForUser` filters the same way.
- Leave memberships untouched (append-only history). Revoke pending invites in the same transaction.
- No session revocation is needed, because the per-request check already blocks access.
- Restoring during a grace period is an instance-admin action. Purge, if ever, is a separate, explicit, retention-aware job.

## F. Case-insensitive email, usernames, passwords

Postgres options:
- **`citext`.** Its docs recommend nondeterministic collations instead. citext follows `LC_CTYPE`, mishandles some Unicode case mappings, is slower than `text`, and depends on `search_path` [7].
- **Nondeterministic ICU collation** (`und-u-ks-level2`, `deterministic = false`). This is correct Unicode case-insensitivity, but it carries a performance penalty, gets no B-tree deduplication, and in PG17 "pattern matching operations" are unsupported [8].
- **`UNIQUE INDEX … (lower(email))`.** The docs show this exact pattern for case-differing values [9]. It is simple, and queries must use `lower(email) = lower($1)`.

OWASP lets users log in with email or a non-email username [4], but says nothing on case.

**Passwords.** NIST SP 800-63B rev 4 §3.1.1.2 [10]:
- Minimum 15 characters for single-factor use (8 only with MFA).
- Allow at least 64 characters.
- Impose no composition rules and no periodic rotation.
- Block common or breached passwords.
- Do not truncate.

OWASP agrees and points to Pwned Passwords [4]. Go's bcrypt rejects inputs over 72 bytes with `ErrPasswordTooLong` [11]. 64 ASCII characters fit, but 64 multi-byte Unicode characters may not. Reject passwords over 72 bytes explicitly, with a clear message.

**Login timing.** `auth.Service.Login` returns immediately on unknown users, skipping bcrypt. OWASP warns that processing time can reveal whether an account exists [4]. Compare against a dummy hash on that path.

**Recommendation for finny**
- Use a `lower(email)` unique index (simplest, with no extension or collation caveats on PG17), and normalise to lower-case on write. In a migration, first run `SELECT lower(email), count(*) … HAVING count(*) > 1` (and the same for `lower(username)`) and abort with the collisions listed. Apply the same treatment to usernames, so that `email = $1 OR username = $1` becomes `lower(…) = lower($1)`.
- Validate usernames: no `@`, plus a CHECK constraint `username NOT LIKE '%@%'`, so no username can equal anyone's email.
- At invite acceptance, require ≥15 characters (no MFA yet), allow up to 72 bytes, use no composition rules, and check against a breached or common list (offline k-anonymity range download, or the Pwned Passwords API).

## G. Revocation effects

Confirmed from code: `RequireOrg` calls `GetMembership` on every scoped request with `revoked_at IS NULL` (`internal/http/middleware/org.go`, `internal/org/store/store.go`). Revocation and downgrade therefore take effect on the next request, whatever the JWT lifetime. finny-web already clears the stored org on `ORG_FORBIDDEN` (`src/api/client.ts`).

**Recommendation for finny**
- On `ORG_FORBIDDEN`, also `queryClient.removeQueries()` for scoped keys (or clear the cache entirely) and invalidate the `['orgs']` list, so the picker reflects reality.
- On `ROLE_FORBIDDEN`, invalidate the membership/permissions query so hidden actions update after a downgrade.
- Refetch membership on window focus (TanStack Query's default `refetchOnWindowFocus`) to keep the UI close to the truth. The server remains the authority.

## H. Audit

OWASP Logging [12] lists among the events to record:
- authorization failures;
- "user administration, including changes to privileges";
- use of administrative privileges;
- creation and deletion of system-level objects.

Each event should record when, where, who and what. Never log tokens, session identifiers or passwords.

**Recommendation for finny**
- Write same-transaction `audit_log` rows for invite created, revoked, replaced, accepted and (optionally) expired-on-attempt; for member role changed (old and new role); for member revoked; for ownership granted or demoted; and for org deleted and restored.
- Store the invite id and the invitee email, never the token or its hash.
- Instance-admin actions without an org (user create, delete) need a home. Either make `audit_log.org_id` nullable or add an instance-level log. This is an open question.
- Keep `slog` lines for denied `RequireOrg` and `RequirePermission` checks (the former already exists).

## Sources

1. NIST CSRC, Role Based Access Control project. https://csrc.nist.gov/projects/role-based-access-control
2. OWASP Authorization Cheat Sheet. https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html
3. OWASP Forgot Password Cheat Sheet. https://cheatsheetseries.owasp.org/cheatsheets/Forgot_Password_Cheat_Sheet.html
4. OWASP Authentication Cheat Sheet. https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html
5. PostgreSQL 17, Explicit Locking. https://www.postgresql.org/docs/17/explicit-locking.html
6. Código do IVA, art. 52.º (Portal das Finanças). https://info.portaldasfinancas.gov.pt/pt/informacao_fiscal/codigos_tributarios/civa_rep/Pages/iva52.aspx
7. PostgreSQL 17, citext. https://www.postgresql.org/docs/17/citext.html
8. PostgreSQL 17, Collation Support. https://www.postgresql.org/docs/17/collation.html
9. PostgreSQL 17, Indexes on Expressions. https://www.postgresql.org/docs/17/indexes-expressional.html
10. NIST SP 800-63B-4. https://pages.nist.gov/800-63-4/sp800-63b.html
11. golang.org/x/crypto/bcrypt. https://pkg.go.dev/golang.org/x/crypto/bcrypt
12. OWASP Logging Cheat Sheet. https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html
13. Sentry `SENTRY_ROLES`. https://github.com/getsentry/sentry/blob/master/src/sentry/conf/server.py
14. Plausible `Teams.Membership`. https://github.com/plausible/analytics/blob/master/lib/plausible/teams/membership.ex
15. GitLab `Member` model. https://gitlab.com/gitlab-org/gitlab/-/blob/master/app/models/member.rb
16. Sentry organization serializer (`access`). https://github.com/getsentry/sentry/blob/master/src/sentry/api/serializers/models/organization.py
17. Gitea `AccessMode`. https://github.com/go-gitea/gitea/blob/main/models/perm/access_mode.go
18. Slack, Types of roles. https://slack.com/help/articles/360018112273-Types-of-roles-in-Slack
19. QuickBooks Online, User roles and access rights. https://quickbooks.intuit.com/learn-support/en-global/help-article/access-permissions/user-roles-access-rights-quickbooks-online/L66POfRrI_ROW_en
20. Stripe, User roles. https://docs.stripe.com/get-started/account/teams/roles
21. Xero blog, User permissions update. https://blog.xero.com/product-updates/user-permissions/
22. Sentry, Organization membership. https://docs.sentry.io/organization/membership/
23. GitLab, Roles and permissions. https://docs.gitlab.com/user/permissions/
24. GitHub, Roles in an organization. https://docs.github.com/en/organizations/managing-peoples-access-to-your-organization-with-roles/roles-in-an-organization
25. Google Workspace, Pre-built administrator roles. https://knowledge.workspace.google.com/admin/users/prebuilt-administrator-roles
26. RFC 6750 §5.3. https://www.rfc-editor.org/rfc/rfc6750#section-5.3
27. MDN, Referrer-Policy. https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Referrer-Policy
28. Go `crypto/rand`. https://pkg.go.dev/crypto/rand
29. Devise `TokenGenerator`. https://github.com/heartcombo/devise/blob/main/lib/devise/token_generator.rb
30. GitLab `InvitesController`. https://gitlab.com/gitlab-org/gitlab/-/blob/master/app/controllers/invites_controller.rb
31. Sentry `OrganizationMember`. https://github.com/getsentry/sentry/blob/master/src/sentry/models/organizationmember.py
32. Sentry `invite_helper.py`. https://github.com/getsentry/sentry/blob/master/src/sentry/api/invite_helper.py
33. Sentry `auth/email.py`. https://github.com/getsentry/sentry/blob/master/src/sentry/auth/email.py
34. GitHub, Transferring organization ownership. https://docs.github.com/en/enterprise-cloud@latest/organizations/managing-organization-settings/transferring-organization-ownership
35. Slack, Transfer ownership of a workspace or org (search snippet only). https://slack.com/help/articles/204401633-Transfer-ownership-of-a-workspace-or-org
36. Slack, Delete a workspace (fetched page). https://slack.com/help/articles/204067366
37. Portal das Finanças, DL 28/2019 clarification (secondary for art. 19 wording). https://info.portaldasfinancas.gov.pt/pt/destaques/Paginas/Decreto_Lei_28_2019_Esclarecimento.aspx
