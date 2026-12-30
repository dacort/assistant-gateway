import { expect, type Page } from '@playwright/test';
import { createHash, randomBytes } from 'node:crypto';
import { createServer, type Server } from 'node:http';
import type { Gateway } from './gateway';

// Redirect URI for assistants that never get as far as a token exchange.
export const UNUSED_REDIRECT = 'http://127.0.0.1:65530/callback';

/** A loopback page the browser lands on after consent, like a native app's. */
async function callbackServer(onHit: (u: URL) => void): Promise<{ url: string; server: Server }> {
  const server = createServer((req, res) => {
    onHit(new URL(req.url ?? '/', 'http://127.0.0.1'));
    res.end('connected');
  });
  await new Promise<void>((r) => server.listen(0, '127.0.0.1', r));
  return { url: `http://127.0.0.1:${(server.address() as { port: number }).port}/callback`, server };
}

export type ToolResult = { isError: boolean; data: any; text: string };

/**
 * Acts like Claude or ChatGPT adding the gateway as a custom connector:
 * dynamic client registration, the user approving in their browser, PKCE
 * token exchange, then MCP over streamable HTTP with the bearer token.
 */
export class Assistant {
  clientId = '';
  redirect = UNUSED_REDIRECT;
  private cb?: Server;
  private hit?: URL;
  accessToken = '';
  refreshToken = '';
  private session = '';
  private nextId = 1;

  /**
   * `protocol` 2026-07-28 or later speaks the sessionless protocol (SEP-2575):
   * no initialize, version and client details in every request's `_meta`.
   */
  constructor(private gw: Gateway, readonly name = 'Claude', readonly protocol = '2025-06-18') {}

  private get sessionless() { return this.protocol >= '2026-07-28'; }

