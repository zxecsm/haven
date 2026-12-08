<script setup lang="ts">
import IconSearch from '~icons/lucide/search';
import IconX from '~icons/lucide/x';
import { NButton } from 'naive-ui';
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue';

export type SearchSource = 'enter' | 'button' | 'clear' | 'debounce';

const props = withDefaults(
  defineProps<{
    modelValue: string;
    placeholder?: string;
    disabled?: boolean;
    readonly?: boolean;
    clearable?: boolean;
    /** 是否显示右侧独立搜索按钮 */
    showButton?: boolean;
    busy?: boolean;
    size?: 'tiny' | 'small' | 'medium' | 'large';
    variant?: 'default' | 'flat';
    autofocus?: boolean;
    maxlength?: number;
    /** 自动搜索防抖，单位 ms；为 0 时不自动搜索 */
    debounce?: number;
    submitOnEnter?: boolean;
    clearOnEscape?: boolean;
    ariaLabel?: string;
  }>(),
  {
    placeholder: '搜索',
    disabled: false,
    readonly: false,
    clearable: true,
    showButton: true,
    busy: false,
    size: 'small',
    variant: 'default',
    autofocus: false,
    maxlength: undefined,
    debounce: 0,
    submitOnEnter: true,
    clearOnEscape: false,
    ariaLabel: '搜索',
  },
);

const emit = defineEmits<{
  'update:modelValue': [value: string];
  search: [source: SearchSource];
  clear: [];
  focus: [event: FocusEvent];
  blur: [event: FocusEvent];
  keydown: [event: KeyboardEvent];
}>();

const input = ref<HTMLInputElement>();
const composing = ref(false);
const showSubmit = computed(() => props.showButton && props.debounce <= 0);
let debounceTimer: ReturnType<typeof setTimeout> | null = null;
let suppressDebounce = false;

function onInput(event: Event): void {
  emit('update:modelValue', (event.target as HTMLInputElement).value);
}

function focus(): void {
  input.value?.focus();
}

function blur(): void {
  input.value?.blur();
}

function select(): void {
  input.value?.select();
}

function search(source: SearchSource = 'button'): void {
  if (props.disabled) return;
  clearDebounce();
  emit('search', source);
}

function clear(): void {
  if (props.disabled || props.readonly) return;
  clearDebounce();
  suppressDebounce = true;
  emit('update:modelValue', '');
  emit('clear');
  emit('search', 'clear');
  focus();
}

function clearDebounce(): void {
  if (debounceTimer) {
    clearTimeout(debounceTimer);
    debounceTimer = null;
  }
}

function onCompositionStart(): void {
  composing.value = true;
}

function onCompositionEnd(): void {
  composing.value = false;
}

function onKeydown(event: KeyboardEvent): void {
  emit('keydown', event);

  if (event.key === 'Enter' && props.submitOnEnter && !composing.value) {
    event.preventDefault();
    search('enter');
    return;
  }

  if (event.key === 'Escape' && props.clearOnEscape && props.modelValue) {
    event.preventDefault();
    clear();
  }
}

watch(
  () => props.modelValue,
  () => {
    if (suppressDebounce) {
      suppressDebounce = false;
      return;
    }
    if (!props.debounce || props.debounce <= 0 || props.disabled) return;

    clearDebounce();
    debounceTimer = setTimeout(() => {
      debounceTimer = null;
      emit('search', 'debounce');
    }, props.debounce);
  },
);

onMounted(() => {
  if (props.autofocus) input.value?.focus();
});

onBeforeUnmount(clearDebounce);

defineExpose({ focus, blur, select, inputEl: input });
</script>

