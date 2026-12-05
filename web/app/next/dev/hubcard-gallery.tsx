// A connected server's card (MCP Apps) in the chat's sandbox (`?dev=hubcard&theme=dark`): the public ext-apps
// example as one file, the way such a server serves it, with a made-up tool answer.
import '@/next/styles/tokens.css';
import '@/next/styles/base.css';
import '@/next/styles/ui.css';
import { useEffect } from 'react';
import HubCard from '@/next/features/app-views/hub-card';
import html from '@/next/features/app-views/fixtures/ext-apps/basic-server-vanillajs/mcp-app.html?raw';
import css from '@/next/features/app-views/fixtures/ext-apps/basic-server-vanillajs/mcp-app.css?raw';
import js from '@/next/features/app-views/fixtures/ext-apps/basic-server-vanillajs/mcp-app.js?raw';

const DARK = new URLSearchParams(window.location.search).get('theme') === 'dark';
const page = html
  .replace(/<link rel="stylesheet"[^>]*>/, () => `<style>${css}</style>`)
  .replace(/<script[^>]*src=[^>]*><\/script>/, '')
  .replace(
    '</body>',
    () => `<script type="module">${js.replace(/<\/script/gi, '<\\/script')}</script></body>`,
  );

const card = {
  id: '0123456789abcdef0123456789abcdef',
  connection: 'time-server',
  tool: 'get-time',
  content: [{ type: 'text', text: '2026-10-31T12:00:00Z' }],
  structuredContent: { time: '2026-10-31T12:00:00Z' },
};

const HubcardGallery = () => {
  useEffect(() => {
    document.documentElement.dataset.theme = DARK ? 'dark' : 'light';
    document.documentElement.classList.toggle('dark', DARK);
  }, []);
  return (
    <div
      className="hx-root"
      style={{ padding: 16, maxWidth: 640, background: 'var(--hx-bg-app)', minHeight: '100vh' }}
    >
      <HubCard card={card} page={page} />
    </div>
  );
};

export default HubcardGallery;
