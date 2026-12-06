import { reactive } from 'vue'

export interface ConfirmOptions {
  title: string
  message: string
  confirmText?: string
  cancelText?: string
  danger?: boolean
}

export interface PromptOptions {
  title: string
  label?: string
  message?: string
  defaultValue?: string
  placeholder?: string
  inputType?: 'text' | 'password'
  multiline?: boolean
  selectStem?: boolean
  required?: boolean
  confirmText?: string
}

type DialogState =
  | { open: false }
  | {
      open: true
      kind: 'confirm'
      opts: ConfirmOptions
      resolve: (ok: boolean) => void
    }
  | {
      open: true
      kind: 'prompt'
      opts: PromptOptions
      resolve: (val: string | null) => void
    }

export const dialogState = reactive<{ current: DialogState }>({ current: { open: false } })

export function confirmDialog(opts: ConfirmOptions): Promise<boolean> {
  return new Promise((resolve) => {
    dialogState.current = { open: true, kind: 'confirm', opts, resolve }
  })
}

export function promptDialog(opts: PromptOptions): Promise<string | null> {
  return new Promise((resolve) => {
    dialogState.current = { open: true, kind: 'prompt', opts, resolve }
  })
}

export function closeDialogWithResult(ok: boolean, value?: string): void {
  const cur = dialogState.current
  if (!cur.open) return
  dialogState.current = { open: false }
  if (cur.kind === 'confirm') {
    cur.resolve(ok)
  } else {
    cur.resolve(ok ? (value ?? '') : null)
  }
}
