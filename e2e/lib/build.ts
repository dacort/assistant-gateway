import { execFileSync } from 'node:child_process';
import path from 'node:path';

export const root = path.resolve(__dirname, '..', '..');
export const bin = path.join(__dirname, '..', '.bin');

// Builds the gateway and the fake upstream once per run, from the working
// tree, so the suite always tests the code you have checked out.
export default function build() {
  for (const [out, pkg] of [['gateway', '.'], ['fakeupstream', './e2e/fakeupstream']]) {
    execFileSync('go', ['build', '-o', path.join(bin, out), pkg], { cwd: root, stdio: 'inherit' });
  }
}
