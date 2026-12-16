// SPDX-License-Identifier: AGPL-3.0-or-later

// Widget arrangement: a masonry layout that keeps the saved order, and a
// draft of order and sizes that Arrange edits and saves once on Done.
// The functions above the drag controller touch no DOM so node tests can
// run them.

// masonry places items in order, each in the columns that are shortest so
// far, so short cards leave no blank space under them. A wide item takes
// two adjacent columns. It returns each item's column, span and top, and
// the height of the tallest column. Ties go to the leftmost columns, so
// equal heights fill a row from left to right.
export function masonry(items, columns, gap = 0) {
  const count = Math.max(1, Math.floor(columns) || 1);
  const heights = new Array(count).fill(0);
  const places = items.map(({ height, wide }) => {
    const span = wide && count > 1 ? 2 : 1;
    let column = 0;
    let top = Infinity;
    for (let start = 0; start + span <= count; start++) {
      const level = Math.max(...heights.slice(start, start + span));
      if (level < top) {
        top = level;
        column = start;
      }
    }
    const bottom = top + Math.max(0, Number(height) || 0);
    for (let i = column; i < column + span; i++) heights[i] = bottom + gap;
    return { column, span, top };
  });
  const tallest = Math.max(...heights);
  return { places, height: items.length ? tallest - gap : 0 };
}

// moveTo returns order with id moved to index target, clamped to the list.
export function moveTo(order, id, target) {
  const from = order.indexOf(id);
  if (from < 0) return [...order];
  const next = order.filter((item) => item !== id);
  next.splice(Math.min(Math.max(0, target), next.length), 0, id);
  return next;
}

// dropOn moves the dragged card into the slot of the card it is held over:
// that card and the ones between shift one place toward where the dragged
// card came from. It reads the same whichever way the card travels.
export function dropOn(order, dragged, over) {
  const target = order.indexOf(over);
  if (target < 0 || dragged === over) return [...order];
  return moveTo(order, dragged, target);
}

export function draftFrom(widgets) {
  return { order: widgets.map(({ id }) => id), wide: widgets.filter(({ wide }) => wide).map(({ id }) => id) };
}

export function draftChanged(widgets, draft) {
  const before = draftFrom(widgets);
  return before.order.join('\n') !== draft.order.join('\n') ||
    [...before.wide].sort().join('\n') !== [...draft.wide].sort().join('\n');
}

// arranged applies a draft to a list of widgets. Widgets the draft does not
// know, such as ones added in another tab, keep their place at the end, and
// ids the draft names that are gone are skipped.
export function arranged(widgets, draft) {
  const byID = new Map(widgets.map((widget) => [widget.id, widget]));
  const wide = new Set(draft.wide);
  const listed = draft.order.filter((id) => byID.has(id));
  const rest = widgets.map(({ id }) => id).filter((id) => !draft.order.includes(id));
  return [...listed, ...rest].map((id) => {
    const widget = byID.get(id);
    const next = { ...widget };
    if (draft.order.includes(id)) {
      if (wide.has(id)) next.wide = true;
      else delete next.wide;
    }
    return next;
  });
}

// cardAt finds which card a point in grid coordinates is over, from the
// rectangles the layout gave each card, leaving out the dragged one.
export function cardAt(rects, x, y, skip) {
  for (const [id, rect] of rects) {
    if (id === skip) continue;
    if (x >= rect.left && x < rect.left + rect.width && y >= rect.top && y < rect.top + rect.height) return id;
  }
  return null;
}

// edgeScroll is how far to scroll for a pointer at y in a viewport of the
// given height: faster the closer it is to the top or bottom edge.
export function edgeScroll(y, viewport, edge = 56, fastest = 18) {
  if (y < edge) return -Math.ceil(fastest * (edge - Math.max(0, y)) / edge);
  if (y > viewport - edge) return Math.ceil(fastest * (Math.min(viewport, y) - (viewport - edge)) / edge);
  return 0;
}

const reducedMotion = () => globalThis.matchMedia?.('(prefers-reduced-motion: reduce)').matches;

// layoutCards positions every card in grid. CSS sizes and places a card
// across from its --span and --col and the grid's --columns, clamped to
// the grid, so a change of column count never pushes a card off the side
// before this runs again. This sets each span first, reads the heights at
// those widths, then sets each column and top. It returns each card's
// rectangle in grid coordinates.
export function layoutCards(grid, { animate = false } = {}) {
  const cards = [...grid.children].filter((node) => node.classList.contains('card'));
  grid.classList.toggle('masonry', cards.length > 0);
  const rects = new Map();
  if (!cards.length) {
    grid.style.height = '';
    return rects;
  }
  const style = getComputedStyle(grid);
  const columns = Number.parseInt(style.getPropertyValue('--columns'), 10) || 1;
  const gap = Number.parseFloat(style.columnGap) || 0;
  const width = grid.clientWidth;
  const column = (width - gap * (columns - 1)) / columns;
  const spanOf = (card) => (card.classList.contains('wide') && columns > 1 ? 2 : 1);
  for (const card of cards) card.style.setProperty('--span', String(spanOf(card)));
  const items = cards.map((card) => ({ height: card.offsetHeight, wide: spanOf(card) === 2 }));
  const { places, height } = masonry(items, columns, gap);
  const moving = animate && !reducedMotion();
  cards.forEach((card, index) => {
    const { column: at, span, top } = places[index];
    const left = at * (column + gap);
    rects.set(card.dataset.id, { left, top, width: span * column + (span - 1) * gap, height: items[index].height });
    card.classList.toggle('settling', moving);
    card.style.setProperty('--col', String(at));
    card.style.setProperty('--top', `${top}px`);
  });
  grid.style.height = `${height}px`;
  return rects;
}

