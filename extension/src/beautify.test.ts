/// <reference types="@jlceda/pro-api-types" />
import assert from 'node:assert/strict';
import { test } from 'node:test';

import { runBeautify } from './beautify';

interface MockLine {
	id: string;
	net: string;
	layer: number;
	x1: number;
	y1: number;
	x2: number;
	y2: number;
	width: number;
	locked?: boolean;
}

function wrapLine(l: MockLine) {
	return {
		getState_PrimitiveId: () => l.id,
		getState_Net: () => l.net,
		getState_Layer: () => l.layer,
		getState_StartX: () => l.x1,
		getState_StartY: () => l.y1,
		getState_EndX: () => l.x2,
		getState_EndY: () => l.y2,
		getState_LineWidth: () => l.width,
		getState_PrimitiveLock: () => Boolean(l.locked),
	};
}

test('runBeautify deletes stale-ID renamed copper via fresh geometry matching and reports false commit warning', async () => {
	const globals = globalThis as any;
	const origEda = globals.eda;
	const origMC = globals.MessageChannel;

	let nextId = 100;
	let readCount = 0;
	let yielded = 0;
	let lines: MockLine[] = [
		{ id: 'old-1', net: 'SIG', layer: 1, x1: 0, y1: 0, x2: 100, y2: 0, width: 10 },
		{ id: 'old-2', net: 'SIG', layer: 1, x1: 100, y1: 0, x2: 100, y2: 100, width: 10 },
	];
	const arcs: MockLine[] = [];
	const commands: string[] = [];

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

	globals.eda = {
		sys_Environment: { isClient: () => false },
		pcb_Document: {
			beginCommandGroup: async (label: string) => { commands.push(`begin:${label}`); return 'cg-1'; },
			commitCommandGroup: async () => { commands.push('commit:false'); return false; },
			rollbackCommandGroup: async () => { commands.push('rollback'); return true; },
		},
		pcb_Drc: {
			getAllDifferentialPairs: async () => [],
			getAllEqualLengthNetGroups: async () => [],
			check: async () => [],
		},
		pcb_PrimitiveLine: {
			getAll: async (net?: string) => {
				readCount++;
				// Before delete runs (second read), simulate host re-assigning IDs to old segments.
				if (readCount === 2) {
					lines = lines.map(l => ({ ...l, id: l.id.replace('old-', 'reassigned-') }));
				}
				return lines
					.filter(l => !net || l.net === net)
					.map(wrapLine);
			},
			delete: async (ids: string[]) => {
				const del = new Set(ids);
				lines = lines.filter(l => !del.has(l.id));
				return true;
			},
			create: async (net: string, layer: number, x1: number, y1: number, x2: number, y2: number, width: number) => {
				const id = `new-l-${nextId++}`;
				lines.push({ id, net, layer, x1, y1, x2, y2, width });
				return id;
			},
		},
		pcb_PrimitiveArc: {
			getAll: async (net?: string) => arcs.filter(a => !net || a.net === net).map(wrapLine),
			delete: async (ids: string[]) => {
				const del = new Set(ids);
				for (let i = arcs.length - 1; i >= 0; i--) {
					if (del.has(arcs[i].id)) arcs.splice(i, 1);
				}
				return true;
			},
			create: async (net: string, layer: number, x1: number, y1: number, x2: number, y2: number, _angle: number, width: number) => {
				const id = `new-a-${nextId++}`;
				arcs.push({ id, net, layer, x1, y1, x2, y2, width });
				return id;
			},
		},
	};

	try {
		const summary = await runBeautify({
			scope: 'all',
			cornerRadiusRatio: 3,
			forceArc: false,
			mergeTransitionSegments: false,
			protectDifferentialAndEqualLength: false,
			enableDrc: false,
			drcIgnoreCopperPour: true,
			drcRetryCount: 2,
			rebuildPour: false,
			dryRun: false,
		});

		assert.equal(summary.paths, 1);
		assert.equal(summary.arcsCreated, 1);
		assert.equal(summary.linesCreated, 2);
		assert.equal(summary.commandGroupUsed, true);
		assert.equal(summary.commandGroupCommitted, false);
		assert.ok((summary.warnings ?? []).some(w => w.includes('commitCommandGroup returned false')));
		assert.ok(yielded > 0, 'browser runtime must yield via MessageChannel');
		assert.deepEqual(commands, ['begin:easyeda pcb.beautify', 'commit:false']);
		// No reassigned old tracks should survive.
		assert.equal(lines.some(l => l.id.startsWith('reassigned-')), false);
		assert.equal(lines.length, 2);
		assert.equal(arcs.length, 1);
	}
	finally {
		if (origEda === undefined) delete globals.eda;
		else globals.eda = origEda;
		if (origMC === undefined) delete globals.MessageChannel;
		else globals.MessageChannel = origMC;
	}
});
