/// <reference types="@jlceda/pro-api-types" />
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { runAction } from './actions';

for (const strict of [false, true]) {
 for (const verbose of [false, true]) {
  test(`DRC preserves host verdict: strict=${strict}, verbose=${verbose}`, async () => {
   const g = globalThis as unknown as { eda: unknown }; const old = g.eda;
   const calls: unknown[][] = [];
   g.eda = { sch_Drc: { check: async (...args: unknown[]) => {
    calls.push(args); return args[2] ? [{ type: 'warn', count: 1 }] : !strict;
   } } };
   try {
    const { result: r } = await runAction('schematic.drc.check', { strict, includeVerboseError: verbose });
    assert.equal(r?.passed, !strict); assert.equal(r?.nativePassed, !strict);
    assert.equal(r?.strict, strict); assert.equal(r?.countsAvailable, verbose);
    assert.equal(r?.detailsAvailable, false);
    if (verbose) { assert.equal((r?.summary as { warn: number }).warn, 1); assert.equal(r?.fatal, 0); }
    else { assert.equal(r?.summary, null); assert.equal(r?.fatal, null); }
    assert.deepEqual(calls, verbose ? [[strict,false,true],[strict,false,false]] : [[strict,false,false]]);
   } finally { g.eda = old; }
  });
 }
}
for (const scenario of ['clean','error','boolean-detail','missing-detail','throw','missing-verdict']) {
 test(`DRC result coverage: ${scenario}`, async () => {
  const g = globalThis as unknown as { eda: unknown }; const old = g.eda;
  g.eda = { sch_Drc: { check: async (_s: boolean, _u: boolean, verbose: boolean) => {
   if (scenario === 'throw') throw Error('host failure');
   if (!verbose) return scenario === 'missing-verdict' ? undefined : scenario !== 'error';
   if (scenario === 'missing-detail') return undefined;
   if (scenario === 'boolean-detail') return true;
   return scenario === 'error' ? [{type:'error',count:2}] : [];
  } } };
  try {
   const op = runAction('schematic.drc.check', {});
   if (['throw','missing-detail','missing-verdict'].includes(scenario)) await assert.rejects(op);
   else {
    const {result:r} = await op;
    assert.equal(r?.passed, scenario !== 'error');
    if (scenario === 'boolean-detail') {assert.equal(r?.countsAvailable,false);assert.equal(r?.summary,null);}
    if (scenario === 'clean') {assert.equal(r?.countsAvailable,true);assert.equal(r?.fatal,0);}
    if (scenario === 'error') {assert.equal(r?.fatal,2);assert.equal(r?.detailsAvailable,false);}
   }
  } finally {g.eda=old;}
 });
}

test('DRC flattens V4.1.99 primitives[] detail for SHOWDANDLING/SHOWNC/SHOWCOMPONENTOVERLAP and empty groups', async () => {
 const g = globalThis as unknown as { eda: unknown }; const old = g.eda;
 const rawPayload = [
  {
   type: 'warn',
   rule: 'SHOWDANDLING',
   primitives: [
    { primitiveId: 'p1', sheet: 'MCU', name: '$1N14' },
    { primitiveId: 'p2', sheet: 'POWER', name: 'VBAT_RAW' },
   ],
  },
  {
   type: 'error',
   rule: 'SHOWCOMPONENTOVERLAP',
   primitives: [{ primitiveId: 'p3', sheet: 'S1', name: 'R1' }],
  },
  { type: 'warn', rule: 'SHOWNC', primitives: [] },
 ];
 g.eda = { sch_Drc: { check: async (_s: boolean, _u: boolean, verbose: boolean) => (verbose ? rawPayload : false) } };
 try {
  const { result: r } = await runAction('schematic.drc.check', { strict: false, includeVerboseError: true });
  assert.equal(r?.passed, false);
  assert.equal(r?.nativePassed, false);
  assert.equal(r?.countsAvailable, true);
  assert.equal(r?.detailsAvailable, true);
  assert.deepEqual(r?.summary, { fatal: 0, error: 1, warn: 2, info: 0, unknown: 0, total: 3 });
  assert.equal(r?.fatal, 1);
  const violations = r?.violations as Array<Record<string, unknown>>;
  assert.equal(violations.length, 3);
  assert.equal(violations[0].rule, 'SHOWDANDLING');
  assert.equal(violations[0].sheet, 'MCU');
  assert.equal(violations[0].name, '$1N14');
  assert.deepEqual(violations[0].primitiveIds, ['p1']);
  assert.equal(violations[2].rule, 'SHOWCOMPONENTOVERLAP');
  assert.equal(violations[2].level, 'error');
  assert.deepEqual(r?.raw, rawPayload);
 } finally { g.eda = old; }
});

test('DRC treats empty primitives[] groups as zero violations with detailsAvailable=true', async () => {
 const g = globalThis as unknown as { eda: unknown }; const old = g.eda;
 g.eda = { sch_Drc: { check: async (_s: boolean, _u: boolean, verbose: boolean) => (verbose ? [{ type: 'warn', rule: 'SHOWNC', primitives: [] }] : true) } };
 try {
  const { result: r } = await runAction('schematic.drc.check', {});
  assert.equal(r?.passed, true);
  assert.equal(r?.countsAvailable, true);
  assert.equal(r?.detailsAvailable, true);
  assert.deepEqual(r?.summary, { fatal: 0, error: 0, warn: 0, info: 0, unknown: 0, total: 0 });
  assert.equal((r?.violations as unknown[]).length, 0);
 } finally { g.eda = old; }
});