// dragCards lets a pointer move cards while arranging. A mouse or pen can
// drag a card from anywhere outside its buttons; touch drags from the grip,
// so a finger elsewhere still scrolls the page. While a card is held over
// another it takes that card's place, and the layout shows the result.
// onMove receives the new order; onDrop the final order, or null when the
// drag was cancelled with Escape or by the browser.
export function dragCards(grid, { order, rects, onMove, onDrop }) {
  let drag = null;

  // The slot marks where the held card will land: its place in the layout,
  // which moves as the other cards make room.
  function placeSlot() {
    const home = rects().get(drag.id);
    if (!home || !drag.slot) return;
    drag.slot.style.width = `${home.width}px`;
    drag.slot.style.height = `${home.height}px`;
    drag.slot.style.translate = `${home.left}px ${home.top}px`;
  }

  function point(event) {
    const box = grid.getBoundingClientRect();
    return { x: event.clientX - box.left, y: event.clientY - box.top };
  }

  function follow() {
    const { x, y } = drag.at;
    // The card keeps its own slot while it is held, so the shift is
    // measured from there.
    const home = rects().get(drag.id) ?? { left: 0, top: 0 };
    drag.card.style.transform = `translate(${x - drag.offset.x - home.left}px, ${y - drag.offset.y - home.top}px)`;
    const over = cardAt(rects(), x, y, drag.id);
    if (!over) {
      drag.last = null;
      return;
    }
    if (over === drag.last) return;
    drag.last = over;
    const next = dropOn(order(), drag.id, over);
    if (next.join('\n') !== order().join('\n')) {
      onMove(next);
      placeSlot();
    }
  }

  function scroll() {
    if (!drag) return;
    const step = edgeScroll(drag.clientY, innerHeight);
    if (step && drag.started) {
      scrollBy(0, step);
      drag.at = point({ clientX: drag.clientX, clientY: drag.clientY });
      follow();
    }
    drag.frame = requestAnimationFrame(scroll);
  }

  function finish(cancelled) {
    if (!drag) return;
    const { card, started, before, pointer, slot } = drag;
    slot?.remove();
    cancelAnimationFrame(drag.frame);
    if (card.hasPointerCapture?.(pointer)) card.releasePointerCapture(pointer);
    drag = null;
    card.classList.remove('dragging');
    card.style.transform = '';
    grid.classList.remove('dragging-card');
    grid.style.minHeight = '';
    if (started) onDrop(cancelled ? before : order(), cancelled);
  }

  function down(event) {
    const card = event.target.closest?.('.card');
    if (!card || !grid.contains(card) || drag || event.button !== 0) return;
    const onGrip = Boolean(event.target.closest('.grip'));
    if (event.pointerType === 'touch' ? !onGrip : (!onGrip && event.target.closest('button, a, input, select, textarea'))) return;
    const at = point(event);
    const rect = rects().get(card.dataset.id);
    if (!rect) return;
    drag = {
      card, id: card.dataset.id, pointer: event.pointerId, at, start: at, started: false, last: null,
      offset: { x: at.x - rect.left, y: at.y - rect.top }, before: [...order()],
      clientX: event.clientX, clientY: event.clientY, frame: 0,
    };
    card.setPointerCapture?.(event.pointerId);
    if (onGrip) event.preventDefault();
    drag.frame = requestAnimationFrame(scroll);
  }

  function move(event) {
    if (!drag || event.pointerId !== drag.pointer) return;
    drag.at = point(event);
    drag.clientX = event.clientX;
    drag.clientY = event.clientY;
    if (!drag.started) {
      if (Math.hypot(drag.at.x - drag.start.x, drag.at.y - drag.start.y) < 4) return;
      drag.started = true;
      drag.card.classList.add('dragging');
      grid.classList.add('dragging-card');
      // A move can make the grid shorter. Holding its height until the drop
      // keeps the page from scrolling under the pointer.
      grid.style.minHeight = `${grid.getBoundingClientRect().height}px`;
      drag.slot = document.createElement('div');
      drag.slot.className = 'drop-slot';
      drag.slot.setAttribute('aria-hidden', 'true');
      grid.prepend(drag.slot);
      placeSlot();
    }
    event.preventDefault();
    follow();
  }

  const up = (event) => { if (drag && event.pointerId === drag.pointer) finish(false); };
  const cancel = (event) => { if (drag && event.pointerId === drag.pointer) finish(true); };
  const key = (event) => {
    if (event.key === 'Escape' && drag?.started) {
      event.preventDefault();
      event.stopPropagation();
      finish(true);
    }
  };
  grid.addEventListener('pointerdown', down);
  grid.addEventListener('pointermove', move);
  grid.addEventListener('pointerup', up);
  grid.addEventListener('pointercancel', cancel);
  document.addEventListener('keydown', key, true);
  return {
    get active() { return Boolean(drag?.started); },
    stop() {
      finish(true);
      grid.removeEventListener('pointerdown', down);
      grid.removeEventListener('pointermove', move);
      grid.removeEventListener('pointerup', up);
      grid.removeEventListener('pointercancel', cancel);
      document.removeEventListener('keydown', key, true);
    },
  };
}
