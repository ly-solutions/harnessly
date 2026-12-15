// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { RootErrorBoundary } from './root-error-boundary';

const Boom = (): never => {
  throw new Error('Simulated render crash');
};

describe('RootErrorBoundary (HRN-2199)', () => {
  it('dismisses #hl-boot and renders a recovery screen instead of a blank page', () => {
    const bootDone = vi.fn();
    window.__hlBootDone = bootDone;
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    try {
      render(
        <RootErrorBoundary>
          <Boom />
        </RootErrorBoundary>,
      );
      expect(bootDone).toHaveBeenCalledOnce();
      expect(screen.getByRole('alert')).toBeTruthy();
      expect(screen.getByText('Simulated render crash')).toBeTruthy();
    } finally {
      errSpy.mockRestore();
      delete window.__hlBootDone;
    }
  });
});
