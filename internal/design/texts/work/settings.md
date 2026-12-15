# A board's settings: check every one

After you declare or change `data-props`, check that the setting changes the board and does not only stand in the list.

- A number is `"editor": "range"` (with `min`, `max`, `step`) or `"number"`, and its `default` is a number: `12`, not `"12"`.
  A fractional range needs a fractional `step`. A list's `default` and `options` are of one type.
- Read every prop in `renderVals()` from `this.props` at each draw. Do not copy it into `state` or a class field: the copy
  does not follow the setting. A number in a style carries its unit: `${gap}px`.
- Go through all of them: `{{cli}} design panel <id> show --board "<board>" --set name=value`, then
  `{{cli}} design state <id>`: the value must match. Give a number its least, its most and a middle one, then its default.
- Check them together: change one, press something on the board, change another; the first must stay. When one does not hold,
  fix it and check again; say in your answer which settings you checked.