  /** `redirect` registers a hosted callback, for consent pages that are never approved. */
  async register(redirect?: string) {
    if (redirect) {
      this.redirect = redirect;
    } else if (!this.cb) {
      const { url, server } = await callbackServer((u) => (this.hit = u));
      this.redirect = url;
      this.cb = server;
      server.unref();
    }
    const r = await fetch(this.gw.url + '/register', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ client_name: this.name, redirect_uris: [this.redirect] }),
    });
    expect(r.status, 'client registration').toBe(201);
    this.clientId = (await r.json()).client_id;
  }

  /**
   * Opens the consent page in `page` (the user's browser), approves, and
   * exchanges the code. With `password`, approves with the admin password
   * instead of a signed-in session. Returns once tokens are in hand.
   */
  async connect(page: Page, opts: { password?: string } = {}) {
    if (!this.clientId) await this.register();
    const verifier = randomBytes(32).toString('base64url');
    const challenge = createHash('sha256').update(verifier).digest('base64url');
    const q = new URLSearchParams({
      response_type: 'code', client_id: this.clientId, redirect_uri: this.redirect, state: 'st8',
      code_challenge: challenge, code_challenge_method: 'S256', scope: 'mcp',
    });
    this.hit = undefined;
    await page.goto(this.gw.url + '/authorize?' + q);
    await this.approve(page, opts);
    await expect.poll(() => this.hit, { message: 'redirect back to the assistant' }).toBeTruthy();
    const callback = this.hit!;
    expect(callback.searchParams.get('state')).toBe('st8');
    const code = callback.searchParams.get('code');
    expect(code, 'authorization code: ' + callback).toBeTruthy();
    await this.token({ grant_type: 'authorization_code', code: code!, redirect_uri: this.redirect, code_verifier: verifier });
  }

  /**
   * Approves with the admin password and no browser session, the way
   * assistants were connected before user accounts existed.
   */
  async connectWithPassword(password: string) {
    if (!this.clientId) await this.register();
    const verifier = randomBytes(32).toString('base64url');
    const challenge = createHash('sha256').update(verifier).digest('base64url');
    const r = await fetch(this.gw.url + '/authorize', {
      method: 'POST', redirect: 'manual',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      body: new URLSearchParams({ client_id: this.clientId, redirect_uri: this.redirect, state: 's', code_challenge: challenge,
        decision: 'allow', password }),
    });
    expect(r.status, 'password approval').toBe(302);
    const code = new URL(r.headers.get('location')!).searchParams.get('code')!;
    await this.token({ grant_type: 'authorization_code', code, redirect_uri: this.redirect, code_verifier: verifier });
  }

  /** Clicks Allow on an open consent page. */
  async approve(page: Page, opts: { password?: string } = {}) {
    await expect(page.getByRole('heading', { name: `Connect “${this.name}”?` })).toBeVisible();
    if (opts.password) await page.getByLabel('Admin password').fill(opts.password);
    await page.getByRole('button', { name: 'Allow' }).click();
  }

  async token(form: Record<string, string>) {
    const r = await fetch(this.gw.url + '/token', {
      method: 'POST',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded' },
      body: new URLSearchParams({ client_id: this.clientId, ...form }),
    });
    const body = await r.json();
    expect(r.status, 'token endpoint: ' + JSON.stringify(body)).toBe(200);
    this.accessToken = body.access_token;
    this.refreshToken = body.refresh_token;
    this.session = '';
  }

  async refresh() {
    await this.token({ grant_type: 'refresh_token', refresh_token: this.refreshToken });
  }

  /** Raw JSON-RPC over streamable HTTP. Returns the HTTP status and the JSON-RPC message. */
  async rpc(method: string, params: object = {}): Promise<{ status: number; msg: any }> {
    if (this.sessionless) {
      params = { ...params, _meta: {
        'io.modelcontextprotocol/protocolVersion': this.protocol,
        'io.modelcontextprotocol/clientInfo': { name: this.name, version: 'e2e' },
        'io.modelcontextprotocol/clientCapabilities': { elicitation: { url: {} } },
      } };
    } else if (!this.session && method !== 'initialize') {
      const init = await this.rpc('initialize', {
        protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: this.name, version: 'e2e' },
      });
      if (init.status !== 200) return init;
      await this.post({ jsonrpc: '2.0', method: 'notifications/initialized' });
    }
    const id = this.nextId++;
    const r = await this.post({ jsonrpc: '2.0', id, method, params }, method, (params as { name?: string }).name);
    if (method === 'initialize' && r.ok) this.session = r.headers.get('mcp-session-id') ?? '';
    if (!r.ok) return { status: r.status, msg: await r.text() };
    const text = await r.text();
    if ((r.headers.get('content-type') ?? '').includes('text/event-stream')) {
      for (const line of text.split('\n')) {
        if (!line.startsWith('data:')) continue;
        const m = JSON.parse(line.slice(5));
        if (m.id === id) return { status: r.status, msg: m };
      }
      throw new Error('no response in event stream: ' + text);
    }
    return { status: r.status, msg: JSON.parse(text) };
  }

  private post(body: object, method?: string, name?: string) {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      Accept: 'application/json, text/event-stream',
      Authorization: 'Bearer ' + this.accessToken,
    };
    if (this.session) headers['Mcp-Session-Id'] = this.session;
    if (this.sessionless) {
      headers['MCP-Protocol-Version'] = this.protocol;
      if (method) headers['Mcp-Method'] = method;
      if (method === 'tools/call' && name) headers['Mcp-Name'] = name;
    }
    return fetch(this.gw.url + '/mcp', { method: 'POST', headers, body: JSON.stringify(body) });
  }

  async tools(): Promise<string[]> {
    const { status, msg } = await this.rpc('tools/list');
    expect(status, JSON.stringify(msg)).toBe(200);
    return msg.result.tools.map((t: { name: string }) => t.name).sort();
  }

  async call(name: string, args: object = {}): Promise<ToolResult> {
    const { status, msg } = await this.rpc('tools/call', { name, arguments: args });
    expect(status, `${name}: ${JSON.stringify(msg)}`).toBe(200);
    if (msg.error) return { isError: true, data: undefined, text: msg.error.message };
    const text = (msg.result.content ?? []).map((c: { text?: string }) => c.text ?? '').join('');
    let data: any;
    try { data = JSON.parse(text); } catch { data = undefined; }
    return { isError: !!msg.result.isError, data: msg.result.structuredContent ?? data, text };
  }

  /** Calls a tool and fails the test if it errored. */
  async ok(name: string, args: object = {}): Promise<any> {
    const r = await this.call(name, args);
    expect(r.isError, `${name} failed: ${r.text}`).toBe(false);
    return r.data;
  }

  /** HTTP status of an MCP request with the current token (401 once revoked). */
  async status(): Promise<number> {
    this.session = '';
    if (this.sessionless) return (await this.rpc('server/discover')).status;
    return (await this.rpc('initialize', {
      protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: this.name, version: 'e2e' },
    })).status;
  }
}

/** list_events arguments covering the next seven days. */
export function week() {
  const now = new Date();
  return { start: now.toISOString(), end: new Date(now.getTime() + 7 * 864e5).toISOString() };
}
