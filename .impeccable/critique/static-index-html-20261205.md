# Critique: static/index.html
Target: /workspace/musictwin/static/index.html
Date: 2026-12-05
Method: dual-agent (A: sa-0-7d8df917 · B: sa-1-0f9c74f5)

## Design Health Score

| # | Heuristic | Score | Key Issue |
|---|-----------|-------|-----------|
| 1 | Visibility of System Status | 3 | F1/F3 |
| 2 | Match System / Real World | 3 | F5/F6 |
| 3 | User Control and Freedom | 2 | F7/F8 |
| 4 | Consistency and Standards | 3 | F12/F13 |
| 5 | Error Prevention | 2 | F14/F15 |
| 6 | Recognition Rather Than Recall | 3 | F19/F20 |
| 7 | Flexibility and Efficiency | 1 | F21/F22/F23 |
| 8 | Aesthetic and Minimalist Design | 3 | F26/F27 |
| 9 | Error Recovery | 2 | F28/F29/F31 |
| 10 | Help and Documentation | 1 | F32/F34 |
| **Total** | | **23/40** | Acceptable |

## Priority Issues

- [F7+F29 · P1] Token entry stores bad tokens silently — probe before storing
- [F8 · P1] Forced editor exit after new-profile creation — stay in editor, show token modal after all calls complete
- [F14 · P1] Masked token entry (type=password) blocks paste verification — use type=text monospace
- [F21+F22+F23 · P2] No keyboard path for any primary action — tabindex, Escape, Ctrl+S, bulk sync
- [B-C1 · P1] btn-primary contrast 3.99:1 fails WCAG AA — darken accent to ~#6355d4

## All Findings

| ID | P | H | Where | What | Fix |
|----|---|---|-------|------|-----|
| F1 | P2 | 1 | New profile save | Token modal fires mid-save; state ambiguous | Show after all API calls; include success state inside modal |
| F2 | P2 | 1 | Matches view | No last-computed timestamp | Add "Last recomputed: [time]" label |
| F3 | P2 | 1 | Boot/Discover | No loading state; blank main | Add skeleton/spinner before render() |
| F4 | P3 | 2 | Handle field | "Handle" is ambiguous | Rename to "Username" |
| F5 | P3 | 2 | Match cards | × reads as multiplication | Replace with ↔ |
| F6 | P1 | 2 | Privacy Federation row | "Federated network" undefined | Add inline explanation or hide behind advanced toggle |
| F7 | P1 | 3 | Token prompt | Bad tokens stored unverified | Probe with API call before storing |
| F8 | P1 | 3 | New profile save | Forced exit from editor | Stay in editor after create; token modal after all calls |
| F9 | P2 | 3 | Nav router | Unsaved changes lost silently on tab switch | Warn before navigating away from dirty form |
| F10 | P2 | 3 | Forget token | No undo; native confirm | Custom styled modal |
| F11 | P3 | 4 | Nav vs. back | Same outcome, different patterns | Unify dirty-check path |
| F12 | P3 | 4 | Recompute button | ⚙ glyph mixed with emoji | Replace with 🔄 |
| F13 | P2 | 4 | Profile list | Dual click targets on row | role=button + tabindex on row; remove redundant inner span |
| F14 | P1 | 5 | Token entry | type=password on a hex paste field | type=text monospace |
| F15 | P1 | 5 | Delete profile | window.confirm() for irreversible action | Custom modal; type handle to confirm |
| F16 | P2 | 5 | Source URL fields | No inline URL validation | Validate on blur |
| F17 | P2 | 5 | Jellyfin User ID | Accepts any text; no UUID hint | Show UUID format example; validate on blur |
| F18 | P2 | 6 | Discover/Matches | Top-6 vs all-matches distinction not communicated | Add "(top 6)" or "See all →" |
| F19 | P2 | 6 | Vis-pills | 🔗 not intuitively "matches-only" | Use 👥 or drop emoji |
| F20 | P1 | 6 | Post-save state | Save ≠ sync not communicated; badges stale | Prompt "Sync now?" after save |
| F21 | P2 | 7 | Entire UI | No keyboard shortcuts | Ctrl+S save; document in ? tooltip |
| F22 | P2 | 7 | All modals | No Escape key | Add global keydown Escape listener |
| F23 | P2 | 7 | Profiles view | No bulk sync | Add "Sync all owned" button |
| F24 | P3 | 7 | Matches | Manual recompute only | Show last-computed; optionally auto after sync |
| F25 | P3 | 8 | Sources section | 3 consecutive info-boxes | Consolidate into one |
| F26 | P2 | 8 | Discover info-box | Permanent onboarding banner | Make dismissible with localStorage flag |
| F27 | P3 | 8 | Privacy card | 10 rows dominate layout | Collapse to 3 defaults + "Advanced" accordion |
| F28 | P1 | 9 | Sync errors | 3.5s toast only error surface | Inline error state on sync button area |
| F29 | P1 | 9 | Token prompt | Wrong token stored silently | See F7 |
| F30 | P2 | 9 | Toasts | Error vs success by color only | Add ✓ / ✗ icon or "Error:" prefix |
| F31 | P2 | 9 | Sync partial | Dual toasts overwrite; success lost | Compose single toast |
| F32 | P2 | 10 | Entire UI | No help system | ? icon in header; inline help modal |
| F33 | P2 | 10 | Jellyfin User ID | Insufficient hint | Screenshot-link or UUID example |
| F34 | P2 | 10 | Federation row | "Federated network" undefined | Explain or remove until documented |
| F35 | P3 | 10 | Token model | Security model unexplained | One-line explainer near token modal |
| B-C1 | P1 | 8 | btn-primary | Contrast 3.99:1 fails WCAG AA | Darken to #6355d4 |
| B-C3 | P2 | 8 | Muted text | #8888aa on #24243a = 4.43:1, fails at 0.7rem | Lighten to #9999bb |
| B-A1 | P1 | 7 | Modals | No role=dialog, no aria-modal | Add ARIA dialog semantics |
| B-A2 | P1 | 1 | Toast | No aria-live; screen readers silent | Add aria-live=polite to #toast |
| B-A3 | P2 | 4 | Nav | No aria-current=page on active button | Add aria-current |
| B-K1 | P1 | 7 | Profile list | div rows not keyboard-reachable | tabindex=0 + role=button |
| B-L1 | P1 | 7 | Profile editor | 13 labels without for= | Add for= to all labels |
