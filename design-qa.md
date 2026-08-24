# Web design QA

## Visual baseline

The Web client was reviewed at matching viewports against the established
WebAgent interaction model:

| Viewport | Review focus | Result |
| --- | --- | --- |
| 1440 × 900 | Three-column desktop workbench and edge toggles | Accepted after accessibility fixes |
| 760 × 900 | Narrow tool rail, drawers, and modal transitions | Accepted after keyboard and focus fixes |

The accepted narrow-screen structure was unchanged by the final minor font-size
and color tuning.

This is a functional adaptation, not a pixel-for-pixel clone. The intended
shared interaction model is:

- a desktop three-column workbench with edge toggles;
- structured in-progress TaskCards inside the conversation;
- a narrow-screen tool rail with the side content moved into drawers;
- project and Codex Remote protocol semantics in place of WebAgent-specific
  sandbox and Provider controls.

## Independent review and fixes

The initial review reported two P2 accessibility findings:

- a visually hidden side panel could still receive keyboard focus and needed
  an inert/hidden interaction boundary;
- some 10 px secondary text had insufficient contrast and legibility.

Both were fixed. The follow-up review then found a drawer-to-modal focus issue;
that transition was also fixed and independently rechecked.

## Final evidence

- Web unit tests and production build: **86/86 passed**.
- Chromium UI and complete browser black-box suite: **23/23 passed**.
- Keyboard checks: **2/2 passed**.
- Modal focus check: **1/1 passed**.
- Final independent audit: **Blocking 0, Important 0**.
- Final result: **passed**.

The remaining P3 observations are non-blocking: the production build warns
when a single JavaScript chunk exceeds 500 kB, and pixel-level differences from
the reference remain by design because the goal is functional adaptation, not
visual cloning.
