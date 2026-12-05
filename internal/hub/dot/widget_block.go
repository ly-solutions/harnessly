package dot

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

// ErrWidgetBlock is what a refused catalog block answers with: the W1xx codes and the path of each wrong field,
// so the agent that reported it can fix the block and report again.
type ErrWidgetBlock struct{ Findings []widgetcatalog.Error }

func (e *ErrWidgetBlock) Error() string {
	return "result block refused:\n" + widgetcatalog.Format(e.Findings)
}

// resultFromBlock turns a checked catalog block {type, version, props} into the flat Result the feed stores and
// renders: the old messages and the new blocks share one shape, so nothing stored has to migrate.
func resultFromBlock(obj map[string]any) (*Result, error) {
	if findings := widgetcatalog.Check(obj); len(findings) > 0 {
		return nil, &ErrWidgetBlock{findings}
	}
	block, _ := widgetcatalog.Lookup(obj["type"].(string))
	if block.LegacyKind == "tree" {
		// A block of the second wave has no flat kind of the feed: it is stored as the tree it expands into.
		raw, err := json.Marshal(widgetcatalog.Expand(obj))
		if err != nil {
			return nil, err
		}
		var tree map[string]any
		if err := json.Unmarshal(raw, &tree); err != nil {
			return nil, err
		}
		res, err := resultFromWidget(tree)
		if err == nil && res.Title == "" {
			if props, ok := obj["props"].(map[string]any); ok {
				res.Title, _ = props["title"].(string)
			}
		}
		return res, err
	}
	flat := map[string]any{"kind": block.LegacyKind}
	for k, v := range obj["props"].(map[string]any) {
		flat[k] = v
	}
	raw, err := json.Marshal(flat)
	if err != nil {
		return nil, err
	}
	result := decodeResult(string(raw))
	if result == nil {
		return nil, errors.New("result block does not fit the feed")
	}
	if tree, err := json.Marshal(widgetcatalog.Expand(obj)); err == nil {
		result.Tree = tree
	}
	return result, nil
}

// resultFromWidget takes either form of the new --result: a catalog block, or a tree of primitives whose root is a
// card. A tree is stored as kind "tree" with its blocks expanded, so the feed draws only primitives.
func resultFromWidget(obj map[string]any) (*Result, error) {
	if !widgetcatalog.IsTree(obj) {
		return resultFromBlock(obj)
	}
	if findings := widgetcatalog.CheckTree(obj); len(findings) > 0 {
		return nil, &ErrWidgetBlock{findings}
	}
	tree, err := json.Marshal(widgetcatalog.Expand(obj))
	if err != nil {
		return nil, err
	}
	if len(tree) > widgetcatalog.MaxTreeBytes {
		return nil, &ErrWidgetBlock{[]widgetcatalog.Error{{Code: widgetcatalog.CodeTree, Msg: "widget is too big after its blocks expand"}}}
	}
	title := ""
	if props, ok := obj["props"].(map[string]any); ok {
		title, _ = props["title"].(string)
	}
	return &Result{Kind: "tree", Title: clip(strings.TrimSpace(title), 240), Tree: tree}, nil
}

// checkReportArtifacts refuses a report whose dot_result is a catalog block outside the schema. A flat result
// with kind is the old form and passes as before.
func checkReportArtifacts(artifacts []map[string]any) error {
	for _, a := range artifacts {
		if !strings.EqualFold(strField(a, "kind"), "dot_result") {
			continue
		}
		if obj, ok := a["result"].(map[string]any); ok && widgetcatalog.IsWidget(obj) {
			if _, err := resultFromWidget(obj); err != nil {
				return err
			}
		}
	}
	return nil
}
