// SPDX-License-Identifier: AGPL-3.0-or-later
import assert from 'node:assert/strict';
import test from 'node:test';
import { arranged, cardAt, draftChanged, draftFrom, dropOn, edgeScroll, masonry, moveTo } from '../../internal/dashboard/static/arrange.js';

// A small seeded generator so a failure can be replayed.
function random(seed) {
  let state = seed >>> 0 || 1;
  return (limit) => {
    state ^= state << 13; state >>>= 0;
    state ^= state >>> 17;
    state ^= state << 5; state >>>= 0;
    return state % limit;
  };
}

test('masonry fills the shortest columns and leaves no blank space under short cards', () => {
  const { places, height } = masonry([
    { height: 300 }, { height: 100 }, { height: 100 }, { height: 100 }, { height: 100 },
  ], 3, 10);
  assert.deepEqual(places, [
    { column: 0, span: 1, top: 0 }, { column: 1, span: 1, top: 0 }, { column: 2, span: 1, top: 0 },
    { column: 1, span: 1, top: 110 }, { column: 2, span: 1, top: 110 },
  ]);
  assert.equal(height, 300);
});

test('a wide card takes the two adjacent columns that are lowest together', () => {
  const { places } = masonry([{ height: 200 }, { height: 50 }, { height: 60 }, { height: 80, wide: true }], 3, 0);
  assert.deepEqual(places[3], { column: 1, span: 2, top: 60 });
  // Where the gap next to a tall card is too narrow, the wide card goes below it
  // rather than leaving a hole beside the short ones.
  const narrow = masonry([{ height: 50 }, { height: 200 }, { height: 50 }, { height: 80, wide: true }], 3, 0).places[3];
  assert.equal(narrow.top, 200);
});

test('one column ignores wide, and odd inputs stay safe', () => {
  assert.deepEqual(masonry([{ height: 10, wide: true }, { height: 5 }], 1, 4),
    { places: [{ column: 0, span: 1, top: 0 }, { column: 0, span: 1, top: 14 }], height: 19 });
  assert.deepEqual(masonry([], 3, 16), { places: [], height: 0 });
  for (const columns of [0, -2, Number.NaN, 2.7]) {
    const { places } = masonry([{ height: 1 }, { height: 1, wide: true }], columns, 0);
    assert.ok(places.every(({ column, span }) => column >= 0 && column + span <= Math.max(1, Math.floor(columns) || 1)));
  }
  const { places } = masonry([{ height: -40 }, { height: 'tall' }, { height: 10 }], 1, 0);
  assert.deepEqual(places.map(({ top }) => top), [0, 0, 0]);
});

test('masonry property: no overlaps, inside the grid, column order kept, height is the lowest bottom', () => {
  for (let seed = 1; seed <= 400; seed++) {
    const next = random(seed);
    const columns = 1 + next(4);
    const gap = next(3) * 8;
    const items = Array.from({ length: next(25) }, () => ({ height: 20 + next(400), wide: next(3) === 0 }));
    const { places, height } = masonry(items, columns, gap);
    assert.equal(places.length, items.length);
    const boxes = places.map(({ column, span, top }, i) => ({ column, span, top, bottom: top + items[i].height }));
    for (const [i, a] of boxes.entries()) {
      assert.ok(a.column >= 0 && a.column + a.span <= columns, `seed ${seed}: card ${i} leaves the grid`);
      assert.equal(a.span, items[i].wide && columns > 1 ? 2 : 1);
      for (const b of boxes.slice(i + 1)) {
        const sideBySide = a.column + a.span <= b.column || b.column + b.span <= a.column;
        const stacked = a.bottom + gap <= b.top + 1e-9 || b.bottom + gap <= a.top + 1e-9;
        assert.ok(sideBySide || stacked, `seed ${seed}: cards overlap`);
        // A later card never sits above an earlier one in a column they share.
        if (!sideBySide) assert.ok(b.top >= a.bottom, `seed ${seed}: order broken in a column`);
      }
    }
    const lowest = boxes.length ? Math.max(...boxes.map(({ bottom }) => bottom)) : 0;
    assert.equal(height, lowest, `seed ${seed}: height`);
    assert.deepEqual(masonry(items, columns, gap), { places, height }, 'masonry is not deterministic');
  }
});

