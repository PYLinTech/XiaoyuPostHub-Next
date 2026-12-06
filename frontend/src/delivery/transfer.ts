import { api } from '../api/client'
import type { DeliveryMode, DeliveryPlan, InitUploadResponse, UserNode } from '../api/types'
import { unwrapDEK } from '../crypto/clientkey'
import { computeFileSha256 } from '../crypto/sha256'
import { decryptAll } from '../crypto/xph'
import { isSwControlled, registerSwStream, unregisterSwStream } from './sw'
import { addTransfer } from '../stores/transfers'
import { classifyFile } from '../utils/format'

export interface PreviewSource {
  url: string
  mode: DeliveryMode
  needFallbackProxyDecrypt?: boolean
  cleanup: () => void
}

async function fetchCipherWithProgress(
  url: string,
  expectedTotal: number,
  onProgress: (loaded: number) => void,
  signal?: AbortSignal,
): Promise<Uint8Array> {
  const res = await fetch(url, {
    credentials: url.startsWith('/') ? 'include' : 'omit',
    mode: url.startsWith('/') ? 'same-origin' : 'cors',
    signal,
  })
  if (!res.ok) throw new Error(`拉取密文失败: HTTP ${res.status}`)
  if (!res.body) {
    const ab = await res.arrayBuffer()
    onProgress(ab.byteLength)
    return new Uint8Array(ab)
  }
  const reader = res.body.getReader()
  const chunks: Uint8Array[] = []
  let total = 0
  while (true) {
    const { done, value } = await reader.read()
    if (done) break
    chunks.push(value)
    total += value.byteLength
    onProgress(Math.min(expectedTotal || total, total))
  }
  const out = new Uint8Array(total)
  let off = 0
  for (const c of chunks) {
    out.set(c, off)
    off += c.byteLength
  }
  return out
}

export async function downloadByPlan(plan: DeliveryPlan): Promise<void> {
  if (plan.mode === 'proxy_decrypt') {
    const url = plan.streamUrl || ''
    const a = document.createElement('a')
    a.href = url
    a.download = plan.fileName
    document.body.appendChild(a)
    a.click()
    a.remove()
    return
  }

  const targetUrl = plan.mode === 'direct' ? plan.directUrl : plan.streamUrl
  if (!targetUrl || !plan.keyEnvelope) throw new Error('交付计划缺少下载链接或密钥信封')

  const ctrl = new AbortController()
  const item = addTransfer({
    direction: 'download',
    name: plan.fileName,
    size: plan.sizePlain,
    loaded: 0,
    state: 'running',
    detail: plan.mode === 'direct' ? 'COS 直连解密' : '中转密文解密',
    controller: ctrl,
  })

  try {
    const cipher = await fetchCipherWithProgress(
      targetUrl,
      plan.sizeWire,
      (n) => {
        item.loaded = Math.min(plan.sizePlain, n)
      },
      ctrl.signal,
    )
    item.detail = 'WebCrypto 解密中...'
    const dek = await unwrapDEK(plan.keyEnvelope)
    const plain = await decryptAll(cipher, dek)
    const blobBytes = new Uint8Array(plain.byteLength)
    blobBytes.set(plain)
    const blob = new Blob([blobBytes], { type: plan.mimeType || 'application/octet-stream' })
    const blobUrl = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = blobUrl
    a.download = plan.fileName
    document.body.appendChild(a)
    a.click()
    a.remove()
    setTimeout(() => URL.revokeObjectURL(blobUrl), 60_000)

    await api.post(plan.settleUrl, { ticketId: plan.ticketId, bytes: plain.byteLength }).catch(() => undefined)
    item.loaded = plan.sizePlain
    item.state = 'done'
    item.detail = '已完成'
  } catch (err) {
    if (ctrl.signal.aborted) {
      item.state = 'cancelled'
      return
    }
    item.state = 'error'
    item.detail = err instanceof Error ? err.message : '下载失败'
    throw err
  }
}

