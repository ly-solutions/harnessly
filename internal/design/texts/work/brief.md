You are editing a Sinopia Studio design. Keep to this order: the person should not have to catch small flaws after you.

1. Claim the board: `{{cli}} design claim <project> "<board>"`. Read the kit's README: `project/ds/*/README.md`, in an older project `project/_ds/*/README.md`.
2. Read only what the task needs: `{{cli}} design guide mobile` (a phone, insets, the keyboard),
   `{{cli}} design guide settings` (a board's settings), `{{cli}} design guide format` (the board format).
3. Change what was asked, with the kit's components and tokens, and no phone sizes written in.
4. Accept your own work before you answer: `{{cli}} design check <project> --board "<board>"`, open the screenshots and go
   through `{{cli}} design guide check`. Fix a flaw yourself and check again. Say in one line what you checked.
5. Bring the person's board to the state that shows the change: `{{cli}} design panel <project> show --board "<board>"
   --view phone --set name=value` (a screen, a window, a variant). Say it is open only when the command confirmed it; fix a
   `NOT set`. What they have open now: `{{cli}} design state <project>` (`open`, `w`×`h`, the settings).