test('moveTo and dropOn keep every card exactly once', () => {
  for (let seed = 1; seed <= 300; seed++) {
    const next = random(seed);
    const order = Array.from({ length: 1 + next(12) }, (_, i) => `w${i}`);
    const id = order[next(order.length)];
    const target = next(order.length + 4) - 2;
    const moved = moveTo(order, id, target);
    assert.deepEqual([...moved].sort(), [...order].sort());
    assert.equal(moved.indexOf(id), Math.min(Math.max(0, target), order.length - 1));
    const over = order[next(order.length)];
    const dropped = dropOn(order, id, over);
    assert.deepEqual([...dropped].sort(), [...order].sort());
    // The dragged card takes the slot of the card it is over, either way.
    assert.equal(dropped.indexOf(id), order.indexOf(over));
    // Every other card keeps its order.
    assert.deepEqual(dropped.filter((x) => x !== id), order.filter((x) => x !== id));
  }
  assert.deepEqual(moveTo(['a', 'b'], 'gone', 0), ['a', 'b']);
  assert.deepEqual(dropOn(['a', 'b', 'c'], 'a', 'gone'), ['a', 'b', 'c']);
  assert.deepEqual(dropOn(['a', 'b', 'c'], 'a', 'c'), ['b', 'c', 'a']);
  assert.deepEqual(dropOn(['a', 'b', 'c'], 'c', 'a'), ['c', 'a', 'b']);
});

test('a draft applies order and widths and survives widgets added or removed elsewhere', () => {
  const widgets = [{ id: 'a', title: 'A' }, { id: 'b', title: 'B', wide: true }, { id: 'c', title: 'C' }];
  const draft = draftFrom(widgets);
  assert.deepEqual(draft, { order: ['a', 'b', 'c'], wide: ['b'] });
  assert.equal(draftChanged(widgets, draft), false);
  const edited = { order: ['c', 'a', 'b'], wide: ['a'] };
  assert.equal(draftChanged(widgets, edited), true);
  assert.equal(draftChanged(widgets, { order: ['a', 'b', 'c'], wide: ['a'] }), true);
  assert.equal(draftChanged(widgets, { order: ['a', 'b', 'c'], wide: ['b'] }), false);
  assert.deepEqual(arranged(widgets, edited), [{ id: 'c', title: 'C' }, { id: 'a', title: 'A', wide: true }, { id: 'b', title: 'B' }]);
  assert.deepEqual(widgets[1], { id: 'b', title: 'B', wide: true }, 'arranged changed its input');
  // Another tab removed b and added d.
  const elsewhere = [{ id: 'a', title: 'A' }, { id: 'c', title: 'C', wide: true }, { id: 'd', title: 'D', wide: true }];
  assert.deepEqual(arranged(elsewhere, edited).map(({ id, wide }) => id + (wide ? '*' : '')), ['c', 'a*', 'd*']);
});

test('cardAt finds the card under a point and skips the dragged one', () => {
  const rects = new Map([['a', { left: 0, top: 0, width: 100, height: 50 }], ['b', { left: 110, top: 0, width: 100, height: 80 }]]);
  assert.equal(cardAt(rects, 10, 10), 'a');
  assert.equal(cardAt(rects, 150, 70), 'b');
  assert.equal(cardAt(rects, 105, 10), null);
  assert.equal(cardAt(rects, 100, 10), null, 'the right edge belongs to the gap');
  assert.equal(cardAt(rects, 10, 10, 'a'), null);
  assert.equal(cardAt(new Map(), 0, 0), null);
});

test('edge scrolling speeds up toward the edges and is still in the middle', () => {
  assert.equal(edgeScroll(400, 800), 0);
  assert.ok(edgeScroll(0, 800) < edgeScroll(40, 800) && edgeScroll(40, 800) < 0);
  assert.ok(edgeScroll(800, 800) > edgeScroll(760, 800) && edgeScroll(760, 800) > 0);
  assert.equal(edgeScroll(-500, 800), edgeScroll(0, 800), 'speed is capped above the window');
  assert.equal(edgeScroll(5000, 800), edgeScroll(800, 800), 'speed is capped below the window');
});
