#!/usr/bin/env node
import { readFileSync, writeFileSync } from 'node:fs';

const path = 'native/bridge/agent-xpc.schema.json';
const read = (file) => readFileSync(new URL('../' + file, import.meta.url), 'utf8');
const schema = JSON.parse(read(path));
const xpc = schema['x-xpc'];
const heading = '// Generated from ' + path + ' by tools/native-agent-xpc.mjs.\n';
const binding = (ref) => ref.replace('#/$defs/', '');
const pascal = (name) => name.split('_').map((part) => part[0].toUpperCase() + part.slice(1)).join('');
const snake = (name) => name.replace(/[A-Z]/g, (c) => '_' + c.toLowerCase());
const rustType = (spec, field) => {
  if (spec.$ref) return binding(spec.$ref);
  if (spec.type === 'array') {
    const item = rustType(spec.items, '');
    return item && `Vec<${item}>`;
  }
  return {
    string: 'String',
    integer: field === 'version' ? 'u32' : 'u64',
    object: 'serde_json::Map<String, serde_json::Value>',
  }[spec.type];
};

let rust = heading + '\nuse serde::{Deserialize, Serialize};\n';
rust += `\npub const VERSION: u32 = ${xpc.version};\n`;
for (const [name, definition] of Object.entries(schema.$defs)) {
  rust += '\n#[derive(Clone, Debug, Deserialize, PartialEq, Serialize)]\n';
  if (definition.enum) {
    rust += `#[serde(rename_all = "snake_case")]\npub enum ${name} {\n`;
    for (const value of definition.enum) {
      if (value !== snake(pascal(value)).slice(1)) rust += `    #[serde(rename = "${value}")]\n`;
      rust += `    ${pascal(value)},\n`;
    }
  } else if (definition.oneOf) {
    rust += `#[serde(untagged)]\npub enum ${name} {\n`;
    for (const variant of definition.oneOf) {
      const type = binding(variant.$ref);
      rust += `    ${type}(${type}),\n`;
    }
  } else {
    rust += `#[serde(rename_all = "camelCase", deny_unknown_fields)]\npub struct ${name} {\n`;
    for (const [field, spec] of Object.entries(definition.properties)) {
      const nullableRef = spec.anyOf?.length === 2 && spec.anyOf[1].type === 'null' && spec.anyOf[0].$ref;
      let type = rustType(nullableRef ? { $ref: nullableRef } : spec, field);
      if (!type) throw new Error(`Unsupported field ${name}.${field}`);
      if (nullableRef || !definition.required.includes(field)) type = `Option<${type}>`;
      rust += `    pub ${snake(field)}: ${type},\n`;
    }
  }
  rust += '}\n';
}

let header = heading + '\n#import <Foundation/Foundation.h>\n\nNS_ASSUME_NONNULL_BEGIN\n\n';
header += `static const uint32_t HLAgentXPCVersion = ${xpc.version};\n`;
header += `static NSString *const HLAgentMachService = @"${xpc.machService}";\n`;
header += `static NSString *const HLDesktopIdentifier = @"${xpc.appIdentifier}";\n`;
header += `static NSString *const HLAgentBackgroundArgument = @"${xpc.backgroundArgument}";\n\n`;
for (const [name, selectors] of Object.entries(xpc.interfaces)) {
  header += `@protocol ${name}\n${selectors.join('\n')}\n@end\n\n`;
}
header += 'NS_ASSUME_NONNULL_END\n';

for (const [file, contents] of [
  ['native/bridge/agent_xpc.gen.rs', rust],
  ['native/bridge/AgentXPC.gen.h', header],
]) {
  if (process.argv.includes('--write')) {
    writeFileSync(new URL('../' + file, import.meta.url), contents);
  } else if (read(file) !== contents) {
    console.error(`${file} differs. Run node tools/native-agent-xpc.mjs --write.`);
    process.exitCode = 1;
  }
}
