<template>
  <div class="space-y-2 text-sm leading-relaxed text-gray-800 dark:text-gray-200" v-html="rendered"></div>
</template>

<script setup lang="ts">
import DOMPurify from 'dompurify'
import { computed } from 'vue'

const props = defineProps<{ source: string }>()

function escHtml(s: string): string {
  return s.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
}

function renderMarkdown(md: string): string {
  const lines = (md || '').replace(/\r\n?/g, '\n').split('\n')
  const out: string[] = []
  let inCode = false
  let inList = false

  const closeList = () => {
    if (inList) {
      out.push('</ul>')
      inList = false
    }
  }

  for (const rawLine of lines) {
    if (rawLine.startsWith('```')) {
      closeList()
      if (!inCode) {
        inCode = true
        out.push('<pre class="rounded-lg bg-gray-100 dark:bg-gray-900 p-3 text-xs font-mono overflow-x-auto"><code>')
      } else {
        inCode = false
        out.push('</code></pre>')
      }
      continue
    }
    if (inCode) {
      out.push(escHtml(rawLine) + '\n')
      continue
    }

    const line = rawLine.trimEnd()
    if (!line.trim()) {
      closeList()
      continue
    }
    const hm = /^(#{1,3})\s+(.+)$/.exec(line)
    if (hm) {
      closeList()
      const lvl = hm[1].length
      const cls = lvl === 1 ? 'text-lg font-bold mt-2' : lvl === 2 ? 'text-base font-semibold mt-2' : 'text-sm font-semibold mt-1'
      out.push(`<h${lvl} class="${cls}">${inlineFormat(hm[2])}</h${lvl}>`)
      continue
    }
    const lm = /^[-*]\s+(.+)$/.exec(line)
    if (lm) {
      if (!inList) {
        inList = true
        out.push('<ul class="list-disc pl-5 space-y-1">')
      }
      out.push(`<li>${inlineFormat(lm[1])}</li>`)
      continue
    }
    closeList()
    if (line.startsWith('> ')) {
      out.push(`<blockquote class="border-l-4 border-blue-500 pl-3 italic text-gray-600 dark:text-gray-400">${inlineFormat(line.slice(2))}</blockquote>`)
    } else {
      out.push(`<p>${inlineFormat(line)}</p>`)
    }
  }
  closeList()
  if (inCode) out.push('</code></pre>')
  return DOMPurify.sanitize(out.join('\n'))
}

function inlineFormat(s: string): string {
  let out = escHtml(s)
  out = out.replace(/`([^`]+)`/g, '<code class="px-1.5 py-0.5 rounded bg-gray-100 dark:bg-gray-800 font-mono text-xs">$1</code>')
  out = out.replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
  out = out.replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer" class="text-blue-600 dark:text-blue-400 hover:underline">$1</a>')
  return out
}

const rendered = computed(() => renderMarkdown(props.source))
</script>
