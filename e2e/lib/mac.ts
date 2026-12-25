import { expect, type Page } from '@playwright/test';
import type { Gateway } from './gateway';

type Tool = (args: any, caller: { name: string }) => object;

/**
 * Stands in for the Mac app: pairs with a code, keeps the stream open and
 * answers calls the way docs/mac-protocol.md says (ack, then result).
 */
export class FakeMac {
  key = '';
  private abort?: AbortController;
  closed?: Promise<void>;

  constructor(private gw: Gateway, readonly name: string, private tools: Record<string, Tool>) {}

  post(path: string, body: object, signal?: AbortSignal) {
    return fetch(this.gw.url + path, {
      method: 'POST', signal, body: JSON.stringify(body),
      headers: { 'Content-Type': 'application/json', Authorization: 'Bearer ' + this.key },
    });
  }

  /** Creates a code on the gateway's page, as the user, and pairs with it. */
  async pair(page: Page) {
    await page.goto(this.gw.url + '/account');
    await page.getByRole('link', { name: 'Add a Mac' }).click();
    await page.getByRole('button', { name: 'Create pairing code' }).click();
    const code = await page.getByLabel('Pairing code').inputValue();
    expect(await page.getByLabel('Gateway').inputValue()).toBe(this.gw.url);
    const r = await this.post('/mac/v1/pair', { code, name: this.name });
    expect(r.status).toBe(200);
    this.key = (await r.json()).key;
    return code;
  }

  async connect() {
    this.abort = new AbortController();
    const r = await this.post('/mac/v1/connect', { version: 'e2e', tools: Object.keys(this.tools) }, this.abort.signal);
    expect(r.status).toBe(200);
    const reader = r.body!.pipeThrough(new TextDecoderStream()).getReader();
    let hello!: () => void;
    const ready = new Promise<void>((resolve) => (hello = resolve));
    this.closed = (async () => {
      let buf = '';
      for (;;) {
        const { done, value } = await reader.read().catch(() => ({ done: true, value: undefined }));
        if (done) return;
        buf += value;
        for (let i; (i = buf.indexOf('\n')) >= 0; buf = buf.slice(i + 1)) {
          const m = JSON.parse(buf.slice(0, i));
          if (m.type === 'hello') hello();
          if (m.type === 'call') void this.answer(m);
        }
      }
    })();
    await ready;
  }

  private async answer(m: { id: string; tool: string; args: any; caller: { name: string } }) {
    if ((await this.post('/mac/v1/replies', { id: m.id, ack: true })).status !== 204) return;
    let reply: object;
    try {
      reply = { result: this.tools[m.tool](m.args, m.caller) };
    } catch (error) {
      reply = { error }; // tools throw { code, message }
    }
    await this.post('/mac/v1/replies', { id: m.id, ...reply });
  }

  disconnect() {
    this.abort?.abort();
  }
}
