<template>
  <FwbModal
    v-if="dialogState.current.open"
    size="md"
    @close="cancel"
    @click:outside="cancel"
  >
    <template #header>
      <div class="text-base font-semibold text-gray-900 dark:text-white">
        {{ dialogState.current.opts.title }}
      </div>
    </template>

    <template #body>
      <form id="global-dialog-form" class="space-y-4" @submit.prevent="submit">
        <p v-if="dialogState.current.opts.message" class="text-sm leading-relaxed text-gray-600 dark:text-gray-300">
          {{ dialogState.current.opts.message }}
        </p>

        <template v-if="dialogState.current.kind === 'prompt'">
          <FwbTextarea
            v-if="dialogState.current.opts.multiline"
            v-model="inputVal"
            :label="dialogState.current.opts.label"
            :placeholder="dialogState.current.opts.placeholder"
            :rows="3"
          />
          <FwbInput
            v-else
            ref="inputComp"
            v-model="inputVal"
            :label="dialogState.current.opts.label"
            :type="dialogState.current.opts.inputType || 'text'"
            :placeholder="dialogState.current.opts.placeholder"
            :required="dialogState.current.opts.required !== false"
          />
          <p v-if="errMsg" class="text-xs text-red-600 dark:text-red-400">{{ errMsg }}</p>
        </template>
      </form>
    </template>

    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <FwbButton color="alternative" type="button" @click="cancel">
          {{ dialogState.current.kind === 'confirm' ? (dialogState.current.opts.cancelText || '取消') : '取消' }}
        </FwbButton>
        <FwbButton
          :color="dialogState.current.kind === 'confirm' && dialogState.current.opts.danger ? 'red' : 'blue'"
          type="submit"
          form="global-dialog-form"
        >
          {{
            dialogState.current.kind === 'confirm'
              ? (dialogState.current.opts.confirmText || '确定')
              : (dialogState.current.opts.confirmText || '确认')
          }}
        </FwbButton>
      </div>
    </template>
  </FwbModal>
</template>

<script setup lang="ts">
import { FwbButton, FwbInput, FwbModal, FwbTextarea } from 'flowbite-vue'
import { nextTick, ref, watch } from 'vue'
import { closeDialogWithResult, dialogState } from '../stores/dialog'

const inputVal = ref('')
const errMsg = ref('')

watch(
  () => dialogState.current,
  async (st) => {
    errMsg.value = ''
    if (!st.open || st.kind !== 'prompt') return
    inputVal.value = st.opts.defaultValue ?? ''
    await nextTick()
    const el = document.querySelector<HTMLInputElement | HTMLTextAreaElement>('#global-dialog-form input, #global-dialog-form textarea')
    if (el) {
      el.focus()
      if (st.opts.selectStem && el instanceof HTMLInputElement && inputVal.value) {
        const dot = inputVal.value.lastIndexOf('.')
        el.setSelectionRange(0, dot > 0 ? dot : inputVal.value.length)
      }
    }
  },
)

function cancel() {
  closeDialogWithResult(false)
}

function submit() {
  const cur = dialogState.current
  if (!cur.open) return
  if (cur.kind === 'prompt' && cur.opts.required !== false && !inputVal.value.trim()) {
    errMsg.value = '请输入有效内容'
    return
  }
  closeDialogWithResult(true, inputVal.value)
}
</script>