<template>
  <div class="h-search" :class="[`h-search--${size}`, `h-search--${variant}`]">
    <div class="h-search__shell">
      <span v-if="$slots.prefix" class="h-search__prefix">
        <slot name="prefix" />
      </span>

      <input
        ref="input"
        class="h-search__input"
        type="search"
        :value="modelValue"
        :placeholder="placeholder"
        :disabled="disabled"
        :readonly="readonly"
        :maxlength="maxlength"
        :aria-label="ariaLabel"
        autocomplete="off"
        autocapitalize="off"
        spellcheck="false"
        enterkeyhint="search"
        @input="onInput"
        @focus="emit('focus', $event)"
        @blur="emit('blur', $event)"
        @keydown="onKeydown"
        @compositionstart="onCompositionStart"
        @compositionend="onCompositionEnd"
      />

      <span v-if="$slots.suffix" class="h-search__suffix">
        <slot name="suffix" />
      </span>

      <button
        v-if="clearable && modelValue && !disabled && !readonly"
        type="button"
        class="h-search__clear"
        title="清空"
        aria-label="清空"
        @mousedown.prevent
        @click="clear"
      >
        <IconX />
      </button>

      <span v-if="showSubmit" class="h-search__divider" aria-hidden="true" />

      <NButton
        v-if="showSubmit"
        class="h-search__button"
        quaternary
        type="primary"
        size="tiny"
        :disabled="disabled"
        :loading="busy"
        :title="busy ? '搜索中' : '搜索'"
        :aria-label="busy ? '搜索中' : '搜索'"
        @mousedown.prevent
        @click="search('button')"
      >
        <template #icon>
          <IconSearch />
        </template>
      </NButton>
    </div>

    <span v-if="$slots.actions" class="h-search__actions">
      <slot name="actions" />
    </span>
  </div>
</template>

<style scoped>
.h-search {
  display: flex;
  flex: 1 1 auto;
  gap: 0.5rem;
  align-items: center;
  width: 100%;
  max-width: 100%;
  min-width: 0;
}

.h-search--tiny {
  --h-search-height: 1.5rem;
  --h-search-font: 0.75rem;
  --h-search-radius: 0.375rem;
}

.h-search--small {
  --h-search-height: 1.75rem;
  --h-search-font: 0.8125rem;
  --h-search-radius: 0.5rem;
}

.h-search--medium {
  --h-search-height: 2.125rem;
  --h-search-font: 0.875rem;
  --h-search-radius: 0.5rem;
}

.h-search--large {
  --h-search-height: 2.5rem;
  --h-search-font: 0.9375rem;
  --h-search-radius: 0.5rem;
}

.h-search__shell {
  display: flex;
  flex: 1 1 auto;
  gap: 0.375rem;
  align-items: center;
  height: var(--h-search-height);
  min-width: 0;
  padding: 0 0.5rem 0 0.625rem;
  background: var(--h-surface-2);
  border: 1px solid var(--h-border);
  border-radius: var(--h-search-radius);
  transition:
    border-color 0.15s ease,
    box-shadow 0.15s ease;
}

.h-search__shell:focus-within {
  border-color: var(--h-primary-border);
  box-shadow: 0 0 0 0.125rem color-mix(in oklab, var(--h-primary) 14%, transparent);
}

.h-search__prefix {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  color: var(--h-text-dim);
}

.h-search__input {
  flex: 1 1 auto;
  width: 100%;
  min-width: 0;
  height: 100%;
  padding: 0;
  font-family: inherit;
  font-size: var(--h-search-font);
  color: var(--h-text);
  background: transparent;
  border: 0;
  outline: none;
  appearance: none;
}

.h-search__input::placeholder {
  color: var(--h-text-dim);
}

.h-search__input::-webkit-search-cancel-button,
.h-search__input::-webkit-search-decoration {
  display: none;
}

.h-search__suffix,
.h-search__actions {
  display: flex;
  flex-shrink: 0;
  gap: 0.25rem;
  align-items: center;
}

.h-search__clear {
  display: flex;
  flex-shrink: 0;
  align-items: center;
  justify-content: center;
  width: 1.25rem;
  height: 1.25rem;
  padding: 0;
  color: var(--h-text-dim);
  cursor: pointer;
  background: transparent;
  border: 0;
  border-radius: 0.25rem;
}

.h-search__clear:hover {
  color: var(--h-text-strong);
  background: var(--h-hover);
}

.h-search__clear svg {
  width: 0.75rem;
  height: 0.75rem;
}

.h-search__divider {
  flex-shrink: 0;
  width: 1px;
  height: 1rem;
  background: var(--h-border);
}

.h-search__button {
  flex: 0 0 auto;
  width: 1.5rem;
  height: 1.5rem;
  padding: 0;
  border-radius: 0.375rem;
}

.h-search--flat .h-search__shell {
  padding-right: 0;
  padding-left: 0;
  background: transparent;
  border-color: transparent;
}

.h-search--flat .h-search__shell:focus-within {
  border-color: transparent;
  box-shadow: none;
}
</style>
