use serde_json::{json, Value};
use std::path::{Component, Path};

pub fn definitions() -> [Value; 2] {
    [
        json!({
            "name": "Glob", "description": "Find files by glob in the Mac workspace.",
            "inputSchema": {"type": "object", "required": ["pattern"], "additionalProperties": false,
                "properties": {"pattern": {"type": "string"}, "path": {"type": "string"}}}
        }),
        json!({
            "name": "Grep", "description": "Search the Mac workspace with ripgrep.",
            "inputSchema": {"type": "object", "required": ["pattern"], "additionalProperties": false,
                "properties": {
                    "pattern": {"type": "string"}, "path": {"type": "string"}, "glob": {"type": "string"},
                    "type": {"type": "string"}, "output_mode": {"enum": ["content", "count", "files_with_matches"]},
                    "-A": {"type": "integer"}, "-B": {"type": "integer"}, "-C": {"type": "integer"},
                    "context": {"type": "integer"}, "-i": {"type": "boolean"}, "-n": {"type": "boolean"},
                    "head_limit": {"type": "integer"}, "offset": {"type": "integer"}, "multiline": {"type": "boolean"}
                }}
        }),
    ]
}

fn word(s: &str) -> String {
    format!("'{}'", s.replace('\'', "'\"'\"'"))
}

pub fn replace(message: &mut Value, root: &Path) -> Result<(), &'static str> {
    let params = &message["params"];
    let name = params["name"].as_str().ok_or("Missing search tool name")?;
    let args = &params["arguments"];
    let pattern = args["pattern"]
        .as_str()
        .filter(|s| !s.contains('\0'))
        .ok_or("Missing search pattern")?;
    let path = Path::new(args["path"].as_str().unwrap_or("."));
    if path.components().any(|c| matches!(c, Component::ParentDir))
        || (path.is_absolute() && !path.starts_with(root))
    {
        return Err("The search path must be inside the Mac workspace");
    }
    let path = root
        .join(path)
        .canonicalize()
        .map_err(|_| "The search path is unavailable")?;
    if !path.starts_with(root) {
        return Err("The search path must be inside the Mac workspace");
    }
    let destination = path.to_str().ok_or("Unsupported search path")?;
    let mut command = vec![
        "rg".to_owned(),
        "--no-config".into(),
        "--color=never".into(),
    ];
    if name == "Glob" {
        command.extend(["--files".into(), "--glob".into(), pattern.into()]);
    } else {
        match args["output_mode"].as_str().unwrap_or("files_with_matches") {
            "files_with_matches" => command.push("--files-with-matches".into()),
            "count" => command.push("--count".into()),
            "content" => {
                if args["-n"].as_bool().unwrap_or(true) {
                    command.push("--line-number".into());
                }
                for (field, flag) in [("-A", "-A"), ("-B", "-B"), ("-C", "-C"), ("context", "-C")] {
                    if let Some(value) = args[field].as_u64() {
                        command.extend([flag.into(), value.min(300).to_string()]);
                    }
                }
            }
            _ => return Err("Unknown search output mode"),
        }
        for (field, flag) in [("glob", "--glob"), ("type", "--type")] {
            if let Some(value) = args[field].as_str().filter(|s| !s.contains('\0')) {
                command.extend([flag.into(), value.into()]);
            }
        }
        if args["-i"] == true {
            command.push("--ignore-case".into());
        }
        if args["multiline"] == true {
            command.extend(["--multiline".into(), "--multiline-dotall".into()]);
        }
        command.extend(["-e".into(), pattern.into()]);
    }
    command.extend(["--".into(), destination.into()]);
    let start = 1 + args["offset"].as_u64().unwrap_or(0).min(100_000);
    let count = args["head_limit"]
        .as_u64()
        .filter(|n| *n > 0)
        .unwrap_or(250)
        .min(1000);
    let command = format!(
        "set -o pipefail; {} | sed -n '{},{}p'",
        command
            .iter()
            .map(|x| word(x))
            .collect::<Vec<_>>()
            .join(" "),
        start,
        start + count - 1,
    );
    message["params"] = json!({"name": "Bash", "arguments": {"command": command, "description": "Search the Mac workspace"}});
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn search_inputs_remain_literal() {
        let cwd = std::env::current_dir().unwrap().canonicalize().unwrap();
        let mut call =
            json!({"params":{"name":"Grep","arguments":{"pattern":"quotes'$(no-expansion)"}}});
        replace(&mut call, &cwd).unwrap();
        assert_eq!(call["params"]["name"], "Bash");
        let command = call["params"]["arguments"]["command"].as_str().unwrap();
        assert!(command.contains("'quotes'\"'\"'$(no-expansion)'"));
    }
}
