# Toasts and keyboard navigation for finny-web

Date: 2026-12-13. Scope: finny-web (`src/pages/TransactionList.tsx`, `TransactionRow.tsx`, `TransactionsPage.tsx`, `TransactionPanel.tsx`, `src/components/ErrorNote.tsx`, `Button.tsx`). Claims carry a source link [n]. Anything marked **(unverified)** comes from secondary sources or my own knowledge, not a primary source.

## Summary

Success toasts should go in **one polite live region that is always mounted** (`role="status"`), never take focus, pause on hover and focus, and only say things the screen already shows. That last rule keeps a 4 s timeout outside WCAG 2.2.1. Errors stay inline in `ErrorNote` (`role="alert"`). zustand is already a dependency, so a store plus `toast.success()` called from `mutate()` callbacks needs no new package. For the list, keep the rows as native `<button>`s and add **roving tabindex** (one Tab stop, arrows and j/k move focus). Neither listbox nor grid fits well. Keep "focused row" separate from "opened row" (`?tx=`). Esc returns focus to the opened row. WCAG 2.1.4 is the decision that forces product work. j/k can pass by only working while the list has focus. Global `/`, `e` and `?` cannot, so they need a **user setting to turn single-key shortcuts off** (GitHub's approach), or a modifier.

## A. Toasts

- **Live region role.** In ARIA 1.2, `status` is advisory, with implicit `aria-live=polite` and `aria-atomic=true`. Authors "SHOULD ensure an element with role status does not receive focus" [1]. `alert` is assertive, and authors "SHOULD NOT require users to close an alert" [1]. WCAG 4.1.3 lists success and result messages, including a "Saved…" popup, as status messages handled by `role=status` (ARIA22). It lists overuse of `alert`/assertive for unimportant content as a failure [2]. Use polite for success. react-hot-toast uses `role: 'status', 'aria-live': 'polite'` for every toast [10]. Sonner uses `aria-live="polite"` on the container [11].
- **Mount the region first.** MDN: "Establish the live region before updating its content". The most reliable approach is to put it in the initial markup [3]. A region that mounts together with its first message is often not announced. So render the container permanently and inject only the toast children. `role="alert"` is an exception that browsers usually announce even when injected [3], which is why `ErrorNote` works.
- **Atomicity.** The implicit `aria-atomic=true` on `status` [1] means a stack would be re-read in full on every addition. Set `aria-atomic="false"` on the container, as Sonner does (`aria-atomic="false"`, `aria-relevant="additions text"`) [11], so only the new toast is spoken. MDN suggests adding a redundant `aria-live="polite"` next to `role="status"` [3].
- **Timeout and WCAG 2.2.1.** Content that disappears counts as a time limit only if the user has no other way to get the information. The Understanding doc's 5 s new-mail toast passes because the inbox shows the same thing [4]. "Saved", "Deleted" and "Imported 42 transactions" are all visible elsewhere (panel value, missing row, list total), so 4 s is fine. Any message that is the only record of something (for example "3 duplicates skipped") must also stay on screen. The APG alert pattern warns against auto-disappearing alerts [5]. Library defaults: Sonner 4000 ms [11], Radix 5000 ms [9], react-hot-toast success 2000 ms and others 4000 ms [12].
- **Pause.** Radix pauses on hover, focus and window blur [9]. Sonner pauses while expanded (hover), during pointer interaction, and while the document is hidden [11]. Do the same: hover, `focusin` inside the toast, and `document.hidden`.
- **No focus moves.** Required by [1] and the APG alert pattern [5]. Radix says toasts must not collect a response and recommends an AlertDialog for that [9]. With no undo, finny's toasts have no actions, so no F8 or Alt+T "jump to toasts" hotkey is needed (Radix F8 [9], Sonner Alt+T [11]).
- **Dismiss button.** Icon-only, so give it an `aria-label`: Sonner uses "Close toast" [11] and Radix uses `aria-label="Close"` [9]. Match `PanelHeader`: `IconButton aria-label="Dismiss notification"` with `✕`. Label the container with `aria-label="Notifications"` (the Radix, Sonner and React Aria default [9][11][13]).
- **Stacking.** Sonner shows 3 [11]. react-hot-toast keeps up to 20 [12]. Show at most 3 and drop the oldest.
- **Reduced motion.** Sonner's source has no `prefers-reduced-motion` handling [11]. Do better: Tailwind v4 `motion-safe:` maps to `prefers-reduced-motion: no-preference` [14], so animate only with `motion-safe:animate-…`. The panel's `animate-slide-in-right` has the same gap.
- **Placement.** SC 1.4.13 does not apply because the toast is not triggered by hover or focus [6]. SC 2.4.11 (AA) fails if author content *entirely* hides the focused component [7]. Bottom-right sits over the 320 px `TransactionPanel`, whose Save and Delete buttons may be near the bottom. Keep the toast short and narrow with a bottom inset, and check it does not cover a focused Save button. Auto-dismiss limits the risk, but that conclusion is **(my judgement)**.
- **Errors stay inline.** `ErrorNote` is persistent, sits next to the failed control, and uses `role=alert`, which matches [1][2][5]. A toasted error would vanish, which fails the 2.2.1 reasoning above [4]. Keep it.
- **API and trigger.** TanStack runs `useMutation` callbacks first and `mutate()` callbacks second. The latter "won't run if your component unmounts before the mutation finishes" [15]. That suits UI feedback: put `toast.success('Saved')` in the `mutate(…, { onSuccess })` call site and leave invalidation in the hooks. For delete, call the toast before `onClose` in the existing `onSuccess`.

### Recommendation for finny-web
- `src/store/toast.ts`: a zustand store `{ toasts, push, dismiss }` plus `export const toast = { success: (m) => useToastStore.getState().push(m) }`. Use ids from a counter and cap the list at 3.
- `src/components/Toaster.tsx`: always mounted once in `AppShell`, `<div role="status" aria-live="polite" aria-atomic="false" aria-label="Notifications" class="fixed bottom-4 right-4 …">`. Each toast owns its timer (4000 ms with a remaining-time counter) and pauses on `mouseenter`, `focusin` and `visibilitychange`.
- Success only, and only redundant information. Errors stay in `ErrorNote`. No focus movement. `motion-safe:` animations.

## B. Keyboard list navigation

- **Pattern choice.** Listbox suits *choosing* values. Options are read as one flat string and must not contain interactive elements [16]. A listbox is also not "an accessible way to present a list of interactive elements" [16]. A layout grid can hold one button per cell in a single column [17], but it brings grid semantics and keys that finny doesn't need. The rows are already native buttons, so the lightest correct option is a plain list of `<button>`s with **roving tabindex**. The focused row has `tabIndex=0`, the rest `-1`, arrows and j/k call `.focus()`, and "the user agent will scroll the newly focused element into view" [18]. With `aria-activedescendant` you must scroll yourself and need a role that supports it [18]. Avoid it.
- **Focus vs selection.** APG requires focus to stay visible and distinct from selection [18]. Mark the opened row (`?tx=`) with `aria-current="true"`. ARIA defines it as the current item in a set, which should be visually styled and appear only once [1]. Today that is `bg-accent-dim`. Give the focused row a `focus-visible` ring (SC 2.4.7). Enter and click activate the native button.
- **Do not open on j/k.** The panel is keyed by `selectedId` and drops unsaved edits on change (`TransactionsPage.tsx`). Opening on every j/k would silently discard a half-typed description. (APG also warns that selection-follows-focus can "severely degrade accessibility" [16].)
- **Panel focus.** Opening leaves focus on the row so j/k keeps working. `e` moves focus into `#panel-desc`. **Esc** closes the panel and focuses the row whose id was open. If that row is gone (filtered out, or opened from a pasted URL), focus the list container or the search box rather than leaving focus on `<body>` [18][19]. After **delete**, focus the next row (APG: the item after the deleted one [18]).
- **Load more.** j or ArrowDown on the last loaded row should move focus to the "Load more" button and stop there. Do not fetch implicitly. After a fetch, focus the first newly loaded row, because the button may unmount or be disabled while focused. **(Disabled-button focus behaviour is unverified.)** Make "Showing N of M" a polite `role="status"` so the count change is announced [2][3]. Home and End are recommended for lists longer than 5 items [16]. They are cheap to add.
- **Announcing.** Focusing a native button announces its text. The opened row announces "current" through `aria-current` [1]. No extra live region is needed.

### Recommendation for finny-web
- Roving tabindex on the existing `<button>` rows inside a `<ul aria-label="Transactions">`. Use Up/Down, j/k, Home/End and Enter (native). The `onKeyDown` handler sits on the list, so j/k only work while focus is in the list (see C).
- Esc returns focus to the opened row, or falls back to the list or search. Delete moves focus to the next row. Load-more moves focus to the first new row.
- `aria-current` marks the opened row. Add a visible focus ring separate from the selected style.

## C. Single-character shortcuts (WCAG 2.1.4)

- **The rule (Level A).** For shortcuts made only of letter, punctuation, number or symbol keys, at least one must hold: a mechanism to **turn off**, a way to **remap** to include a non-printable key, or the shortcut is **active only on focus** [8]. `?` (Shift+/) still counts as a character shortcut, and so do sequences [8]. Listbox-style keys that only work while the component is focused pass [8].
- **What this means for finny.** j/k pass if they live in the list's own `onKeyDown`. Enter, Esc and the arrow keys are non-printable and outside 2.1.4. `/`, `e` and `?` are global document listeners, so they **need a turn-off setting** (or a remap). GitHub offers a setting to disable character-key shortcuts while keeping modifier shortcuts [20]. Gmail ships its shortcuts behind a setting the user must turn on [21]. Linear documents j/k and arrows for list navigation [22]. Its `?` binding is **unverified**.
- **Guards** for document-level handlers. Ignore the event when:
  - `e.defaultPrevented`
  - `e.isComposing || e.keyCode === 229`. MDN notes `isComposing` can be false on the first and last composition keydown [23]. React's synthetic event does not document `isComposing`, so read `e.nativeEvent.isComposing` or use a native `document` listener [24].
  - `e.ctrlKey || e.metaKey || e.altKey`, but allow Shift for `?`
  - the target is `input, textarea, select, [contenteditable]` or `isContentEditable`
  - a modal is open

  Match on `e.key` (the character), not `e.code`.
- **Firefox `/` Quick Find.** There is no Mozilla doc on this. Community and support threads say page scripts receive the key first and that `preventDefault()` stops Quick Find [25][26]. **(Unverified from a primary source.)** Call `preventDefault()` on `/` anyway, so the slash is not typed into the newly focused search box.
- **Help dialog (`?`).** Follow the APG modal dialog pattern: Tab is trapped, Esc closes, focus returns to the element that opened it, and the dialog has `aria-labelledby` pointing at its title [27]. Native `<dialog>` with `showModal()` makes the page inert and closes on Esc. Its initial focus goes to the first focusable element or the `autofocus` element [28]. MDN does not cover focus restoration, so store `document.activeElement` and restore it yourself. Use `aria-keyshortcuts` on the search box (`/`) and description field (`e`). It describes physical keys, for example `aria-keyshortcuts="/"` [1].

### Recommendation for finny-web
- Scope j/k to the focused list (passes 2.1.4 through the focus option).
- **Add a "Single-key shortcuts" on/off toggle** (default on, persisted in a zustand store such as `theme.ts`) that gates `/`, `e` and `?`, and mention it in the `?` dialog. Without it those three fail 2.1.4.
- One `useGlobalShortcuts` hook with the guards above, plus a `<dialog>` help overlay that restores focus.

## D. Testing

- Use `user-event` `keyboard()` with bracketed key names. `{Shift>}…{/Shift}` holds modifiers, and `{{`/`[[` escape literal braces and brackets [29]. Type `/`, `j` and `?` as plain characters. Use `{ArrowDown}`, `{Enter}`, `{Escape}` for named keys (named-key examples are **unverified on that page**, but they are `KeyboardEvent.key` names). Assert with jest-dom `toHaveFocus()` and `toHaveAttribute('aria-current','true')`.
- Test cases: j/k do nothing while focus is in the search input. `/` focuses search and the field stays empty. Esc returns focus to the row. The toast text appears inside `getByRole('status')`, the container existed before the toast, and the toast is gone after `vi.advanceTimersByTime(4000)` but not while hovered. Test IME by dispatching a `KeyboardEvent` with `isComposing: true`.
- jsdom does no layout and returns zeros [30]. `scrollIntoView` is commonly missing in jsdom, so stub it in `src/test/setup.ts` **(unverified, not in the jsdom README)**. axe-core finds about 57% of WCAG issues automatically and has limited jsdom support [31]. It cannot check live-region timing, focus return or 2.1.4, so those need the explicit tests above plus a manual screen-reader pass.

### Recommendation for finny-web
- Write behaviour tests with user-event and fake timers for toasts. Optionally run axe in jsdom for static ARIA errors. Do a manual VoiceOver/NVDA check that "Saved" is spoken once.

## Sources
1. WAI-ARIA 1.2 (status, alert, aria-current, aria-keyshortcuts): https://www.w3.org/TR/wai-aria-1.2/
2. Understanding SC 4.1.3 Status Messages: https://www.w3.org/WAI/WCAG22/Understanding/status-messages.html
3. MDN, ARIA live regions: https://developer.mozilla.org/en-US/docs/Web/Accessibility/ARIA/Guides/Live_regions
4. Understanding SC 2.2.1 Timing Adjustable: https://www.w3.org/WAI/WCAG22/Understanding/timing-adjustable.html
5. APG Alert pattern: https://www.w3.org/WAI/ARIA/apg/patterns/alert/
6. Understanding SC 1.4.13: https://www.w3.org/WAI/WCAG22/Understanding/content-on-hover-or-focus.html
7. Understanding SC 2.4.11 Focus Not Obscured (Minimum): https://www.w3.org/WAI/WCAG22/Understanding/focus-not-obscured-minimum.html
8. Understanding SC 2.1.4 Character Key Shortcuts: https://www.w3.org/WAI/WCAG22/Understanding/character-key-shortcuts.html
9. Radix UI Toast docs: https://www.radix-ui.com/primitives/docs/components/toast
10. react-hot-toast `toast.ts`: https://github.com/timolins/react-hot-toast/blob/main/src/core/toast.ts
11. Sonner `index.tsx`: https://github.com/emilkowalski/sonner/blob/main/src/index.tsx
12. react-hot-toast `store.ts`: https://github.com/timolins/react-hot-toast/blob/main/src/core/store.ts
13. React Aria useToast: https://react-aria.adobe.com/Toast/useToast
14. Tailwind CSS states (motion-safe/motion-reduce): https://tailwindcss.com/docs/hover-focus-and-other-states
15. TanStack Query v5 Mutations guide: https://tanstack.com/query/v5/docs/framework/react/guides/mutations
16. APG Listbox pattern: https://www.w3.org/WAI/ARIA/apg/patterns/listbox/
17. APG Grid pattern: https://www.w3.org/WAI/ARIA/apg/patterns/grid/
18. APG Developing a Keyboard Interface: https://www.w3.org/WAI/ARIA/apg/practices/keyboard-interface/
19. Understanding SC 2.4.3 Focus Order: https://www.w3.org/WAI/WCAG22/Understanding/focus-order.html
20. GitHub Docs, Keyboard shortcuts: https://docs.github.com/en/get-started/accessibility/keyboard-shortcuts
21. Gmail Help, keyboard shortcuts: https://support.google.com/mail/answer/6594
22. Linear Docs, Issues: https://linear.app/docs/creating-issues
23. MDN keydown event (IME note): https://developer.mozilla.org/en-US/docs/Web/API/Element/keydown_event and https://developer.mozilla.org/en-US/docs/Web/API/KeyboardEvent/isComposing
24. React DOM common components (KeyboardEvent props): https://react.dev/reference/react-dom/components/common
25. Mozilla Connect, "/" opening Quick Find (secondary): https://connect.mozilla.org/t5/discussions/change-slash-key-opening-quick-find/td-p/55656
26. Mozilla Bugzilla 276295 (secondary): https://bugzilla.mozilla.org/show_bug.cgi?id=276295
27. APG Dialog (Modal) pattern: https://www.w3.org/WAI/ARIA/apg/patterns/dialog-modal/
28. MDN `<dialog>`: https://developer.mozilla.org/en-US/docs/Web/HTML/Reference/Elements/dialog
29. Testing Library user-event keyboard: https://testing-library.com/docs/user-event/keyboard
30. jsdom README, unimplemented parts: https://github.com/jsdom/jsdom#unimplemented-parts-of-the-web-platform
31. axe-core README: https://github.com/dequelabs/axe-core
