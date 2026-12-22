// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeAll, describe, expect, it, onTestFinished, vi } from 'vitest';
import { readConnectorConn, readSpec } from '@/next/features/connectors/api';
import ConnectorsSection, {
  type IConnectorsSectionProps,
} from '@/next/features/connectors/connectors-section';
import { pinLocale } from '@/next/i18n';

beforeAll(() => {
  pinLocale('en');
  window.matchMedia = ((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as unknown as typeof window.matchMedia;
});
afterEach(cleanup);

// The RSS connector's Spec as GET <platform>/connectors answers it (internal/connectors/rss), plus a mail one with a
// choice and a secret field.
const rss = readSpec({
  id: 'rss',
  sourceRouting: 'portable',
  kind: 'feed',
  title: { en: 'RSS or Atom feed', ru: 'Лента RSS или Atom' },
  summary: { en: 'New posts of a blog' },
  fields: [
    { id: 'url', type: 'url', label: { en: 'Feed address' }, placeholder: 'https://example.com/feed.xml' },
    { id: 'every', type: 'number', label: { en: 'Check every, minutes' }, optional: true, default: '30' },
  ],
});
const mail = readSpec({
  id: 'imap',
  sourceRouting: 'portable',
  kind: 'mail',
  title: { en: 'Mail (IMAP)' },
  fields: [
    {
      id: 'security',
      type: 'choice',
      label: { en: 'Security' },
      choices: [
        { value: 'tls', label: { en: 'TLS' } },
        { value: 'starttls', label: { en: 'STARTTLS' } },
      ],
    },
    { id: 'password', type: 'password', secret: true, label: { en: 'App password' } },
  ],
});

const props = (over: Partial<IConnectorsSectionProps> = {}): IConnectorsSectionProps => ({
  catalog: [mail, rss],
  connections: [],
  onConnect: vi.fn(async () => null),
  onCheck: vi.fn(async () => null),
  onRemove: vi.fn(async () => null),
  ...over,
});

describe('ConnectorsSection', () => {
  it('groups the catalog by kind and connects with the values of the form', async () => {
    const p = props();
    render(<ConnectorsSection {...p} />);
    expect(screen.getByText('Mail')).toBeTruthy();
    expect(screen.getByText('Feeds')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /RSS or Atom feed/ }));
    const url = screen.getByLabelText('Feed address');
    fireEvent.change(url, { target: { value: 'https://example.com/feed.xml' } });
    fireEvent.click(screen.getAllByRole('button', { name: 'Connect' })[1]);
    await waitFor(() =>
      expect(p.onConnect).toHaveBeenCalledWith({
        connector: 'rss',
        name: '',
        values: { url: 'https://example.com/feed.xml' },
      }),
    );
  });

  it.each(['exclusive', 'portable'] as const)(
    'discloses hub storage and %s routing before creating offline',
    async (routing) => {
      const spec = { ...mail, id: 'new-source', sourceRouting: routing };
      const p = props({ hubConfigured: true, hubAvailable: false, catalog: [spec] });
      render(<ConnectorsSection {...p} />);
      fireEvent.click(screen.getByRole('button', { name: /Mail \(IMAP\)/ }));
      expect(
        screen.getByText(/new passwords or keys for this source go into the hub safe/).textContent,
      ).toContain(routing === 'exclusive' ? 'Only the origin machine' : 'an available machine');
      fireEvent.click(screen.getByRole('radio', { name: 'TLS' }));
      fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'sample' } });
      fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
      await waitFor(() =>
        expect(p.onConnect).toHaveBeenCalledWith({
          connector: 'new-source',
          name: '',
          values: { security: 'tls', password: 'sample' },
          hubStorage: true,
        }),
      );
    },
  );

  it('does not grant hub storage to an unadvertised source', async () => {
    const p = props({ catalog: [{ ...rss, sourceRouting: null }], hubConfigured: true, hubAvailable: true });
    render(<ConnectorsSection {...p} />);
    fireEvent.click(screen.getByRole('button', { name: /RSS or Atom feed/ }));
    expect(screen.getByText(/This machine stores the connection/)).toBeTruthy();
    fireEvent.change(screen.getByLabelText('Feed address'), { target: { value: 'https://example.com' } });
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
    await waitFor(() =>
      expect(p.onConnect).toHaveBeenCalledWith({
        connector: 'rss',
        name: '',
        values: { url: 'https://example.com' },
      }),
    );
  });

  it('draws a choice as buttons, a secret as a password, and shows the refusal', async () => {
    const p = props({ onConnect: vi.fn(async () => 'Wrong password') });
    render(<ConnectorsSection {...p} />);
    fireEvent.click(screen.getByRole('button', { name: /Mail \(IMAP\)/ }));
    expect(document.querySelector('select')).toBeNull();
    fireEvent.click(screen.getByRole('radio', { name: 'STARTTLS' }));
    const pw = screen.getByLabelText('App password') as HTMLInputElement;
    expect(pw.type).toBe('password');
    fireEvent.change(pw, { target: { value: 'secret' } });
    fireEvent.click(screen.getAllByRole('button', { name: 'Connect' })[0]);
    await waitFor(() => expect(screen.getByText('Wrong password')).toBeTruthy());
    expect(p.onConnect).toHaveBeenCalledWith({
      connector: 'imap',
      name: '',
      values: { security: 'starttls', password: 'secret' },
    });
  });

  it('lists a connection with its error in words, checks and disconnects it', async () => {
    const conn = readConnectorConn({
      id: 'cx1',
      connector: 'rss',
      kind: 'feed',
      name: 'Example blog',
      account: 'Example blog',
      state: 'error',
      error: 'The feed answered 500',
    });
    const p = props({ connections: [conn] });
    render(<ConnectorsSection {...p} />);
    expect(screen.getByText('Example blog')).toBeTruthy();
    expect(screen.getByText('The feed answered 500')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Check' }));
    await waitFor(() => expect(p.onCheck).toHaveBeenCalledWith('cx1'));
    fireEvent.click(screen.getAllByRole('button', { name: 'Disconnect' })[0]);
    fireEvent.click(screen.getAllByRole('button', { name: 'Disconnect' })[1]);
    await waitFor(() => expect(p.onRemove).toHaveBeenCalledWith('cx1'));
  });

  it('shows the step a connection still waits for, with its link', () => {
    const conn = readConnectorConn({
      id: 'cx2',
      connector: 'telegram-bot',
      kind: 'chat',
      name: '@my_bot',
      account: '@my_bot',
      state: 'ok',
      next: {
        text: { en: 'Open the link in Telegram and press Start' },
        url: 'https://t.me/my_bot?start=abc',
      },
    });
    render(<ConnectorsSection {...props({ connections: [conn] })} />);
    expect(screen.getByText('Open the link in Telegram and press Start')).toBeTruthy();
    const link = screen.getByRole('link', { name: /Open the link/ });
    expect(link.getAttribute('href')).toBe('https://t.me/my_bot?start=abc');
  });

  it('shows the QR code of a step, and only a PNG of its own', () => {
    const png = 'data:image/png;base64,iVBORw0KGgo=';
    const step = (image: string) =>
      readConnectorConn({
        id: 'cx3',
        connector: 'telegram-account',
        kind: 'chat',
        name: 'Telegram',
        account: 'Telegram',
        state: 'ok',
        next: { text: { en: 'Scan the code in Telegram' }, image },
      });
    const { container, unmount } = render(<ConnectorsSection {...props({ connections: [step(png)] })} />);
    expect(screen.getByText('Scan the code in Telegram')).toBeTruthy();
    expect(container.querySelector('img.hx-cx-row__qr')?.getAttribute('src')).toBe(png);
    unmount();
    const other = render(
      <ConnectorsSection {...props({ connections: [step('https://example.com/x.png')] })} />,
    );
    expect(other.container.querySelector('img.hx-cx-row__qr')).toBeNull();
  });

  it('says why a connector cannot be connected here instead of its form', () => {
    const hook = readSpec({
      id: 'webhook',
      kind: 'webhook',
      title: { en: 'Incoming webhook' },
      unavailable: { en: 'This machine is not linked to a hub' },
      fields: [{ id: 'name', type: 'text', label: { en: 'Source' } }],
    });
    render(<ConnectorsSection {...props({ catalog: [hook] })} />);
    fireEvent.click(screen.getByRole('button', { name: /Incoming webhook/ }));
    expect(screen.getByText('This machine is not linked to a hub')).toBeTruthy();
    expect(screen.queryByLabelText('Source')).toBeNull();
    expect(screen.queryByRole('button', { name: 'Connect' })).toBeNull();
  });

  it('shows the fields of the chosen way only, finds the calendars and connects the picked ones', async () => {
    const calendar = readSpec({
      id: 'caldav',
      kind: 'calendar',
      title: { en: 'Calendar' },
      fields: [
        {
          id: 'provider',
          type: 'choice',
          default: 'yandex',
          label: { en: 'Where' },
          choices: [
            { value: 'yandex', label: { en: 'Yandex' } },
            { value: 'ics', label: { en: 'Link .ics' } },
          ],
        },
        {
          id: 'username',
          type: 'text',
          label: { en: 'Login' },
          when: { field: 'provider', values: ['yandex'] },
        },
        {
          id: 'password',
          type: 'password',
          secret: true,
          label: { en: 'App password' },
          when: { field: 'provider', values: ['yandex'] },
        },
        {
          id: 'link',
          type: 'url',
          secret: true,
          label: { en: 'Secret address' },
          when: { field: 'provider', values: ['ics'] },
        },
        {
          id: 'calendars',
          type: 'choices',
          discover: true,
          optional: true,
          label: { en: 'Calendars' },
          when: { field: 'provider', values: ['yandex'] },
        },
      ],
    });
    const onDiscover = vi.fn(async () => [
      { value: '/c/work/', label: 'Work' },
      { value: '/c/home/', label: 'Home' },
    ]);
    const p = props({ catalog: [calendar], onDiscover });
    render(<ConnectorsSection {...p} />);
    fireEvent.click(screen.getByRole('button', { name: /Calendar/ }));
    expect(screen.queryByLabelText('Secret address')).toBeNull();
    fireEvent.change(screen.getByLabelText('Login'), { target: { value: 'me@example.com' } });
    fireEvent.change(screen.getByLabelText('App password'), { target: { value: 'pw' } });
    fireEvent.click(screen.getByRole('button', { name: 'Find' }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Work' })).toBeTruthy());
    expect(onDiscover).toHaveBeenCalledWith({
      connector: 'caldav',
      field: 'calendars',
      values: { username: 'me@example.com', password: 'pw' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Work' }));
    expect(screen.getByRole('button', { name: 'Work' }).getAttribute('aria-pressed')).toBe('true');
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }));
    await waitFor(() =>
      expect(p.onConnect).toHaveBeenCalledWith({
        connector: 'caldav',
        name: '',
        values: { username: 'me@example.com', password: 'pw', calendars: '/c/work/' },
      }),
    );
    // The other way: the link, as a password field; the login is not sent.
    fireEvent.click(screen.getByRole('button', { name: /Calendar/ }));
    fireEvent.click(screen.getByRole('radio', { name: 'Link .ics' }));
    expect(screen.queryByLabelText('Login')).toBeNull();
    expect((screen.getByLabelText('Secret address') as HTMLInputElement).type).toBe('password');
  });

  it('does not ask a generated secret, shows it once and reissues it', async () => {
    const hook = readSpec({
      id: 'webhook',
      kind: 'webhook',
      title: { en: 'Incoming webhook' },
      fields: [
        {
          id: 'preset',
          type: 'choice',
          label: { en: 'Source' },
          default: 'github',
          choices: [{ value: 'github', label: { en: 'GitHub' } }],
        },
        { id: 'secret', type: 'password', secret: true, generate: true, label: { en: 'Secret' } },
      ],
    });
    const conn = readConnectorConn({
      id: 'cx1',
      connector: 'webhook',
      kind: 'webhook',
      name: 'GitHub',
      account: 'https://hub.example.com/api/platform/automations/hook/m/m1/cx1',
      state: 'ok',
      shown: [
        { label: { en: 'Address' }, value: 'https://hub.example.com/api/platform/automations/hook/m/m1/cx1' },
        { label: { en: 'Secret' }, value: 'abc123' },
      ],
    });
    const onReissue = vi.fn(async () => null);
    render(<ConnectorsSection {...props({ catalog: [hook], connections: [conn], onReissue })} />);
    fireEvent.click(screen.getByRole('button', { name: /Incoming webhook/ }));
    expect(screen.queryByLabelText('Secret', { selector: 'input[type="password"]' })).toBeNull();
    expect((screen.getByDisplayValue('abc123') as HTMLInputElement).readOnly).toBe(true);
    fireEvent.click(screen.getAllByRole('button', { name: 'Reissue' })[0]);
    const reissue = screen.getAllByRole('button', { name: 'Reissue' });
    fireEvent.click(reissue[reissue.length - 1]);
    await waitFor(() => expect(onReissue).toHaveBeenCalledWith('cx1'));
  });

  it('opens the rules of a connection and switches one, words under a rule that has them', async () => {
    const conn = readConnectorConn({
      id: 'cx9',
      connector: 'imap',
      kind: 'mail',
      name: 'Work mail',
      state: 'ok',
    });
    const draft = {
      id: 'mail-unanswered-draft',
      title: 'Draft a reply',
      summary: 'After 3 days',
      on: false,
      keywords: null,
    };
    const hw = { id: 'homework', title: 'An assignment', summary: 'Words below', on: true, keywords: ['ДЗ'] };
    const onRules = vi.fn(async () => [draft, hw]);
    const onSetRule = vi.fn(async () => [{ ...draft, on: true }, hw]);
    render(<ConnectorsSection {...props({ connections: [conn], ruled: ['imap'], onRules, onSetRule })} />);
    fireEvent.click(screen.getByRole('button', { name: 'Rules' }));
    await waitFor(() => expect(screen.getByRole('switch', { name: 'Draft a reply' })).toBeTruthy());
    expect(screen.getByDisplayValue('ДЗ')).toBeTruthy();
    fireEvent.click(screen.getByRole('switch', { name: 'Draft a reply' }));
    await waitFor(() =>
      expect(screen.getByRole('switch', { name: 'Draft a reply' }).getAttribute('aria-checked')).toBe('true'),
    );
    expect(onSetRule).toHaveBeenCalledWith('cx9', { rule: 'mail-unanswered-draft', on: true });
  });

  it('shows no rules button for a connector without rules', () => {
    const conn = readConnectorConn({ id: 'cx8', connector: 'rss', kind: 'feed', name: 'Blog', state: 'ok' });
    render(
      <ConnectorsSection
        {...props({ connections: [conn], ruled: ['imap'], onRules: vi.fn(), onSetRule: vi.fn() })}
      />,
    );
    expect(screen.queryByRole('button', { name: 'Rules' })).toBeNull();
  });

  describe('hub storage and execution', () => {
    const hubConn = (hub: Record<string, unknown> | null) =>
      readConnectorConn({
        id: 'cx10',
        connector: 'imap',
        kind: 'mail',
        name: 'Work mail',
        account: 'me@example.com',
        state: 'ok',
        ...(hub === null ? {} : { hub }),
      });
    const managedHub = {
      managed: true,
      connection: 'hc1',
      machine: 'm2',
      machineName: 'Laptop',
      here: false,
      online: true,
      epoch: 4,
      lastOk: 0,
      waiting: '',
      auth: 'ok',
    };
    const hubProps = (over: Partial<IConnectorsSectionProps> = {}) =>
      props({
        hubAvailable: true,
        onHub: vi.fn(async () => null),
        onHubMerge: vi.fn(async () => null),
        onHubSignin: vi.fn(async () => ({ url: 'https://hub.example.com/login?x=1' })),
        ...over,
      });

    it('has no switch while the machine has no hub', () => {
      render(<ConnectorsSection {...props({ connections: [hubConn(managedHub)] })} />);
      expect(screen.queryByRole('switch', { name: 'Store connection in the hub' })).toBeNull();
    });

    it('shows who runs it, the epoch and the last good attempt', () => {
      // Keep the five-minute interval within one local day, even during a midnight CI run.
      const clock = vi.spyOn(Date, 'now').mockReturnValue(new Date(2026, 0, 15, 12).getTime());
      onTestFinished(() => clock.mockRestore());
      render(
        <ConnectorsSection
          {...hubProps({ connections: [hubConn({ ...managedHub, lastOk: Date.now() - 5 * 60_000 })] })}
        />,
      );
      expect(
        screen.getByRole('switch', { name: 'Store connection in the hub' }).getAttribute('aria-checked'),
      ).toBe('true');
      expect(screen.getByText('Runs on: Laptop · epoch 4 · last good attempt 5 min ago')).toBeTruthy();
    });

    it('says it was never ok, that the machine is offline, and why nobody runs it', () => {
      const { unmount } = render(
        <ConnectorsSection
          {...hubProps({ connections: [hubConn({ ...managedHub, here: true, online: false })] })}
        />,
      );
      expect(
        screen.getByText('Runs on: this machine (offline) · epoch 4 · last good attempt none yet'),
      ).toBeTruthy();
      unmount();
      render(
        <ConnectorsSection
          {...hubProps({
            connections: [hubConn({ ...managedHub, waiting: 'waits for a runner: needs node' })],
          })}
        />,
      );
      expect(screen.getByText(/^waits for a runner: needs node · epoch 4/)).toBeTruthy();
    });

    it('keeps pending transfer errors visible offline without claiming hub storage or a runner', () => {
      const conn = readConnectorConn({
        id: 'new',
        connector: 'imap',
        name: 'Mail',
        kind: 'mail',
        state: 'ok',
        hubPending: true,
        hubError: 'waiting_for_hub',
      });
      render(
        <ConnectorsSection
          {...hubProps({
            mode: 'account',
            accountId: 'new',
            connections: [conn],
            hubConfigured: true,
            hubAvailable: false,
          })}
        />,
      );
      expect(screen.getByText(/Waiting to finish saving/)).toBeTruthy();
      expect(screen.getByText(/retry automatically/)).toBeTruthy();
      expect(screen.queryByText(/Runs on:/)).toBeNull();
      expect(screen.queryByRole('switch')).toBeNull();
    });

    it('uses the live routing class, not the catalog default', () => {
      render(
        <ConnectorsSection
          {...hubProps({
            mode: 'account',
            accountId: 'cx10',
            connections: [hubConn({ ...managedHub, sourceRouting: 'exclusive' })],
          })}
        />,
      );
      expect(screen.getByText(/Only the origin machine/)).toBeTruthy();
      expect(screen.queryByText(/assigns this source/)).toBeNull();
    });

    it('shows a remote-only connection and its holder without any local actions', () => {
      const conn = readConnectorConn({
        id: 'conn_global',
        remoteOnly: true,
        name: 'Remote work mail',
        connector: 'imap',
        kind: 'mail',
        state: '',
        hub: { ...managedHub, sourceRouting: 'exclusive' },
      });
      render(
        <ConnectorsSection
          {...hubProps({
            mode: 'account',
            accountId: conn.id,
            connections: [conn],
            ruled: ['imap'],
            onRules: async () => [],
            onSetRule: async () => [],
            onReissue: async () => null,
          })}
        />,
      );
      expect(screen.getByText('Remote work mail')).toBeTruthy();
      expect(screen.getByText(/Runs on: Laptop/)).toBeTruthy();
      expect(screen.getByText(/Only the origin machine/)).toBeTruthy();
      expect(screen.queryAllByRole('button')).toHaveLength(0);
      expect(screen.queryByRole('switch')).toBeNull();
    });

    it('never offers local key reissue for a hub-managed webhook', () => {
      const hook = readSpec({
        id: 'webhook',
        kind: 'webhook',
        sourceRouting: 'portable',
        title: { en: 'Webhook' },
        fields: [{ id: 'secret', type: 'password', generate: true }],
      });
      const conn = readConnectorConn({
        id: 'cx1',
        name: 'Hook',
        kind: 'webhook',
        connector: 'webhook',
        state: 'ok',
        hubId: 'conn_h',
      });
      render(
        <ConnectorsSection
          {...hubProps({
            mode: 'account',
            accountId: conn.id,
            catalog: [hook],
            connections: [conn],
            onReissue: async () => null,
          })}
        />,
      );
      expect(screen.queryByRole('button', { name: 'Reissue' })).toBeNull();
      expect(screen.getByText('No execution machine reported by the hub.')).toBeTruthy();
    });

    it('shows the reviewed credentials once and reports each result without merging', async () => {
      const c = hubConn(null);
      const connections = [
        { ...c, secrets: ['password'] },
        { ...c, id: 'other', name: 'Other' },
        { ...c, id: 'third', name: 'Third' },
        { ...c, id: 'new', name: 'Pending', hubPending: true },
        { ...c, id: 'managed', name: 'Managed', hub: hubConn(managedHub).hub },
      ];
      const onHub = vi
        .fn()
        .mockResolvedValueOnce(null)
        .mockResolvedValueOnce({ k: 'merge', existing: { connection: 'hc9' } })
        .mockResolvedValueOnce('Hub unavailable');
      const p = hubProps({ connections, onHub, mode: 'waiting' });
      render(<ConnectorsSection {...p} />);
      fireEvent.click(screen.getByRole('button', { name: 'Review transfer to hub' }));
      expect(screen.getByText(/password/)).toBeTruthy();
      expect(screen.queryByText('Pending')).toBeNull();
      expect(screen.queryByText('Managed')).toBeNull();
      expect(onHub).not.toHaveBeenCalled();
      fireEvent.click(screen.getByRole('button', { name: 'Transfer listed connections' }));
      expect(await screen.findByText(/Third · Hub unavailable/)).toBeTruthy();
      expect(screen.getByText(/Other · Not merged/)).toBeTruthy();
      expect(screen.getByText(/Work mail · Stored in the hub/)).toBeTruthy();
      expect(onHub.mock.calls).toEqual(
        ['cx10', 'other', 'third'].map((id) => [id, { managed: true, consent: true }]),
      );
      expect(p.onHubMerge).not.toHaveBeenCalled();
    });

    it('turns on, asks to copy the keys after the refusal, and repeats with consent', async () => {
      const onHub = vi
        .fn()
        .mockResolvedValueOnce({ k: 'consent', secrets: ['password', 'token'] })
        .mockResolvedValueOnce(null);
      render(<ConnectorsSection {...hubProps({ connections: [hubConn(null)], onHub })} />);
      const sw = screen.getByRole('switch', { name: 'Store connection in the hub' });
      expect(sw.getAttribute('aria-checked')).toBe('false');
      fireEvent.click(sw);
      await waitFor(() =>
        expect(
          screen.getByText(
            /Copy the existing credentials \(password, token\) from this machine to the hub safe/,
          ),
        ).toBeTruthy(),
      );
      expect(onHub).toHaveBeenLastCalledWith('cx10', { managed: true });
      fireEvent.click(screen.getByRole('button', { name: 'Copy to hub safe' }));
      await waitFor(() => expect(onHub).toHaveBeenCalledTimes(2));
      expect(onHub).toHaveBeenLastCalledWith('cx10', { managed: true, consent: true });
    });

    it('shows another refusal inline', async () => {
      const onHub = vi.fn(async () => 'The hub is not reachable');
      render(<ConnectorsSection {...hubProps({ connections: [hubConn(null)], onHub })} />);
      fireEvent.click(screen.getByRole('switch', { name: 'Store connection in the hub' }));
      await waitFor(() => expect(screen.getByText('The hub is not reachable')).toBeTruthy());
    });

    it('proposes to merge with the same account, and merges on yes', async () => {
      const onHub = vi.fn(async () => ({
        k: 'merge' as const,
        existing: { connection: 'hc9', name: 'Work mail', machineName: 'Desktop' },
      }));
      const onHubMerge = vi.fn(async () => null);
      render(<ConnectorsSection {...hubProps({ connections: [hubConn(null)], onHub, onHubMerge })} />);
      fireEvent.click(screen.getByRole('switch', { name: 'Store connection in the hub' }));
      await waitFor(() =>
        expect(
          screen.getByText('The hub already stores this account from Desktop. Merge the connections?'),
        ).toBeTruthy(),
      );
      fireEvent.click(screen.getByRole('button', { name: 'Merge' }));
      await waitFor(() => expect(onHubMerge).toHaveBeenCalledWith('cx10', 'hc9'));
    });

    it('keeps the connection as it is when the merge is declined', async () => {
      const onHub = vi.fn(async () => ({
        k: 'merge' as const,
        existing: { connection: 'hc9', name: 'Work mail', machineName: 'Desktop' },
      }));
      const onHubMerge = vi.fn(async () => null);
      render(<ConnectorsSection {...hubProps({ connections: [hubConn(null)], onHub, onHubMerge })} />);
      fireEvent.click(screen.getByRole('switch', { name: 'Store connection in the hub' }));
      await waitFor(() => expect(screen.getByRole('button', { name: 'Keep as is' })).toBeTruthy());
      fireEvent.click(screen.getByRole('button', { name: 'Keep as is' }));
      expect(onHubMerge).not.toHaveBeenCalled();
    });

    it('offers the login through the hub and opens its address in a new window', async () => {
      const open = vi.spyOn(window, 'open').mockReturnValue(null);
      const onHubSignin = vi.fn(async () => ({ url: 'https://hub.example.com/login?x=1' }));
      render(
        <ConnectorsSection
          {...hubProps({ connections: [hubConn({ ...managedHub, auth: 'new' })], onHubSignin })}
        />,
      );
      fireEvent.click(screen.getByRole('button', { name: 'Log in through the hub' }));
      await waitFor(() => expect(onHubSignin).toHaveBeenCalledWith('cx10'));
      await waitFor(() =>
        expect(open).toHaveBeenCalledWith('https://hub.example.com/login?x=1', '_blank', 'noopener'),
      );
      open.mockRestore();
    });

    it('has no login button when the login is fine, and says when there is no path or a key waits', () => {
      const { unmount } = render(<ConnectorsSection {...hubProps({ connections: [hubConn(managedHub)] })} />);
      expect(screen.queryByRole('button', { name: 'Log in through the hub' })).toBeNull();
      unmount();
      const noPath = render(
        <ConnectorsSection {...hubProps({ connections: [hubConn({ ...managedHub, auth: 'no_path' })] })} />,
      );
      expect(screen.getByText(/No network path to the provider/)).toBeTruthy();
      expect(screen.queryByRole('button', { name: 'Log in through the hub' })).toBeNull();
      noPath.unmount();
      render(
        <ConnectorsSection {...hubProps({ connections: [hubConn({ ...managedHub, auth: 'pending' })] })} />,
      );
      expect(screen.getByText('The key refresh waits for a machine to answer')).toBeTruthy();
    });

    it('asks before turning off, then posts managed false', async () => {
      const onHub = vi.fn(async () => null);
      render(<ConnectorsSection {...hubProps({ connections: [hubConn(managedHub)], onHub })} />);
      fireEvent.click(screen.getByRole('switch', { name: 'Store connection in the hub' }));
      expect(onHub).not.toHaveBeenCalled();
      expect(
        screen.getByText('Return the connection to this machine? The hub gives it the current state.'),
      ).toBeTruthy();
      fireEvent.click(screen.getByRole('button', { name: 'Return' }));
      await waitFor(() => expect(onHub).toHaveBeenCalledWith('cx10', { managed: false }));
    });

    it('disables the switch while a request runs', async () => {
      let release: (v: null) => void = () => {};
      const onHub = vi.fn(() => new Promise<null>((resolve) => (release = resolve)));
      render(<ConnectorsSection {...hubProps({ connections: [hubConn(null)], onHub })} />);
      const sw = screen.getByRole('switch', { name: 'Store connection in the hub' }) as HTMLButtonElement;
      fireEvent.click(sw);
      await waitFor(() => expect(sw.disabled).toBe(true));
      release(null);
      await waitFor(() => expect(sw.disabled).toBe(false));
    });
    it('lists a connection waiting for its machine and moves it here', async () => {
      const onHubMove = vi.fn(async () => null);
      render(
        <ConnectorsSection
          {...hubProps({
            hubWaiting: [
              {
                connection: 'conn_1',
                name: 'My Telegram',
                waiting: 'ждёт машину laptop',
                machineName: 'laptop',
              },
            ],
            onHubMove,
          })}
        />,
      );
      expect(screen.getByText('Waiting for a machine')).toBeTruthy();
      expect(screen.getByText('ждёт машину laptop')).toBeTruthy();
      fireEvent.click(screen.getByRole('button', { name: 'Move here' }));
      await waitFor(() => expect(onHubMove).toHaveBeenCalledWith('conn_1'));
    });
  });
});
