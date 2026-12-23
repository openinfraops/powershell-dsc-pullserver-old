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

// Item 6 — the manual-promotion "Approve promotion" / "Undo approval" buttons
// are driven by approvalButtonVisibility, a pure function so the test can assert
// the visibility rules (button only in manual_wait; undo only when open through
// an approval, not a force) without a full DOM.
function approvalVisibility(gate) {
    const dom = createWindow();
    const hook = loadScript(dom, 'rollout.js');
    return hook.approvalButtonVisibility(gate);
}

test('approve button is shown only in manual_wait', () => {
    // Objects returned from the jsdom realm have a different Object.prototype, so
    // compare the individual booleans rather than deepStrictEqual.
    const expect = (gate, approve, unapprove) => {
        const v = approvalVisibility(gate);
        assert.equal(v.approve, approve, gate.state + ' approve');
        assert.equal(v.unapprove, unapprove, gate.state + ' unapprove');
    };
    expect({ state: 'manual_wait' }, true, false);
    expect({ state: 'closed' }, false, false);
    expect({ state: 'open' }, false, false);
    expect({ state: 'forced_open' }, false, false);
    expect({ state: 'frozen' }, false, false);
});

test('undo approval is shown only when open through an approval, not a force', () => {
    const expect = (gate, approve, unapprove) => {
        const v = approvalVisibility(gate);
        assert.equal(v.approve, approve);
        assert.equal(v.unapprove, unapprove);
    };
    // Open through an approval -> undo available.
    expect({ state: 'open', approved_by: 'admin@x', approved_version: 'v' }, false, true);
    // Open through a force (no approved_by, forced_by set) -> no undo (it is a force).
    expect({ state: 'open', forced_by: 'admin@x' }, false, false);
    // Not open -> no undo (even with a stale approved_by).
    expect({ state: 'manual_wait', approved_by: 'admin@x' }, true, false);
});

function validatedCell(prog) {
    const dom = createWindow();
    const hook = loadScript(dom, 'rollout.js');
    return hook.validatedCell(prog);
}

test('validatedCell shows the ratio and a pre-enrolled badge', () => {
    const td = validatedCell({ validated: 3, total: 5, not_enrolled: 2, not_enrolled_names: ['n1', 'n2'] });
    // The ratio is the first text node; the badge text is appended afterwards.
    assert.equal(td.firstChild.textContent, '3/5');
    const badge = td.querySelector('span.badge');
    assert.ok(badge, 'expected a pre-enrolled badge');
    assert.equal(badge.textContent, '2 pre-enrolled');
    assert.match(badge.title, /n1, n2 not counted/);
});

test('validatedCell omits the badge when there is no pre-enrolled node', () => {
    const td = validatedCell({ validated: 3, total: 5, not_enrolled: 0, not_enrolled_names: [] });
    assert.equal(td.textContent, '3/5');
    assert.equal(td.querySelector('span.badge'), null);
});

// The ring-detail recap must read the LIVE progress (the same source as the ring
// list), not the materialized gate counters which used to stay at 0 (item 4).
function gateRecapBody() {
    return '<span id="rd-state"></span><span id="rd-members"></span>' +
        '<span id="rd-percent"></span><span id="rd-gate-percent"></span>' +
        '<span id="rd-forced"></span><div id="rd-blocking"></div>';
}

function renderGate(g) {
    const dom = createWindow({ body: gateRecapBody() });
    const hook = loadScript(dom, 'rollout.js');
    hook.renderGate(g);
    return dom.window.document;
}

test('renderGate uses live progress for members and ring validation', () => {
    // A ring whose list shows 3/6 must NOT show 0/0/0 or "N/A" on the detail.
    const doc = renderGate({
        gate: { state: 'closed', percent: 100, forced_by: '' },
        progress: { applied: 3, validated: 3, total: 6 }
    });
    assert.equal(doc.getElementById('rd-members').textContent, '3 applied / 3 validated / 6 total');
    // Ring validation (validated/total) is 50%, distinct from the gate's 100%%.
    assert.equal(doc.getElementById('rd-percent').textContent, '50%');
    assert.equal(doc.getElementById('rd-gate-percent').textContent, '100%');
});

test('renderGate shows N/A for an empty ring', () => {
    const doc = renderGate({
        gate: { state: 'closed', percent: 0, forced_by: '' },
        progress: { applied: 0, validated: 0, total: 0 }
    });
    assert.equal(doc.getElementById('rd-members').textContent, '0 applied / 0 validated / 0 total');
    assert.equal(doc.getElementById('rd-percent').textContent, 'N/A');
    assert.equal(doc.getElementById('rd-gate-percent').textContent, '0%');
});
