// @vitest-environment jsdom
import { cleanup, fireEvent, render } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import PackageLaunch from './package-launch';

afterEach(cleanup);

it('only displays package SVG in image mode and falls back on decode failure', () => {
  const props = { name: 'Demo', status: 'Starting', fallback: <div>Default</div> };
  const image = 'data:image/svg+xml;base64,' + btoa('<svg xmlns="http://www.w3.org/2000/svg"/>');
  const screen = render(<PackageLaunch {...props} image={image} />);
  const status = screen.getByRole('status');
  expect(status.textContent).toContain('Starting');
  expect(status.querySelector('svg')).toBeNull();
  const img = status.querySelector('img')!;
  expect(img.src).toBe(image);
  fireEvent.error(img);
  expect(screen.getByText('Default')).toBeTruthy();
  screen.rerender(<PackageLaunch {...props} image={'data:image/svg+xml;base64,' + btoa('<svg/>')} />);
  expect(screen.getByRole('status')).toBeTruthy();
});
it.each([undefined, 'https://example.com/image.svg', 'data:text/html;base64,QQ=='])(
  'preserves the fallback for %s',
  (image) => {
    const screen = render(<PackageLaunch name="Demo" image={image} fallback="Default" />);
    expect(screen.getByText('Default')).toBeTruthy();
    expect(screen.container.querySelector('img')).toBeNull();
  },
);
