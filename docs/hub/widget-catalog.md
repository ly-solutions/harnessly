# Widget catalog v1

The result of a Dot run is a block `{"type": T, "version": 1, "props": {...}}`. The registry of the types is one JSON
file per type in `internal/widgetcatalog/registry/`: the props schema with limits and tones, the fixtures of its
states (for the gallery and the tests) and the hint for the model.

First wave: `ticket`, `issue`, `deal`, `mr`, `doc-digest`, `draft-message`, `metric`, `watch`, `choice`, `alert`,
`file`, `image`. `tone` is `neutral`, `ok`, `warn`, `danger` or `info`.

## Generation

`go run ./tools/widgetgen` writes `internal/widgetcatalog/catalog_gen.go` (typed props and the table of types) and
`web/app/next/features/dot/widget-catalog.gen.ts` (the props and the `TDotWidgetBlock` union). A test fails when they
are stale. Add a type by adding its file to the registry and running the generator.

## The W1xx check

`harnessly dot report --result` checks the block before sending, and the hub checks it again when the report arrives;
a refused block answers with one line per finding, `CODE path: what`, and the agent fixes it and reports again.

| Code | Meaning |
| --- | --- |
| W100 | not `{type, version, props}`, or over 16 KiB |
| W101 | the type is not in the catalog |
| W102 | the version is not served |
| W103 | a field the schema does not have (it used to be dropped silently) |
| W104 | a required field is missing |
| W105 | a field of the wrong JSON type |
| W106 | over the limit of length, items or range |
| W107 | a value outside the list (tone) |
| W108 | not an HTTPS address, or one with credentials |

## Compatibility

A valid block is stored as the feed's flat result (`legacyKind` in the registry), so messages already in the feed and
the old flat `--result` with `kind` render as before and nothing migrates. `file` and `image` are the new kinds.
