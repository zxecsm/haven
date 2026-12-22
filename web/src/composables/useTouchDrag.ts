import {
  isLongPressSelectActive,
  LONG_PRESS_EVENT,
  LONG_PRESS_MS,
  suppressClickWithin,
} from '@/utils/longPress';

/**
 * 触摸屏长按拖拽兜底。
 *
 * 桌面继续使用原生 HTML5 拖拽；触摸端没有可靠的 dragstart，所以这里用
 * Pointer Events + 合成 DragEvent 复用各页面已有的 @dragstart/@dragover/@drop 逻辑。
 *
 * 未进入多选时，长按到点直接开始拖拽（不触发多选）；
 * 已进入多选且存在选中项（批量操作栏已出现）时，长按到点先派发 haven-long-press
 * 作为 Shift 区间选择，手指继续移动才转为拖拽。
 */
let installed = false;
let lastPointerType = 'mouse';

/** 最近一次指针按下是否来自触摸 / 触控笔，用来让触摸点击沿用桌面端的修饰键逻辑 */
export function isTouchPointer(): boolean {
  return lastPointerType !== 'mouse';
}

export function installTouchDrag(): void {
  if (installed || typeof window === 'undefined' || typeof DataTransfer === 'undefined') return;
  installed = true;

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
  /** 拖拽开始时滚容器 / 列表祖先的稳定引用，源节点被虚拟列表卸载后用它派发 dragend */
  let dragEndHost: HTMLElement | null = null;
  /** 指针是否已显式捕获到稳定的 documentElement 上 */
  let pointerCaptured = false;
  /**
   * 最初按下的触摸目标。触摸事件始终派发给 touchstart 的原始目标，
   * 即使该节点被虚拟列表卸载；只在 window 上拦截 touchmove 会收不到事件，
   * 导致浏览器接管为原生滚动并触发 pointercancel。
   */
  let touchMoveTarget: Element | null = null;
  let scrollFrame = 0;
  let dragging = false;
  let pressFired = false;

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

    const previous = hovered;
    if (!(element instanceof HTMLElement)) {
      if (previous) previous.dispatchEvent(createDragEvent('dragleave', x, y));
      hovered = null;
      hoverAccepted = false;
      return;
    }

    if (previous !== element) {
      if (previous) previous.dispatchEvent(createDragEvent('dragleave', x, y));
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

  function notifyLongPress(): void {
    if (!source || !source.isConnected) return;
    pressFired = true;
    try {
      navigator.vibrate?.(10);
    } catch {
      // 部分浏览器在无用户手势或权限受限时会抛错，忽略即可
    }
    document.addEventListener('contextmenu', preventContextMenu, true);
    source.dispatchEvent(
      new CustomEvent(LONG_PRESS_EVENT, {
        bubbles: true,
        composed: true,
        detail: { clientX: startX, clientY: startY },
      }),
    );
  }

  function beginDrag(): void {
    if (!source || !source.isConnected) return;
    dragging = true;
    clearPressTimer();
    dataTransfer = new DataTransfer();
    scrollElement = findScrollParent(source);
    dragEndHost = scrollElement;
    // 触摸指针默认隐式捕获到最初的卡片节点上；虚拟列表滚动卸载该节点后
    // 浏览器会触发 pointercancel 中断拖拽。这里提前把捕获转到稳定的根节点，
    // 后续 pointermove / pointerup 不再依赖源节点是否仍在文档中。
    try {
      document.documentElement.setPointerCapture(pointerId);
      pointerCaptured = true;
    } catch {
      pointerCaptured = false;
    }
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
    if (dragging || pressFired) event.preventDefault();
  }

  function preventContextMenu(event: Event): void {
    if (dragging || pressFired) event.preventDefault();
  }

  function releasePointerCapture(): void {
    if (!pointerCaptured) return;
    pointerCaptured = false;
    try {
      if (document.documentElement.hasPointerCapture(pointerId)) {
        document.documentElement.releasePointerCapture(pointerId);
      }
    } catch {
      // 指针已释放或浏览器不支持时忽略
    }
  }

  function cleanup(sendDragEnd = true): void {
    clearPressTimer();
    if (sendDragEnd && source) {
      const sourceConnected = source.isConnected;
      source.dispatchEvent(createDragEvent('dragend'));
      // 源节点已被虚拟列表卸载：直接派发只能命中它自己，不会冒泡到列表容器 /
      // window 上的兜底监听，因此再向稳定的滚动容器派发一次。
      if (!sourceConnected) {
        const host = dragEndHost?.isConnected ? dragEndHost : document.body;
        host.dispatchEvent(createDragEvent('dragend'));
      }
    }
    releasePointerCapture();
    if (scrollFrame) {
      cancelAnimationFrame(scrollFrame);
      scrollFrame = 0;
    }
    window.removeEventListener('touchmove', preventScroll);
    if (touchMoveTarget) {
      touchMoveTarget.removeEventListener('touchmove', preventScroll as EventListener);
      touchMoveTarget = null;
    }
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
    pressFired = false;
    source = null;
    scrollElement = null;
    dragEndHost = null;
    pointerId = -1;
  }

  function onPointerDown(event: PointerEvent): void {
    lastPointerType = event.pointerType;
    if (event.pointerType === 'mouse' || !event.isPrimary) return;
    const element =
      event.target instanceof Element
        ? (event.target.closest('[draggable="true"]') as HTMLElement | null)
        : null;
    if (!element) return;
    if (event.target instanceof Element) {
      const interactive = event.target.closest(
        'input, textarea, select, button, a, label, [contenteditable], [role="checkbox"], [role="button"], [role="switch"], [data-no-touch-drag]',
      );
      if (
        interactive &&
        interactive !== element &&
        element.contains(interactive) &&
        !interactive.hasAttribute('data-allow-long-press')
      ) {
        return;
      }
    }

    source = element;
    pointerId = event.pointerId;
    startX = event.clientX;
    startY = event.clientY;
    lastX = startX;
    lastY = startY;
    clearPressTimer();
    pressFired = false;
    // 已进入多选时长按派发区间选择；未进入多选时按原逻辑长按后开始拖拽
    pressTimer = window.setTimeout(
      isLongPressSelectActive(element) ? notifyLongPress : beginDrag,
      LONG_PRESS_MS,
    );
    window.removeEventListener('touchmove', preventScroll);
    window.addEventListener('touchmove', preventScroll, { passive: false });
    if (touchMoveTarget) {
      touchMoveTarget.removeEventListener('touchmove', preventScroll as EventListener);
    }
    touchMoveTarget = event.target instanceof Element ? event.target : element;
    touchMoveTarget.addEventListener('touchmove', preventScroll as EventListener, {
      passive: false,
    });
  }

  function onPointerMove(event: PointerEvent): void {
    if (event.pointerId !== pointerId) return;
    if (!dragging) {
      if (Math.hypot(event.clientX - startX, event.clientY - startY) <= MOVE_CANCEL_PX) return;
      if (pressFired && source) {
        lastX = event.clientX;
        lastY = event.clientY;
        beginDrag();
        return;
      }
      clearPressTimer();
      window.removeEventListener('touchmove', preventScroll);
      if (touchMoveTarget) {
        touchMoveTarget.removeEventListener('touchmove', preventScroll as EventListener);
        touchMoveTarget = null;
      }
      source = null;
      pointerId = -1;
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
    const src = source;
    if (!dragging) {
      if (pressFired && src) suppressClickWithin(src);
      cleanup(false);
      return;
    }
    // 自动滚动刚结束时落点可能已随虚拟列表更新，抬手前重新命中一次
    updateHover(lastX, lastY);
    const target = hovered;
    const accepted = hoverAccepted;
    if (target?.isConnected && accepted && dataTransfer) {
      target.dispatchEvent(createDragEvent('drop', lastX, lastY));
    }
    if (src) suppressClickWithin(src);
    cleanup(true);
  }

  function onPointerCancel(event: PointerEvent): void {
    if (event.pointerId !== pointerId) return;
    cleanup(dragging);
  }

  document.addEventListener('pointerdown', onPointerDown, true);
  window.addEventListener('pointermove', onPointerMove, { passive: false });
  window.addEventListener('pointerup', onPointerUp, true);
  window.addEventListener('pointercancel', onPointerCancel, true);
}
