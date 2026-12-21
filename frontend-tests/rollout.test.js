'use strict';
// Tests for groupDetailUrl in internal/assets/web/rollout.js. It builds the
// ring-detail redirect URL from a database integer id, so it must reject
// negative, non-integer, non-numeric and unsafe-integer values, and URL-encode
// the result. It is exposed by the guarded test hook.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { createWindow, loadScript } = require('./harness');

function detailUrl(id) {
    const dom = createWindow();
    const hook = loadScript(dom, 'rollout.js');
    return hook.groupDetailUrl(id);
}

test('accepts a valid ring id', () => {
    assert.equal(detailUrl(5), '/web/rings/rollout/5');
    assert.equal(detailUrl(0), '/web/rings/rollout/0');
    assert.equal(detailUrl(123456), '/web/rings/rollout/123456');
});

test('coerces a numeric string', () => {
    assert.equal(detailUrl('7'), '/web/rings/rollout/7');
    assert.equal(detailUrl('1e2'), '/web/rings/rollout/100');
    assert.equal(detailUrl(' 42 '), '/web/rings/rollout/42');
});

test('rejects a negative id', () => {
    assert.equal(detailUrl(-1), null);
    assert.equal(detailUrl('-5'), null);
});

test('rejects a non-integer id', () => {
    assert.equal(detailUrl(3.5), null);
    assert.equal(detailUrl(1.0000000001), null);
});

test('rejects a non-numeric id', () => {
    assert.equal(detailUrl('abc'), null);
    assert.equal(detailUrl(undefined), null);
    assert.equal(detailUrl({}), null);
    assert.equal(detailUrl(NaN), null);
});

test('coerces null/blank to the Orphaned ring (id 0)', () => {
    // Number(null) and Number('') are 0, which is the virtual Orphaned ring; the
    // function keeps that as a valid (lowest-priority) target rather than null.
    assert.equal(detailUrl(null), '/web/rings/rollout/0');
    assert.equal(detailUrl(''), '/web/rings/rollout/0');
});

test('rejects a non-safe or infinite id', () => {
    assert.equal(detailUrl(Infinity), null);
    assert.equal(detailUrl(-Infinity), null);
    // Number.MAX_SAFE_INTEGER is the largest safe integer -> accepted.
    assert.equal(detailUrl(Number.MAX_SAFE_INTEGER), '/web/rings/rollout/' + Number.MAX_SAFE_INTEGER);
    // One past it is not a safe integer -> rejected.
    assert.equal(detailUrl(Number.MAX_SAFE_INTEGER + 1), null);
});

test('encodes the resulting path (no scheme/traversal injection)', () => {
    // The id is coerced with Number() so an attacker string is either a number
    // (digits only) or rejected; it can never inject a scheme or traversal.
    assert.equal(detailUrl('javascript:alert(1)'), null);
    assert.equal(detailUrl('../etc/passwd'), null);
    assert.equal(detailUrl('10 20'), null); // whitespace makes it non-numeric
    assert.doesNotMatch(detailUrl(12) || '', /[^\/a-z0-9]/i);
});
