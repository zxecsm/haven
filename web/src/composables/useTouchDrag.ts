/**
 * 触摸屏长按拖拽兜底。
 *
 * 桌面继续使用原生 HTML5 拖拽；触摸端没有可靠的 dragstart，所以这里用
 * Pointer Events + 合成 DragEvent 复用各页面已有的 @dragstart/@dragover/@drop 逻辑。
 */
let installed = false;

export function installTouchDrag(): void {
  if (installed || typeof window === 'undefined' || typeof DataTransfer === 'undefined') return;
  installed = true;

  const LONG_PRESS_MS = 350;
  const MOVE_CANCEL_PX = 8;
  const EDGE_SCROLL_PX = 60;

  let source: HTMLElement | null = null;
  let pressTimer: number | null = null;
  let startX = 0;
  let startY = 0;
  let lastX = 0;
  let lastY = 0;
  let offsetX = 0;
  let offsetY = 0;
  let pointerId = -1;
  let dataTransfer: DataTransfer | null = null;
  let ghost: HTMLElement | null = null;
  let hovered: HTMLElement | null = null;
  let hoverAccepted = false;
  let scrollElement: HTMLElement | null = null;
  let scrollFrame = 0;
  let dragging = false;

  function clearPressTimer(): void {
    if (pressTimer !== null) {
      window.clearTimeout(pressTimer);
      pressTimer = null;
    }
  }

  function findScrollParent(element: HTMLElement): HTMLElement | null {
    let parent = element.parentElement;
    while (parent && parent !== document.body) {
      const style = getComputedStyle(parent);
      const scrollY =
        /(auto|scroll)/.test(style.overflowY) && parent.scrollHeight > parent.clientHeight;
      const scrollX =
        /(auto|scroll)/.test(style.overflowX) && parent.scrollWidth > parent.clientWidth;
      if (scrollY || scrollX) return parent;
      parent = parent.parentElement;
    }
    return null;
  }

  function makeGhost(element: HTMLElement): HTMLElement {
    const rect = element.getBoundingClientRect();
    const clone = element.cloneNode(true) as HTMLElement;
    clone.classList.add('touch-drag-ghost');
    clone.style.width = `${rect.width}px`;
    clone.style.height = `${rect.height}px`;
    clone.style.left = `${lastX - (startX - rect.left)}px`;
    clone.style.top = `${lastY - (startY - rect.top)}px`;
    document.body.appendChild(clone);
    return clone;
  }

  function createDragEvent(type: string, x = lastX, y = lastY): DragEvent {
    return new DragEvent(type, {
      bubbles: true,
      cancelable: true,
      composed: true,
      clientX: x,
      clientY: y,
      dataTransfer,
    });
  }

  function updateHover(x: number, y: number): void {
    if (!dragging || !dataTransfer) return;
    if (ghost) ghost.style.display = 'none';
    const element = document.elementFromPoint(x, y);
    if (ghost) ghost.style.display = '';
    if (!(element instanceof HTMLElement)) return;

    if (hovered !== element) {
      if (hovered) hovered.dispatchEvent(createDragEvent('dragleave', x, y));
      hovered = element;
      element.dispatchEvent(createDragEvent('dragenter', x, y));
    }

    const overEvent = createDragEvent('dragover', x, y);
    element.dispatchEvent(overEvent);
    hoverAccepted = overEvent.defaultPrevented;
  }

  function autoScroll(): void {
    scrollFrame = 0;
    if (!dragging || !scrollElement) return;
    const rect = scrollElement.getBoundingClientRect();
    const horizontal =
      scrollElement.scrollWidth > scrollElement.clientWidth &&
      scrollElement.scrollWidth / Math.max(1, scrollElement.clientWidth) >
        scrollElement.scrollHeight / Math.max(1, scrollElement.clientHeight);

    let dx = 0;
    let dy = 0;
    if (horizontal) {
      if (lastX < rect.left + EDGE_SCROLL_PX) {
        dx = -Math.ceil((rect.left + EDGE_SCROLL_PX - lastX) / 5);
      } else if (lastX > rect.right - EDGE_SCROLL_PX) {
        dx = Math.ceil((lastX - (rect.right - EDGE_SCROLL_PX)) / 5);
      }
      dx = Math.max(-20, Math.min(20, dx));
    } else {
      if (lastY < rect.top + EDGE_SCROLL_PX) {
        dy = -Math.ceil((rect.top + EDGE_SCROLL_PX - lastY) / 5);
      } else if (lastY > rect.bottom - EDGE_SCROLL_PX) {
        dy = Math.ceil((lastY - (rect.bottom - EDGE_SCROLL_PX)) / 5);
      }
      dy = Math.max(-20, Math.min(20, dy));
    }

    if (dx !== 0 || dy !== 0) {
      scrollElement.scrollBy(dx, dy);
      updateHover(lastX, lastY);
    }
    scrollFrame = requestAnimationFrame(autoScroll);
  }

  function beginDrag(): void {
    if (!source || !source.isConnected) return;
    dragging = true;
    clearPressTimer();
    navigator.vibrate?.(10);
    dataTransfer = new DataTransfer();
    scrollElement = findScrollParent(source);
    const rect = source.getBoundingClientRect();
    offsetX = startX - rect.left;
    offsetY = startY - rect.top;
    lastX = startX;
    lastY = startY;

    source.classList.add('touch-drag-source');
    document.body.classList.add('touch-drag-active');
    document.addEventListener('contextmenu', preventContextMenu, true);
    source.dispatchEvent(createDragEvent('dragstart', startX, startY));
    ghost = makeGhost(source);
    if (ghost) {
      ghost.style.left = `${lastX - offsetX}px`;
      ghost.style.top = `${lastY - offsetY}px`;
    }
    updateHover(startX, startY);
    scrollFrame = requestAnimationFrame(autoScroll);
  }

  function preventScroll(event: TouchEvent): void {
    if (dragging) event.preventDefault();
  }

  function preventContextMenu(event: Event): void {
    if (dragging) event.preventDefault();
  }

  function cleanup(sendDragEnd = true): void {
    clearPressTimer();
    if (sendDragEnd && source) {
      source.dispatchEvent(createDragEvent('dragend'));
    }
    if (scrollFrame) {
      cancelAnimationFrame(scrollFrame);
      scrollFrame = 0;
    }
    document.removeEventListener('touchmove', preventScroll);
    document.removeEventListener('contextmenu', preventContextMenu, true);
    if (ghost) {
      ghost.remove();
      ghost = null;
    }
    if (source) source.classList.remove('touch-drag-source');
    document.body.classList.remove('touch-drag-active');
    if (hovered) {
      hovered.dispatchEvent(createDragEvent('dragleave'));
      hovered = null;
    }
    hoverAccepted = false;
    dataTransfer = null;
    dragging = false;
    source = null;
    scrollElement = null;
    pointerId = -1;
  }

  function suppressNextClick(): void {
    const suppress = (event: MouseEvent) => {
      event.preventDefault();
      event.stopPropagation();
      window.removeEventListener('click', suppress, true);
    };
    window.addEventListener('click', suppress, true);
    window.setTimeout(() => {
      window.removeEventListener('click', suppress, true);
    }, 400);
  }

  function onPointerDown(event: PointerEvent): void {
    if (event.pointerType === 'mouse' || !event.isPrimary) return;
    if (
      event.target instanceof Element &&
      event.target.closest('input, textarea, select, [data-no-touch-drag]')
    ) {
      return;
    }
    const element =
      event.target instanceof Element
        ? (event.target.closest('[draggable="true"]') as HTMLElement | null)
        : null;
    if (!element) return;

    source = element;
    pointerId = event.pointerId;
    startX = event.clientX;
    startY = event.clientY;
    lastX = startX;
    lastY = startY;
    clearPressTimer();
    pressTimer = window.setTimeout(beginDrag, LONG_PRESS_MS);
    document.removeEventListener('touchmove', preventScroll);
    window.addEventListener('touchmove', preventScroll, { passive: false });
  }

  function onPointerMove(event: PointerEvent): void {
    if (event.pointerId !== pointerId) return;
    if (!dragging) {
      if (Math.hypot(event.clientX - startX, event.clientY - startY) > MOVE_CANCEL_PX) {
        clearPressTimer();
        document.removeEventListener('touchmove', preventScroll);
        source = null;
        pointerId = -1;
      }
      return;
    }

    if (event.cancelable) event.preventDefault();
    lastX = event.clientX;
    lastY = event.clientY;
    if (ghost) {
      ghost.style.left = `${lastX - offsetX}px`;
      ghost.style.top = `${lastY - offsetY}px`;
    }
    updateHover(lastX, lastY);
  }

  function onPointerUp(event: PointerEvent): void {
    if (event.pointerId !== pointerId) return;
    if (!dragging) {
      cleanup(false);
      return;
    }
    const target = hovered;
    const accepted = hoverAccepted;
    if (target && accepted && dataTransfer) {
      target.dispatchEvent(createDragEvent('drop', lastX, lastY));
    }
    suppressNextClick();
    cleanup(true);
  }

  function onPointerCancel(event: PointerEvent): void {
    if (event.pointerId !== pointerId) return;
    cleanup(true);
  }

  document.addEventListener('pointerdown', onPointerDown, true);
  window.addEventListener('pointermove', onPointerMove, { passive: false });
  window.addEventListener('pointerup', onPointerUp, true);
  window.addEventListener('pointercancel', onPointerCancel, true);
}
