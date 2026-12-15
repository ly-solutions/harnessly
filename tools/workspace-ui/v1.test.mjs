import { test } from 'node:test';
import assert from 'node:assert/strict';
import {compile} from './v1.mjs';

test('v1 source contract', async () => {
  const output = await compile(api => {
    assert.equal(api.version,1);
    assert.ok(api.has('machines.empty'));
    api.text.override('machines.empty.title','Connect');
    api.when({locale:'ru'}, ru => ru.text.override('machines.empty.title','Подключиться'));
  });
  const doc = JSON.parse(output);
  assert.equal(doc.messages['machines.empty'].title,'Connect');
  assert.equal(doc.rules[0].messages['machines.empty'].title,'Подключиться');
  await assert.rejects(compile(api=>api.slots.register('machines.empty.actions',{type:'link',label:'Open',href:'http://example.org'})));
  await assert.rejects(compile(api=>api.text.override('other.title','unknown')));
});
