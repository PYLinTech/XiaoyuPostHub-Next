<script setup lang="ts">
import { computed } from 'vue'
import AppIcon from './AppIcon.vue'
import { fileKind, type FileKind } from '@/lib/filekind'

const props = withDefaults(
  defineProps<{
    name: string
    isFolder?: boolean
    size?: number
  }>(),
  { isFolder: false, size: 18 },
)

const ICON_BY_KIND: Record<FileKind, string> = {
  image: 'image',
  video: 'video',
  audio: 'audio',
  pdf: 'file',
  text: 'text',
  archive: 'archive',
  other: 'file',
}

const kind = computed(() => fileKind(props.name))
const iconName = computed(() => (props.isFolder ? 'folder' : ICON_BY_KIND[kind.value]))
</script>

<template>
  <AppIcon :name="iconName" :size="size" :class="['file-icon', `file-icon--${isFolder ? 'folder' : kind}`]" />
</template>

<style scoped>
.file-icon {
  color: var(--c-text-faint);
}

.file-icon--folder {
  color: var(--c-accent);
}

.file-icon--image {
  color: var(--c-success);
}

.file-icon--video {
  color: var(--c-video);
}

.file-icon--audio {
  color: var(--c-audio);
}

.file-icon--archive {
  color: var(--c-warn);
}
</style>
