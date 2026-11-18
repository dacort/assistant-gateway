import { test as base, expect, type Page, type BrowserContext, type CDPSession } from '@playwright/test';
import { spawn, type ChildProcess } from 'node:child_process';
import { createServer } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import readline from 'node:readline';
import { bin, root } from './build';

export const ADMIN_PASSWORD = 'e2e-admin-password';

export type Mail = { to: string; subject: string; body: string };

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const s = createServer();
    s.listen(0, () => {
      const port = (s.address() as { port: number }).port;
      s.close(() => resolve(port));
    });
    s.on('error', reject);
  });
}

/**
 * One running gateway with its own data directory, plus the fake Google,
 * GitHub and mail server it talks to. Restart keeps the data directory, so
 * tests can check that state survives a deploy.
 */
export class Gateway {
  url = '';
  fake = '';
  logs: string[] = [];
  private proc?: ChildProcess;
  private fakeProc?: ChildProcess;
  private smtp = '';
  readonly dataDir = mkdtempSync(path.join(tmpdir(), 'gw-e2e-'));

  constructor(private env: Record<string, string | undefined>) {}

  async start() {
    if (!this.fakeProc) {
      this.fakeProc = spawn(path.join(bin, 'fakeupstream'), [], { stdio: ['ignore', 'pipe', 'pipe'] });
      const line: string = await new Promise((resolve, reject) => {
        readline.createInterface({ input: this.fakeProc!.stdout! }).once('line', resolve);
        this.fakeProc!.once('exit', (c) => reject(new Error('fakeupstream exited ' + c)));
      });
      const addrs = JSON.parse(line);
      this.fake = addrs.http;
      this.smtp = addrs.smtp;
    }
    const port = await freePort();
    this.url = `http://localhost:${port}`;
    const [smtpHost, smtpPort] = this.smtp.split(':');
    const env: Record<string, string> = {
      PATH: process.env.PATH ?? '',
      HOME: process.env.HOME ?? '',
      LISTEN_ADDR: `:${port}`,
      PUBLIC_URL: this.url,
      DATA_DIR: this.dataDir,
      POLICY_PATH: path.join(root, 'e2e', 'policy.yaml'),
      ADMIN_PASSWORD,
      GATEWAY_ENCRYPTION_KEY: 'e2e-encryption-key-not-secret',
      GOOGLE_CLIENT_ID: 'e2e-google-client',
      GOOGLE_CLIENT_SECRET: 'e2e-google-secret',
      GITHUB_TOKEN: 'ghp_e2e_owner-env-token',
      SMTP_HOST: smtpHost,
      SMTP_PORT: smtpPort,
      SMTP_FROM: 'gateway@e2e.test',
      FAKE_UPSTREAM_URL: this.fake,
    };
    for (const [k, v] of Object.entries(this.env)) {
      if (v === undefined) delete env[k];
      else env[k] = v;
    }
    this.proc = spawn(path.join(bin, 'gateway'), [], { cwd: root, env, stdio: ['ignore', 'pipe', 'pipe'] });
    for (const s of [this.proc.stdout!, this.proc.stderr!]) {
      readline.createInterface({ input: s }).on('line', (l) => this.logs.push(l));
    }
    const exited = new Promise<never>((_, reject) =>
      this.proc!.once('exit', (c) => reject(new Error(`gateway exited ${c}:\n${this.logs.join('\n')}`))));
    const deadline = Date.now() + 15_000;
    while (Date.now() < deadline) {
      const ok = await Promise.race([
        fetch(this.url + '/healthz').then((r) => r.ok, () => false),
        exited,
      ]);
      if (ok) {
        exited.catch(() => {}); // later exits (stop/restart) are expected
        return;
      }
      await new Promise((r) => setTimeout(r, 100));
    }
    throw new Error('gateway did not become healthy:\n' + this.logs.join('\n'));
  }

  async stopGateway() {
    if (!this.proc || this.proc.exitCode !== null) return;
    const done = new Promise((r) => this.proc!.once('exit', r));
    this.proc.kill('SIGTERM');
    await done;
  }

  async restart() {
    await this.stopGateway();
    await this.start();
  }

  async stop() {
    await this.stopGateway();
    this.fakeProc?.kill();
    rmSync(this.dataDir, { recursive: true, force: true });
  }

  /** Mail the fake SMTP server received for an address, oldest first. */
  async mail(to: string): Promise<Mail[]> {
    const r = await fetch(`${this.fake}/_mail?to=${encodeURIComponent(to)}`);
    return r.json();
  }

  /** Waits for the next mail to `to` and returns the gateway link in it. */
  async linkFrom(to: string, already = 0): Promise<string> {
    let msgs: Mail[] = [];
    await expect.poll(async () => (msgs = await this.mail(to)).length, { message: `mail to ${to}` }).toBeGreaterThan(already);
    const m = msgs[msgs.length - 1].body.match(/https?:\/\/\S+/);
    if (!m) throw new Error('no link in mail: ' + msgs[msgs.length - 1].body);
    return m[0];
  }
}

/** A virtual passkey authenticator for one page (Chrome's WebAuthn emulation). */
export async function addAuthenticator(page: Page): Promise<CDPSession> {
  const cdp = await page.context().newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: true },
  });
  return cdp;
}

type Fixtures = {
  gatewayEnv: Record<string, string | undefined>;
  gw: Gateway;
};

export const test = base.extend<Fixtures>({
  gatewayEnv: [{}, { option: true }],
  gw: async ({ gatewayEnv }, use, testInfo) => {
    const gw = new Gateway(gatewayEnv);
    await gw.start();
    await use(gw);
    if (testInfo.status !== testInfo.expectedStatus) {
      await testInfo.attach('gateway.log', { body: gw.logs.join('\n'), contentType: 'text/plain' });
    }
    await gw.stop();
  },
  page: async ({ page }, use) => {
    // Confirm prompts ("Disconnect ...?") are accepted, as a user would.
    page.on('dialog', (d) => d.accept());
    await use(page);
  },
});

export { expect };
export type { BrowserContext };
