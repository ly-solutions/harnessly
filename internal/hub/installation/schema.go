package installation

// Schema is the document's JSON Schema, made of the tables the parser reads it by. Editors and agents take it to
// complete and check a document while it is written; `hub config check` stays the judge.
func Schema() map[string]any {
	props := map[string]any{"schemaVersion": map[string]any{"const": SchemaVersion, "description": "The version of the document's format."}}
	for _, s := range sections {
		props[s.name] = s.field.schema()
	}
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema", "title": "harnessly installation document",
		"type": "object", "additionalProperties": false, "required": []string{"schemaVersion"}, "properties": props,
	}
}

func (f *field) schema() map[string]any {
	out := map[string]any{}
	switch f.kind {
	case kindObject:
		props := map[string]any{}
		for name, p := range f.props {
			props[name] = p.schema()
		}
		out["type"], out["additionalProperties"], out["properties"] = "object", false, props
		if len(f.required) > 0 {
			out["required"] = f.required
		}
		if f.short != "" {
			out = map[string]any{"oneOf": []any{f.props[f.short].schema(), out}}
		}
	case kindMap:
		names := map[string]any{}
		for _, n := range f.known {
			names[n] = f.item.schema()
		}
		out["type"], out["properties"], out["additionalProperties"] = "object", names, f.item.schema()
	case kindOnOff:
		out["enum"] = []any{"on", "off", true, false}
	case kindEnum:
		var values []any
		for _, v := range f.values {
			switch values = append(values, v); v {
			case "on":
				values = append(values, true)
			case "off":
				values = append(values, false)
			}
		}
		out["enum"] = values
	case kindInt:
		out["type"], out["minimum"], out["maximum"] = "integer", f.min, f.max
	case kindNumber:
		out["type"], out["minimum"], out["maximum"] = "number", f.min, f.max
	case kindString:
		out["type"] = "string"
		if f.pattern != "" {
			out["pattern"] = f.pattern
		}
	case kindScript:
		out["type"], out["minLength"], out["maxLength"] = "string", 1, f.max
	case kindText:
		one := map[string]any{"type": "string", "minLength": 1, "maxLength": f.max}
		out["oneOf"] = []any{one, map[string]any{"type": "object", "additionalProperties": false, "minProperties": 1,
			"properties": map[string]any{"en": one, "ru": one}}}
	case kindList:
		out["type"], out["maxItems"], out["items"] = "array", f.max, f.item.schema()
	}
	if f.doc != "" {
		out["description"] = f.doc
	}
	if f.def != nil {
		out["default"] = f.def
	}
	return out
}
