import type { ApiEnvelope, ApiErrorShape } from './types'

export class ApiError extends Error {
  readonly status: number
  readonly detail?: string
  readonly retryAfter?: number

  constructor(status: number, message: string, detail?: string, retryAfter?: number) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.detail = detail
    this.retryAfter = retryAfter
  }
}

const TOKEN_STORAGE_KEY = 'xph.token'

let token = safeReadToken()
let unauthorizedHandler: (() => void) | null = null

function safeReadToken(): string {
  try {
    return localStorage.getItem(TOKEN_STORAGE_KEY) || ''
  } catch {
    return ''
  }
}

export function getToken(): string {
  return token
}

export function setToken(next: string): void {
  token = next
  try {
    if (next) localStorage.setItem(TOKEN_STORAGE_KEY, next)
    else localStorage.removeItem(TOKEN_STORAGE_KEY)
  } catch {
    // ignore storage errors
  }
}

export function setUnauthorizedHandler(fn: (() => void) | null): void {
  unauthorizedHandler = fn
}

export function notifyUnauthorized(): void {
  unauthorizedHandler?.()
}

function parseRetryAfter(raw: string | null): number | undefined {
  if (!raw) return undefined
  const seconds = Number.parseInt(raw, 10)
  return Number.isFinite(seconds) && seconds > 0 ? seconds : undefined
}

function defaultMessageFor(status: number): string {
  if (status === 401) return '登录已过期，请重新登录'
  if (status === 403) return '没有权限执行该操作'
  if (status === 404) return '目标不存在'
  if (status === 413) return '文件超出上限'
  if (status === 429) return '操作过于频繁，请稍后再试'
  if (status >= 500) return '服务器暂时不可用，请稍后重试'
  return '请求失败'
}

function authHeaders(): Record<string, string> {
  const headers: Record<string, string> = {}
  if (token) headers.Authorization = `Bearer ${token}`
  return headers
}

async function fetchSameOrigin(path: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(path, {
      ...init,
      credentials: 'same-origin',
    })
  } catch {
    throw new ApiError(0, '网络连接失败，请检查网络后重试')
  }
}

function parseEnvelopeText<T>(text: string): ApiEnvelope<T> | null {
  if (!text) return null
  try {
    return JSON.parse(text) as ApiEnvelope<T>
  } catch {
    return null
  }
}

function throwResponseError(
  response: Response,
  payload: ApiEnvelope<unknown> | null,
  clearSessionOn401: boolean,
  retryAfter: number | undefined,
): never {
  if (response.status === 401 && clearSessionOn401) {
    unauthorizedHandler?.()
  }
  const shape: ApiErrorShape | undefined = payload?.error
  throw new ApiError(
    response.status,
    shape?.message ?? defaultMessageFor(response.status),
    shape?.detail,
    retryAfter,
  )
}

export async function request<T>(
  path: string,
  options: {
    method?: string
    body?: unknown
    clearSessionOn401?: boolean
  } = {},
): Promise<T> {
  const { method = 'GET', body, clearSessionOn401 = true } = options
  const headers = authHeaders()

  let reqBody: BodyInit | undefined
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
    reqBody = JSON.stringify(body)
  }

  const response = await fetchSameOrigin(path, {
    method,
    headers,
    body: reqBody,
  })

  const retryAfter = parseRetryAfter(response.headers.get('Retry-After'))
  if (response.status === 204) return undefined as T

  const payload = parseEnvelopeText<T>(await response.text())

  if (!response.ok) {
    throwResponseError(response, payload, clearSessionOn401, retryAfter)
  }

  if (payload && payload.error) {
    throw new ApiError(response.status, payload.error.message, payload.error.detail, retryAfter)
  }

  if (payload && 'data' in payload) {
    return payload.data as T
  }
  return undefined as T
}

async function downloadBlobRequest(
  path: string,
  clearSessionOn401 = true,
): Promise<{ blob: Blob; contentDisposition: string | null }> {
  const response = await fetchSameOrigin(path, {
    method: 'GET',
    headers: authHeaders(),
  })

  const retryAfter = parseRetryAfter(response.headers.get('Retry-After'))
  if (!response.ok) {
    const text = await response.text().catch(() => '')
    const payload = parseEnvelopeText<never>(text)
    throwResponseError(response, payload, clearSessionOn401, retryAfter)
  }

  const blob = await response.blob()
  return {
    blob,
    contentDisposition: response.headers.get('Content-Disposition'),
  }
}

export const api = {
  get: <T>(path: string, clearSessionOn401 = true) => request<T>(path, { method: 'GET', clearSessionOn401 }),
  post: <T>(path: string, body?: unknown, clearSessionOn401 = true) =>
    request<T>(path, { method: 'POST', body, clearSessionOn401 }),
  put: <T>(path: string, body?: unknown) => request<T>(path, { method: 'PUT', body }),
  patch: <T>(path: string, body?: unknown) => request<T>(path, { method: 'PATCH', body }),
  del: <T>(path: string) => request<T>(path, { method: 'DELETE' }),
  downloadBlob: (path: string, clearSessionOn401 = true) =>
    downloadBlobRequest(path, clearSessionOn401),
}
