// Plain source, no package install. Only the operator's build process runs
// this code. The browser and the hub consume the resulting JSON, never JS.
import { resolve } from 'node:path';
import { pathToFileURL } from 'node:url';

const slots = ['workspace.unavailable', 'machines.empty', 'machines.needsTrust', 'machines.blocked', 'machines.offline'];

function message(messages, id) {
  if (!slots.includes(id)) throw new Error('Unsupported workspace slot: ' + id);
  return messages[id] ??= {};
}
function line(value, max) {
  if (typeof value !== 'string' || !value.trim() || [...value].length > max) throw new Error('Expected non-empty text of up to ' + max + ' characters');
  return value.trim();
}
function context(messages) {
  return {
    version: 1,
    has: id => slots.includes(id),
    text: {
      override(key, value) {
        const [id, field] = split(key);
        if (!['title', 'description'].includes(field)) throw new Error('Unknown text field: ' + field);
        message(messages, id)[field] = line(value, field === 'title' ? 120 : 1600);
      },
    },
    slots: {
      register(key, action) {
        const [id, field] = split(key);
        if (field !== 'actions' || action?.type !== 'link') throw new Error('Only link actions are supported in v1');
        const href = line(action.href, 2048);
        const url = new URL(href);
        if (Buffer.byteLength(href)>2048 || !/^https:\/\/[^/]/i.test(href) || /[\s\\]/.test(href) || url.protocol !== 'https:' || url.username || url.password)
          throw new Error('Use an absolute HTTPS link without credentials');
        const actions = message(messages, id).actions ??= [];
        if (actions.length === 2) throw new Error('At most two additional links per state');
        actions.push({ label: line(action.label, 48), href });
      },
    },
  };
}

function split(key) {
  const pos = key.lastIndexOf('.');
  return [key.slice(0, pos), key.slice(pos + 1)];
}

export async function compile(activate) {
  const messages = {};
  const rules = [];
  const api = {
    ...context(messages),
    when({locale}, configure) {
      if (!/^[a-z]{2,3}(-[a-zA-Z0-9]{2,8})*$/.test(locale) || rules.length >= 32) throw new Error('Invalid locale or too many rules');
      const rule = {locale, messages:{}};
      rules.push(rule);
      configure(context(rule.messages));
    },
  };
  await activate(api);
  const output = JSON.stringify({schemaVersion:1, messages, ...(rules.length ? {rules} : {})}, null, 2) + '\n';
  if (Buffer.byteLength(output) > 65536) throw new Error('Manifest exceeds 64 KiB');
  return output;
}
if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  if (!process.argv[2]) throw new Error('Usage: node tools/workspace-ui/v1.mjs <trusted-local-file.mjs>');
  const extension = await import(pathToFileURL(resolve(process.argv[2])));
  process.stdout.write(await compile(extension.default));
}
