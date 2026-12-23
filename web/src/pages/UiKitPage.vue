<script setup lang="ts">
import IconPlus from '~icons/lucide/plus';
import IconRefreshCw from '~icons/lucide/refresh-cw';
import IconTrash2 from '~icons/lucide/trash-2';
import { NButton, NCheckbox, NCard, NForm, NInput, NSwitch, useMessage } from 'naive-ui';
import { ref } from 'vue';

import SearchInput from '@/components/SearchInput.vue';
import SelectionBar from '@/components/SelectionBar.vue';
import FormActions from '@/components/ui/FormActions.vue';
import FormDialog from '@/components/ui/FormDialog.vue';
import FormField from '@/components/ui/FormField.vue';
import MarqueeText from '@/components/ui/MarqueeText.vue';
import Select from '@/components/ui/Select.vue';
import ToolButton from '@/components/ui/ToolButton.vue';

const message = useMessage();
const dialogOpen = ref(false);
const search = ref('');
const input = ref('示例内容');
const select = ref('member');
const checked = ref(true);
const switched = ref(true);

const selectOptions = [
  { label: '成员', value: 'member' },
  { label: '管理员', value: 'admin' },
  { label: '超级管理员', value: 'superadmin' },
];
const longSelectOptions = [
  { label: '工作', value: 'work' },
  { label: '个人', value: 'personal' },
  { label: '学习笔记', value: 'study' },
  { label: '项目资料', value: 'project' },
  { label: '设计灵感', value: 'design' },
  { label: '阅读清单', value: 'reading' },
  { label: '待办事项', value: 'todo' },
  { label: '归档', value: 'archive' },
];
const longSelect = ref('personal');

function submit(): void {
  message.success('这是 UI 预览，不会保存');
  dialogOpen.value = false;
}
</script>

