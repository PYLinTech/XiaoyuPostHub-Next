<template>
  <i :class="[iconMeta.icon, iconMeta.cls]" :style="{ fontSize: (size || 20) + 'px', lineHeight: 1 }"></i>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { classifyFile, fileExt } from '../utils/format'

const props = defineProps<{ name: string; isFolder?: boolean; size?: number }>()

const iconMeta = computed(() => {
  if (props.isFolder) {
    return { icon: 'ri-folder-fill', cls: 'text-blue-600 dark:text-blue-400' }
  }
  const ext = fileExt(props.name)
  if (['zip', 'tar', 'gz', 'bz2', 'xz', '7z', 'rar', 'apk', 'ipa'].includes(ext)) {
    return { icon: 'ri-file-zip-line', cls: 'text-orange-500 dark:text-orange-400' }
  }
  switch (classifyFile(props.name)) {
    case 'image':
      return { icon: 'ri-image-line', cls: 'text-emerald-600 dark:text-emerald-400' }
    case 'video':
      return { icon: 'ri-film-line', cls: 'text-violet-600 dark:text-violet-400' }
    case 'audio':
      return { icon: 'ri-music-2-line', cls: 'text-amber-600 dark:text-amber-400' }
    case 'pdf':
      return { icon: 'ri-file-pdf-2-line', cls: 'text-red-600 dark:text-red-400' }
    case 'markdown':
    case 'text':
      return { icon: 'ri-file-code-line', cls: 'text-sky-600 dark:text-sky-400' }
    default:
      return { icon: 'ri-file-3-line', cls: 'text-gray-400 dark:text-gray-500' }
  }
})
</script>
