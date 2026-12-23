<script setup lang="ts">
import IconCheck from '~icons/lucide/check';
import IconMoreHorizontal from '~icons/lucide/more-horizontal';
import IconPin from '~icons/lucide/pin';
import { NDropdown, type DropdownOption } from 'naive-ui';
import { computed, inject, type Ref } from 'vue';

import { REMINDER_SOON_MS } from '@/api/reminders';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import type { Reminder } from '@/types/api';
import { dangerOption } from '@/utils/dropdown';

interface Remaining {
  text: string;
  tone: 'normal' | 'soon' | 'overdue';
}

const props = defineProps<{
  item: Reminder;
  selected: boolean;
  highlighted: boolean;
}>();

const emit = defineEmits<{
  toggle: [item: Reminder];
  pin: [item: Reminder];
  select: [item: Reminder, event: MouseEvent];
  menu: [item: Reminder, key: string | number];
  'long-press': [item: Reminder];
}>();

const now = inject<Ref<Date>>('reminderNow');

/** 有效时间与后端保持一致：截止时间优先，没有截止时间时使用提醒时间 */
function effectiveAt(item: Reminder): number | null {
  return item.dueAt ?? item.remindAt;
}

const dueTitle = computed(() => {
  const at = effectiveAt(props.item);
  if (at == null) return '';
  return new Date(at).toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
});

const remaining = computed<Remaining | null>(() => {
  // 已完成的待办不再计算逾期 / 快到期
  if (props.item.doneAt) return null;
  const at = effectiveAt(props.item);
  if (at == null) return null;
  const diff = at - (now?.value ?? new Date()).getTime();

  if (diff <= 0) {
    const late = -diff;
    if (late >= 86_400_000) {
      return { text: `已逾期 ${Math.floor(late / 86_400_000)} 天`, tone: 'overdue' };
    }
    if (late >= 3_600_000) {
      return { text: `已逾期 ${Math.floor(late / 3_600_000)} 小时`, tone: 'overdue' };
    }
    return { text: `已逾期 ${Math.max(1, Math.floor(late / 60_000))} 分钟`, tone: 'overdue' };
  }

  const days = Math.floor(diff / 86_400_000);
  const hours = Math.floor((diff % 86_400_000) / 3_600_000);
  const minutes = Math.floor((diff % 3_600_000) / 60_000);
  const seconds = Math.floor((diff % 60_000) / 1000);
  const tone = diff < REMINDER_SOON_MS ? 'soon' : 'normal';

  if (days > 0) {
    return { text: `还有 ${days} 天${hours ? ` ${hours} 小时` : ''}`, tone };
  }
  if (hours > 0) return { text: `还有 ${hours} 小时 ${minutes} 分`, tone };
  if (minutes > 0) return { text: `还有 ${minutes} 分 ${seconds} 秒`, tone };
  return { text: `还有 ${seconds} 秒`, tone };
});

const options = computed<DropdownOption[]>(() => {
  if (props.item.doneAt) {
    return [
      { label: '恢复为未完成', key: 'uncomplete' },
      { label: '编辑', key: 'edit' },
      { type: 'divider', key: 'divider' },
      dangerOption('删除', 'delete'),
    ];
  }
  return [
    { label: '编辑', key: 'edit' },
    { type: 'divider', key: 'divider' },
    dangerOption('删除', 'delete'),
  ];
});

function onMenu(key: string | number): void {
  emit('menu', props.item, key);
}

/** 触摸端长按待办行：交给父级进入多选或扩展区间选择 */
function onLongPress(): void {
  emit('long-press', props.item);
}
</script>

