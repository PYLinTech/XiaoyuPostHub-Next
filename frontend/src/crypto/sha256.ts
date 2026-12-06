const MAX_CLIENT_HASH_BYTES = 128 * 1024 * 1024 // <=128 MiB 客户端快速算 SHA-256 命中全局秒传

export async function computeFileSha256(file: File): Promise<string> {
  if (file.size > MAX_CLIENT_HASH_BYTES) return ''
  if (typeof globalThis.crypto === 'undefined' || !globalThis.crypto.subtle) return ''
  try {
    const buf = await file.arrayBuffer()
    const digest = await crypto.subtle.digest('SHA-256', buf)
    const bytes = new Uint8Array(digest)
    let hex = ''
    for (let i = 0; i < bytes.length; i++) {
      hex += bytes[i].toString(16).padStart(2, '0')
    }
    return hex
  } catch {
    return ''
  }
}
