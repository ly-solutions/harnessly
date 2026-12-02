// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ApiError } from '../lib/api';
import { apiSource, curlExample, readSchema, sampleFacts, validType } from '../lib/events';

const state = vi.hoisted(() => ({
  events: {} as Record<string, ReturnType<typeof vi.fn>>,
}));
vi.mock('../lib/env', () => ({
  useApi: () => ({ events: state.events }),
  useEnv: () => ({ api: { events: state.events }, copyText: () => Promise.resolve(true) }),
}));

import { ApiTrigger } from './events-api-trigger';

beforeEach(() => {
  state.events = {
    types: vi.fn().mockResolvedValue({ types: [] }),
    putType: vi.fn().mockResolvedValue(undefined),
    dropType: vi.fn().mockResolvedValue(undefined),
    issueToken: vi.fn().mockResolvedValue({
      token: 'hlp_secret',
      id: 't1',
      name: 'CI',
      expiresAt: '',
      limit: { rate: 300, burst: 3000 },
    }),
    limits: vi.fn().mockResolvedValue({ default: { rate: 100, burst: 1000 }, batch: 500 }),
  };
});
afterEach(cleanup);

const type = (label: RegExp, value: string) =>
  fireEvent.change(screen.getByLabelText(label), { target: { value } });

describe('the helpers of an own trigger by API', () => {
  it('makes the source in the hub alphabet', () => {
    expect(apiSource('My CI')).toBe('api:my-ci');
    expect(apiSource('  Billing.v2 ')).toBe('api:billing.v2');
    expect(apiSource('42')).toBe('api:');
  });
  it('checks the type and reads the schema', () => {
    expect(validType('deploy.finished')).toBe(true);
    expect(validType('Deploy')).toBe(false);
    expect(readSchema('')).toEqual({ schema: null });
    expect(readSchema('[1]').error).toBe('object');
    expect(readSchema('{').error).toBe('json');
  });
  it('fills example facts from the schema and quotes the curl', () => {
    expect(sampleFacts({ properties: { env: { enum: ['prod'] }, took: { type: 'integer' } } })).toEqual({
      env: 'prod',
      took: '1',
    });
    expect(sampleFacts(null)).toEqual({ env: 'prod' });
    const c = curlExample(
      'https://hub.example.com/api/platform/events',
      'api:ci',
      'deploy.finished',
      'hlp_x',
      {
        who: "O'Neil",
      },
    );
    expect(c).toContain("-H 'Authorization: Bearer hlp_x'");
    expect(c).toContain(`"who":"O'\\''Neil"`);
  });
});

describe('ApiTrigger', () => {
  it('declares the kind with its schema, then shows the token once and the curl', async () => {
    render(<ApiTrigger />);
    const create = screen.getByRole('button', { name: /Создать|Create/ });
    expect(create).toHaveProperty('disabled', true);
    type(/Система|System/, 'CI');
    type(/Тип события|Event type/, 'deploy.finished');
    type(/JSON/, '{"required":["env"],"properties":{"env":{"enum":["prod","stage"]}}}');
    expect(create).toHaveProperty('disabled', false);
    fireEvent.click(create);
    await screen.findByText('hlp_secret');
    expect(state.events.putType).toHaveBeenCalledWith({
      source: 'api:ci',
      type: 'deploy.finished',
      schema: { required: ['env'], properties: { env: { enum: ['prod', 'stage'] } } },
    });
    expect(state.events.issueToken).toHaveBeenCalledWith('CI', undefined);
    expect(screen.getByText(/Bearer hlp_secret/).textContent).toContain('"env":"prod"');
  });

  it('asks for the token its own rate and says what it got', async () => {
    render(<ApiTrigger />);
    await screen.findByText(/100/);
    type(/Система|System/, 'CI');
    type(/Тип события|Event type/, 'deploy.finished');
    type(/в секунду|a second/, '300');
    fireEvent.click(screen.getByRole('button', { name: /Создать|Create/ }));
    await screen.findByText(/300.*3000/);
    expect(state.events.issueToken).toHaveBeenCalledWith('CI', 300);
  });

  it('keeps the button off for a bad type or a schema that is not JSON', () => {
    render(<ApiTrigger />);
    type(/Система|System/, 'CI');
    type(/Тип события|Event type/, 'Deploy');
    const create = screen.getByRole('button', { name: /Создать|Create/ });
    expect(create).toHaveProperty('disabled', true);
    type(/Тип события|Event type/, 'deploy.finished');
    type(/JSON/, '{oops');
    expect(create).toHaveProperty('disabled', true);
  });

  it('lists what the hub refused, field by field, and gives no token', async () => {
    state.events.putType.mockRejectedValue(
      new ApiError(400, 'invalid_request', 'Тип события не сохранён', {
        fields: [{ field: 'schema.properties.n.type', problem: 'string, number, integer или boolean' }],
      }),
    );
    render(<ApiTrigger />);
    type(/Система|System/, 'CI');
    type(/Тип события|Event type/, 'deploy.finished');
    type(/JSON/, '{"properties":{"n":{"type":"array"}}}');
    fireEvent.click(screen.getByRole('button', { name: /Создать|Create/ }));
    await screen.findByText('schema.properties.n.type');
    expect(state.events.issueToken).not.toHaveBeenCalled();
  });

  it('lists the declared kinds and forgets one', async () => {
    state.events.types.mockResolvedValue({
      types: [
        { source: 'api:ci', type: 'deploy.finished', schema: { type: 'object' }, created: '', updated: '' },
      ],
    });
    render(<ApiTrigger />);
    fireEvent.click(await screen.findByRole('button', { name: /Забыть|Forget/ }));
    await waitFor(() => expect(state.events.dropType).toHaveBeenCalledWith('api:ci', 'deploy.finished'));
  });
});