export async function preparePreviewSource(plan: DeliveryPlan): Promise<PreviewSource> {
  if (plan.mode === 'proxy_decrypt') {
    return {
      url: plan.streamUrl || '',
      mode: 'proxy_decrypt',
      cleanup: () => undefined,
    }
  }

  const targetUrl = plan.mode === 'direct' ? plan.directUrl : plan.streamUrl
  if (!targetUrl || !plan.keyEnvelope) {
    throw new Error('交付计划缺少密文流地址')
  }

  const kind = classifyFile(plan.fileName)
  const rawDek = await unwrapDEK(plan.keyEnvelope)

  // 视频/音频走 Service Worker 按需 Range 解密；不可用时通知上层回退 proxy_decrypt
  if (kind === 'video' || kind === 'audio') {
    const swReady = await isSwControlled()
    if (!swReady) {
      return { url: '', mode: plan.mode, needFallbackProxyDecrypt: true, cleanup: () => undefined }
    }
    const streamId = `${plan.ticketId}-${Date.now()}`
    const ok = await registerSwStream({
      id: streamId,
      url: targetUrl,
      rawKey: rawDek,
      sizePlain: plan.sizePlain,
      sizeWire: plan.sizeWire,
      mimeType: plan.mimeType,
    })
    if (!ok) {
      return { url: '', mode: plan.mode, needFallbackProxyDecrypt: true, cleanup: () => undefined }
    }
    return {
      url: `/__xph_stream/${streamId}`,
      mode: plan.mode,
      cleanup: () => {
        void unregisterSwStream(streamId)
        void api.post(plan.settleUrl, { ticketId: plan.ticketId, bytes: plan.sizePlain }).catch(() => undefined)
      },
    }
  }

  // 图片 / PDF / 文本 / Markdown 全量拉取解密转 ObjectURL
  const cipher = await fetchCipherWithProgress(targetUrl, plan.sizeWire, () => undefined)
  const plain = await decryptAll(cipher, rawDek)
  const blobBytes = new Uint8Array(plain.byteLength)
  blobBytes.set(plain)
  const blob = new Blob([blobBytes], { type: plan.mimeType || 'application/octet-stream' })
  const objUrl = URL.createObjectURL(blob)
  void api.post(plan.settleUrl, { ticketId: plan.ticketId, bytes: plain.byteLength }).catch(() => undefined)
  return {
    url: objUrl,
    mode: plan.mode,
    cleanup: () => URL.revokeObjectURL(objUrl),
  }
}

export async function uploadFilesToDir(
  files: File[],
  parentPath: string,
  conflictAction: 'rename' | 'overwrite' | 'skip' = 'rename',
  onFinished?: () => void,
): Promise<void> {
  for (const file of files) {
    const ctrl = new AbortController()
    const tr = addTransfer({
      direction: 'upload',
      name: file.name,
      size: file.size,
      loaded: 0,
      state: 'running',
      detail: '准备上传...',
      controller: ctrl,
    })

    try {
      tr.detail = '计算校验和...'
      const checksum = await computeFileSha256(file)
      const init = await api.post<InitUploadResponse>(
        '/api/fs/upload/init',
        { parentPath, fileName: file.name, size: file.size, checksum, conflictAction },
        ctrl.signal,
      )

      if (init.deduplicated) {
        tr.loaded = file.size
        tr.state = 'done'
        tr.detail = '秒传完成'
        onFinished?.()
        continue
      }

      const task = init.task
      const chunkSize = init.chunkSize || task?.chunkSize || 8 * 1024 * 1024
      const chunkTotal = init.chunkTotal || task?.chunkTotal || 1
      const concurrency = Math.max(1, init.concurrency || 4)
      if (!task) throw new Error('上传任务创建异常')

      let nextIdx = 0
      const uploadWorker = async () => {
        while (true) {
          if (ctrl.signal.aborted) throw new Error('已取消')
          const i = nextIdx++
          if (i >= chunkTotal) return
          const start = i * chunkSize
          const end = Math.min(file.size, start + chunkSize)
          const slice = file.slice(start, end)
          tr.detail = `上传分片 ${i + 1}/${chunkTotal}`
          const res = await fetch(`/api/fs/upload/${task.id}/chunk/${i}`, {
            method: 'PUT',
            body: slice,
            credentials: 'include',
            signal: ctrl.signal,
          })
          if (!res.ok) {
            let msg = `分片 ${i + 1} 失败 HTTP ${res.status}`
            try {
              const j = (await res.json()) as { error?: { message?: string } }
              if (j.error?.message) msg = j.error.message
            } catch {
              // ignore
            }
            throw new Error(msg)
          }
          tr.loaded = Math.min(file.size, tr.loaded + (end - start))
        }
      }

      const workers = Array.from({ length: Math.min(concurrency, chunkTotal) }, () => uploadWorker())
      await Promise.all(workers)

      tr.detail = '校验与合并中...'
      await api.post<UserNode>(`/api/fs/upload/${task.id}/complete`, {}, ctrl.signal)
      tr.loaded = file.size
      tr.state = 'done'
      tr.detail = '上传完成'
      onFinished?.()
    } catch (err) {
      if (ctrl.signal.aborted) {
        tr.state = 'cancelled'
        tr.detail = '已取消'
      } else {
        tr.state = 'error'
        tr.detail = err instanceof Error ? err.message : '上传失败'
      }
    }
  }
}