<template>
  <div class="ui-page">
    <header class="ui-hero">
      <h1>Haven UI 组件</h1>
      <p>窗口内容、弹窗表单、搜索框和工具栏按钮的统一风格预览。</p>
      <NButton type="primary" @click="dialogOpen = true">打开表单弹窗</NButton>
    </header>

    <NCard title="表单弹窗" :bordered="false" class="ui-card">
      <p class="ui-note">
        弹窗统一使用 <code>FormDialog</code> + <code>FormField</code> +
        <code>FormActions</code>，字段基于 <code>NFormItem</code>。
      </p>
      <NButton @click="dialogOpen = true">预览弹窗</NButton>
    </NCard>

    <NCard title="搜索框" :bordered="false" class="ui-card">
      <div class="ui-row">
        <SearchInput v-model="search" placeholder="搜索名称…" @search="message.info('搜索')" />
        <SearchInput
          v-model="search"
          placeholder="筛选当前目录…"
          :show-button="false"
          class="ui-search"
        />
      </div>
    </NCard>

    <NCard title="输入框与选择器" :bordered="false" class="ui-card">
      <NForm label-placement="top" size="small">
        <FormField label="文本输入" hint="统一的输入框高度和圆角">
          <NInput v-model:value="input" placeholder="请输入内容" />
        </FormField>
        <FormField label="下拉选择" hint="选项较少时自动隐藏搜索框">
          <Select v-model:value="select" :options="selectOptions" />
        </FormField>
        <FormField label="搜索下拉选择" hint="选项较多时显示搜索框，支持清除">
          <Select v-model:value="longSelect" :options="longSelectOptions" clearable />
        </FormField>
        <div class="ui-inline">
          <NCheckbox v-model:checked="checked">复选框</NCheckbox>
          <NSwitch v-model:value="switched" />
        </div>
      </NForm>
    </NCard>

    <NCard title="按钮" :bordered="false" class="ui-card">
      <div class="ui-row">
        <NButton type="primary">主要按钮</NButton>
        <NButton>普通按钮</NButton>
        <NButton type="error" ghost>危险按钮</NButton>
        <NButton text type="primary">文字按钮</NButton>
        <NButton class="h-icon-btn" quaternary size="small" title="刷新">
          <template #icon><IconRefreshCw /></template>
        </NButton>
      </div>
      <div class="ui-row">
        <ToolButton title="新建" @click="message.info('新建')"><IconPlus /></ToolButton>
        <ToolButton title="刷新" active @click="message.info('刷新')"><IconRefreshCw /></ToolButton>
        <ToolButton title="删除" danger @click="message.info('删除')"><IconTrash2 /></ToolButton>
      </div>
    </NCard>

    <NCard title="滚动文本" :bordered="false" class="ui-card">
      <p class="ui-note">
        文本超出容器时不再显示省略号：<code>mode="always"</code> 常驻缓慢滚动（悬停暂停），
        <code>mode="hover"</code> 悬停时才滚动。
      </p>
      <div class="ui-marquee-demo">
        <div class="ui-marquee-line">
          <MarqueeText
            mode="always"
            :speed="30"
            text="这是一段很长很长的歌曲名称，用来演示常驻滚动，鼠标移上来会暂停"
          />
        </div>
        <div class="ui-marquee-line">
          <MarqueeText
            mode="hover"
            :speed="30"
            text="这是一段很长很长的窗口标题，用来演示悬停滚动，鼠标移开就停下"
          />
        </div>
      </div>
    </NCard>

    <NCard title="批量操作" :bordered="false" class="ui-card">
      <SelectionBar
        inline
        :count="3"
        all-selected
        @toggle-all="message.info('全选')"
        @clear="message.info('清空')"
      >
        <NButton size="tiny" type="error" ghost>删除</NButton>
        <NButton size="tiny">移动</NButton>
      </SelectionBar>
    </NCard>
  </div>

  <FormDialog
    v-model:show="dialogOpen"
    title="表单弹窗预览"
    width="md"
    @mask-click="dialogOpen = false"
  >
    <NForm label-placement="top" size="small">
      <FormField label="名称" required hint="示例提示文字">
        <NInput v-model:value="input" placeholder="请输入名称" />
      </FormField>
      <FormField label="类型">
        <Select v-model:value="select" :options="selectOptions" />
      </FormField>
    </NForm>
    <template #footer>
      <FormActions submit-text="保存" @cancel="dialogOpen = false" @submit="submit" />
    </template>
  </FormDialog>
</template>

<style scoped>
.ui-page {
  height: 100dvh;
  padding: 2rem 1.25rem 4rem;
  overflow-y: auto;
  color: var(--h-text);
  background: var(--h-surface);
}

.ui-hero {
  display: flex;
  flex-direction: column;
  gap: 0.75rem;
  align-items: flex-start;
  max-width: 60rem;
  margin: 0 auto 1.25rem;
}

.ui-hero h1 {
  margin: 0;
  font-size: 1.5rem;
  color: var(--h-text-strong);
}

.ui-hero p {
  margin: 0;
  font-size: 0.8125rem;
  color: var(--h-text-dim);
}

.ui-card {
  max-width: 60rem;
  margin: 0 auto 1rem;
}

.ui-row {
  display: flex;
  flex-wrap: wrap;
  gap: 0.625rem;
  align-items: center;
}

.ui-search {
  flex: 1 1 16rem;
}

.ui-inline {
  display: flex;
  gap: 1.25rem;
  align-items: center;
}

.ui-note {
  margin: 0 0 0.75rem;
  font-size: 0.75rem;
  color: var(--h-text-dim);
}

.ui-pager {
  margin-top: 0.75rem;
}

.ui-marquee-demo {
  display: flex;
  flex-direction: column;
  gap: 0.5rem;
}

.ui-marquee-line {
  width: 18rem;
  max-width: 100%;
  padding: 0.375rem 0.5rem;
  font-size: 0.8125rem;
  background: var(--h-surface-2);
  border-radius: 0.375rem;
}
</style>
