# Accepting a board before you answer

How much to check:
- A small edit (a text, a color, one block's spacing): points 1–3 on one screenshot.
- A new board or a reworked screen: the whole list.
- A large design (three boards or more, or a whole new flow): the whole list and a fresh look, see below.

Checks and the hub run boards in an opaque sandbox. Check storage access and nested frames there too. Local rendering alone does not confirm guest access.

How: `{{cli}} design check <project> --board "<board>"`. Open every picture of `screenshot` and `tiles` with Read
(`tiles` show the page below the first screen). A picture is one state: open the others yourself by the defaults in
`data-props` or with `{{cli}} design panel <project> show --board "<board>" --set name=value`.

Answer each point for yourself: yes, fixed, or does not apply.
1. The request. Read the person's message again: every wish is done and you can point at it.
2. Soundness. No errors, failed requests, empty places, `undefined`, `{{` or broken pictures.
3. Overlaps. Nothing overlaps, is cut off or sticks out, no sideways scroll, nothing sticky covers the text.
4. Alignment. Edges and gaps match, neighbouring buttons are one height, icons are centred, one step between blocks.
5. Text. A long title, a large price and an empty field do not break a block; no orphan words or stray wraps.
6. A 390px phone. The main button is in sight and in reach; nothing hides under the browser's bar or the keyboard.
7. States. Loading, empty, error, an open menu and dialog: you saw each in a picture.
8. Presses. Buttons and links do what they promise; hover and the chosen item are visible.
9. Unity. The kit's components and tokens, as on the neighbouring boards; readable in light and dark when there are both.
10. A fresh look. Look as a person would for the first time: what is odd or unfinished? Fix that.

After a fix check only the changed boards again. Two rounds are usually enough; name to the person what is left.

A fresh look at a large design: one subagent on a cheap model (in Claude Code `model: "sonnet"`). Give it the person's
request, the pictures' paths and points 3–10; it neither reads nor edits code. It answers in at most ten lines: "board,
place, what is wrong". Check its remarks yourself. Do not call one for a small edit.
