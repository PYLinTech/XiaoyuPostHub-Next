import { ref } from 'vue'
import { onSessionCleared } from './session'

/**
 * 窄屏侧边栏抽屉开关（全画布工作区共用）。
 */
export const drawerOpen = ref(false)

/**
 * 个人资料弹窗开关。
 */
export const profileModalOpen = ref(false)

export function toggleDrawer(): void {
  drawerOpen.value = !drawerOpen.value
}

export function closeDrawer(): void {
  drawerOpen.value = false
}

export function openProfileModal(): void {
  profileModalOpen.value = true
}

export function closeProfileModal(): void {
  profileModalOpen.value = false
}

onSessionCleared(() => {
  closeProfileModal()
  closeDrawer()
})
