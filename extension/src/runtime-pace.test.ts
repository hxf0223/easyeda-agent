import assert from 'node:assert/strict';
import { test } from 'node:test';

import { breathe, isBrowserRuntime, paceCanvas, withCommandGroup } from './runtime-pace';

test('isBrowserRuntime detects browser host and falls back to false on missing/throwing API', () => {
	const globals = globalThis as any;
	const orig = globals.eda;
	try {
		globals.eda = { sys_Environment: { isClient: () => false } };
		assert.equal(isBrowserRuntime(), true);

		globals.eda = { sys_Environment: { isClient: () => true } };
		assert.equal(isBrowserRuntime(), false);

		globals.eda = {};
		assert.equal(isBrowserRuntime(), false);

		globals.eda = { sys_Environment: { isClient: () => { throw new Error('boom'); } } };
		assert.equal(isBrowserRuntime(), false);

		delete globals.eda;
		assert.equal(isBrowserRuntime(), false);
	}
	finally {
		if (orig === undefined) delete globals.eda;
		else globals.eda = orig;
	}
});

test('breathe yields via MessageChannel and falls back to setTimeout when unavailable', async () => {
	const globals = globalThis as any;
	const origMC = globals.MessageChannel;
	try {
		let usedMC = false;
		globals.MessageChannel = class FakeMC {
			port1: { onmessage: (() => void) | null; close: () => void };
			port2: { postMessage: () => void; close: () => void };
			constructor() {
				this.port1 = { onmessage: null, close: () => {} };
				this.port2 = {
					postMessage: () => {
						usedMC = true;
						queueMicrotask(() => this.port1.onmessage?.());
					},
					close: () => {},
				};
			}
		};
		await breathe();
		assert.equal(usedMC, true);

		delete globals.MessageChannel;
		await breathe(); // falls back to setTimeout(0)
	}
	finally {
		if (origMC === undefined) delete globals.MessageChannel;
		else globals.MessageChannel = origMC;
	}
});

test('paceCanvas yields only in browser runtime', async () => {
	const globals = globalThis as any;
	const origEda = globals.eda;
	const origMC = globals.MessageChannel;
	let yielded = 0;
	try {
		globals.MessageChannel = class FakeMC {
			port1 = { onmessage: null as (() => void) | null, close: () => {} };
			port2 = {
				postMessage: () => {
					yielded++;
					queueMicrotask(() => this.port1.onmessage?.());
				},
				close: () => {},
			};
		};
		globals.eda = { sys_Environment: { isClient: () => true } };
		await paceCanvas();
		assert.equal(yielded, 0);

		globals.eda = { sys_Environment: { isClient: () => false } };
		await paceCanvas();
		assert.equal(yielded, 1);
	}
	finally {
		if (origEda === undefined) delete globals.eda;
		else globals.eda = origEda;
		if (origMC === undefined) delete globals.MessageChannel;
		else globals.MessageChannel = origMC;
	}
});

test('withCommandGroup handles commit, rollback on error, false commit warning, and fallback', async () => {
	const globals = globalThis as any;
	const orig = globals.eda;
	try {
		// 1. Missing API -> graceful fallback
		globals.eda = { pcb_Document: {} };
		const fb = await withCommandGroup('fb', async () => 42);
		assert.deepEqual(fb, { value: 42, usedCommandGroup: false, committed: null });

		// 2. Supported & commit returns true
		const events: string[] = [];
		globals.eda = {
			pcb_Document: {
				beginCommandGroup: async (label: string) => { events.push(`begin:${label}`); return { groupId: 'g1' }; },
				commitCommandGroup: async (gid: string) => { events.push(`commit:${gid}`); return true; },
				rollbackCommandGroup: async (gid: string) => { events.push(`rollback:${gid}`); return true; },
			},
		};
		const ok = await withCommandGroup('ok-op', async () => 'done');
		assert.deepEqual(ok, { value: 'done', usedCommandGroup: true, committed: true });
		assert.deepEqual(events, ['begin:ok-op', 'commit:g1']);

		// 3. Throw inside fn -> automatic rollback and rethrow
		events.length = 0;
		globals.eda = {
			pcb_Document: {
				beginCommandGroup: async () => { events.push('begin'); return 'g2'; },
				commitCommandGroup: async () => { events.push('commit'); return true; },
				rollbackCommandGroup: async (gid: string) => { events.push(`rollback:${gid}`); return true; },
			},
		};
		await assert.rejects(
			() => withCommandGroup('fail-op', async () => { throw new Error('inner-boom'); }),
			/inner-boom/,
		);
		assert.deepEqual(events, ['begin', 'rollback:g2']);

		// 4. commitCommandGroup returns false -> explicit unverified warning
		globals.eda = {
			pcb_Document: {
				beginCommandGroup: async () => 'g3',
				commitCommandGroup: async () => false,
				rollbackCommandGroup: async () => true,
			},
		};
		const bad = await withCommandGroup('false-commit', async () => 'partial');
		assert.equal(bad.value, 'partial');
		assert.equal(bad.usedCommandGroup, true);
		assert.equal(bad.committed, false);
		assert.match(bad.warning ?? '', /commitCommandGroup returned false/);
	}
	finally {
		if (orig === undefined) delete globals.eda;
		else globals.eda = orig;
	}
});