<template>
  <div
    class="todo"
    :class="{
      done: item.doneAt,
      pinned: item.pinned,
      highlight: highlighted,
      selected,
      soon: !item.doneAt && remaining?.tone === 'soon',
      overdue: !item.doneAt && remaining?.tone === 'overdue',
    }"
    :data-reminder-id="item.id"
    v-long-press="onLongPress"
    @click="emit('select', item, $event)"
  >
    <button class="check" :class="{ checked: item.doneAt }" @click.stop="emit('toggle', item)">
      <IconCheck v-if="item.doneAt" />
    </button>

    <div class="todo-main">
      <MarqueeText class="todo-title" mode="hover" :speed="30" :text="item.title" />
      <span v-if="item.note" class="todo-note">{{ item.note }}</span>
    </div>

    <span
      v-if="remaining"
      class="due-chip"
      :class="[remaining.tone, { done: item.doneAt }]"
      :title="dueTitle"
    >
      {{ remaining.text }}
    </span>

    <div class="actions">
      <button
        v-if="!item.doneAt"
        class="act"
        :class="{ on: item.pinned }"
        title="置顶"
        @click.stop="emit('pin', item)"
      >
        <IconPin />
      </button>
      <NDropdown trigger="click" placement="bottom-end" :options="options" @select="onMenu">
        <button class="act" title="更多" @click.stop>
          <IconMoreHorizontal />
        </button>
      </NDropdown>
    </div>
  </div>
</template>

<style scoped>
.todo {
  box-sizing: border-box;
  display: flex;
  gap: 0.5rem;
  align-items: center;
  height: 3.75rem;
  padding: 0.375rem 0.5rem;
  margin-bottom: 0.375rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: 0.5rem;
  transition:
    border-color 0.15s ease,
    background 0.15s ease;
}

.todo.pinned {
  border-color: var(--h-primary-border);
}

/* 快到期：卡片描边转警告色 */
.todo.soon {
  border-color: color-mix(in oklab, var(--h-warning) 45%, var(--h-border));
  background: color-mix(in oklab, var(--h-warning) 6%, var(--h-surface-2));
}

/* 已逾期：卡片描边与底色转危险色 */
.todo.overdue {
  border-color: color-mix(in oklab, var(--h-danger) 50%, var(--h-border));
  background: color-mix(in oklab, var(--h-danger) 7%, var(--h-surface-2));
}

.todo.done {
  opacity: 0.55;
}

.todo.done .todo-title {
  text-decoration: line-through;
}

.todo.highlight {
  border-color: var(--h-primary);
  box-shadow: 0 0 0 1px var(--h-primary-border);
  background: var(--h-primary-soft);
}

.todo.selected {
  border-color: var(--h-primary);
  background: var(--h-primary-soft);
}

.check {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.375rem;
  height: 1.375rem;
  color: var(--h-on-primary);
  cursor: pointer;
  background: transparent;
  border: 1.5px solid var(--h-border-strong);
  border-radius: 50%;
}

.check.checked {
  background: var(--h-primary);
  border-color: var(--h-primary);
}

.todo-main {
  display: flex;
  flex: 1;
  flex-direction: column;
  min-width: 0;
}

.todo-title {
  min-width: 0;
  font-size: 0.8125rem;
  color: var(--h-text);
}

.todo-note {
  display: -webkit-box;
  overflow: hidden;
  font-size: 0.6875rem;
  line-height: 1.4;
  color: var(--h-text-dim);
  overflow-wrap: anywhere;
  white-space: pre-wrap;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  line-clamp: 2;
}

.due-chip {
  flex-shrink: 0;
  padding: 0.0625rem 0.375rem;
  font-size: 0.625rem;
  color: var(--h-text-dim);
  white-space: nowrap;
  background: var(--h-surface);
  border: 1px solid var(--h-border);
  border-radius: 999rem;
  font-variant-numeric: tabular-nums;
}

.due-chip.soon {
  color: var(--h-warning);
  border-color: color-mix(in oklab, var(--h-warning) 40%, transparent);
}

.due-chip.overdue {
  color: var(--h-danger);
  border-color: color-mix(in oklab, var(--h-danger) 40%, transparent);
}

.due-chip.done {
  color: var(--h-text-dim);
  text-decoration: line-through;
}

.actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.0625rem;
  opacity: 1;
}

.act {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 1.5rem;
  height: 1.5rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.act:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.act.on {
  color: var(--h-warning);
}
</style>
