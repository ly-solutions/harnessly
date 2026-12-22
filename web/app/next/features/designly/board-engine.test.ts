// @vitest-environment jsdom
// The board engine the runtime ships (internal/design/ownengine/support.js), drawn with the React it is served with.
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { afterEach, beforeAll, expect, it, vi } from 'vitest';

const DESIGN = resolve(import.meta.dirname, '../../../../../internal/design');
const run = (file: string) => window.eval(readFileSync(resolve(DESIGN, file), 'utf8'));

interface IEngineWindow {
  __dcBoot: () => void;
  __dcRegistry: Record<string, unknown>;
}
const engine = () => window as unknown as IEngineWindow;

const board = (template: string, logic = '') =>
  `<html><body><x-dc>${template}</x-dc><script type="text/x-dc" data-dc-script>${logic}</script></body></html>`;

const draw = async (path: string, source: string): Promise<HTMLElement> => {
  window.history.replaceState(null, '', `/${path}.dc.html`);
  vi.stubGlobal('fetch', async () => new Response(source));
  document.body.innerHTML = '<x-dc></x-dc>';
  engine().__dcBoot();
  await vi.waitFor(() => expect(document.querySelector('x-dc')).toBeNull());
  const root = document.getElementById('dc-root');
  if (!root) throw new Error('nothing drawn');
  return root;
};

beforeAll(() => {
  run('vendor/react.production.min.js');
  run('vendor/react-dom.production.min.js');
  run('ownengine/support.js');
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it('keeps the board and shows the error when componentDidUpdate throws', async () => {
  const errors = vi.spyOn(console, 'error').mockImplementation(() => {});
  let failures = 0;
  Object.assign(window, { failed: () => (failures += 1) });
  const root = await draw(
    'Steps',
    board(
      '<button onClick="{{ next }}">step {{ step }}</button>',
      `class Component extends DCLogic {
        state = { step: 1 };
        componentDidUpdate() { throw new Error('no element on step ' + window.failed()); }
        renderVals() { return { step: this.state.step, next: () => this.setState({ step: this.state.step + 1 }) }; }
      }`,
    ),
  );
  root.querySelector('button')?.click();
  await vi.waitFor(() => expect(root.textContent).toContain('step 2'));
  expect(root.querySelector('.sc-logic-error')?.textContent).toContain(
    'componentDidUpdate(): no element on step',
  );
  root.querySelector('button')?.click();
  await vi.waitFor(() => expect(root.textContent).toContain('step 3'));
  expect(failures).toBeLessThan(6);
  expect(errors.mock.calls.flat().join(' ')).not.toContain('185');
});

it('leaves the text of a board as it is written', async () => {
  const text = 'const maxWidth = 5; let userName = "Ann"';
  const root = await draw(
    'Code',
    board(
      `<pre title='set maxWidth = 5' data-x="a>b" tabIndex="3">${text}</pre><p>a &lt; b, fontSize = 2</p>`,
    ),
  );
  const pre = root.querySelector('pre');
  expect(pre?.textContent).toBe(text);
  expect(pre?.title).toBe('set maxWidth = 5');
  expect(pre?.tabIndex).toBe(3);
  expect(root.querySelector('p')?.textContent).toBe('a < b, fontSize = 2');
});
