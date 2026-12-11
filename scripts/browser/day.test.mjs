// SPDX-License-Identifier: AGPL-3.0-or-later
import assert from 'node:assert/strict';
import test from 'node:test';
import { capture, upcoming } from '../../internal/dashboard/static/day.js';

test('one pasted list saves all lines or none, at every capacity', () => {
  for (let n = 0; n <= 40; n++) {
    const tasks = Array.from({length:n}, () => ({text:'Existing',done:true}));
    const widget = {kind:'tasks', tasks};
    const original = structuredClone(widget);
    if (n > 38) {
      assert.throws(() => capture(widget, 'Buy milk\nCoffee'));
      assert.deepEqual(widget, original);
    } else {
      capture(widget, ' Buy milk\r\n\nCoffee ');
      assert.deepEqual(widget.tasks.slice(n), [{text:'Buy milk',done:false},{text:'Coffee',done:false}]);
      assert.deepEqual(widget.tasks.slice(0,n), original.tasks);
    }
  }
});

test('capture preserves note text and refuses unsafe links', () => {
  const note = {kind:'notes',text:'Garden'};
  capture(note,'Water <b>roses</b>');
  assert.equal(note.text, 'Garden\nWater <b>roses</b>');
  const widget = {kind:'links'};
  for (const value of ['javascript:void(0)', '//example.org', 'https://user:pass@example.org', 'data:text/html,x']) {
    assert.throws(() => capture(widget,'Hello',value));
    assert.equal(widget.links,undefined);
  }
  capture(widget,'Hello','https://example.org/');
  assert.deepEqual(widget.links,[{label:'Hello',url:'https://example.org/'}]);
});

test('each page keeps its own day, copied dates collapse, household dates stay separate', () => {
  const now = new Date('2026-12-01T13:00:00Z');
  const countdown = {kind:'countdown',date:'2026-12-02',title:'Depart'};
  const trip = {page:{timeZone:'Pacific/Auckland'},widget:countdown};
  const events = upcoming([trip, trip, {...trip,page:{...trip.page,shared:true}},
    {page:{timeZone:'America/New_York'},widget:countdown},
    {page:{},widget:{kind:'countdown',needsSetup:true}},
    {page:{},widget:{kind:'agenda'},data:{today:'2026-12-01',events:[{date:'2026-11-01',label:'Past'}]}}],now);
  assert.deepEqual(events.map(e => e.label),['Today','Today','Tomorrow']);
});
