export class ApiError extends Error {
  status: number
  code: string
  constructor(status: number, code: string, message: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

interface ApiEnvelope<T> {
  ok: boolean
  data: T
  error?: { code: string; message: string }
}

export async function apiRequest<T>(
  method: string,
  path: string,
  body?: unknown,
  opts: { headers?: Record<string, string>; signal?: AbortSignal } = {},
): Promise<T> {
  const headers: Record<string, string> = { ...(opts.headers || {}) }
  let payload: BodyInit | undefined
  if (body instanceof ReadableStream || body instanceof Blob || body instanceof ArrayBuffer || ArrayBuffer.isView(body) || body instanceof FormData) {
    payload = body as BodyInit
  } else if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
    payload = JSON.stringify(body)
  }

  const res = await fetch(path, {
    method,
    headers,
    body: payload,
    credentials: 'include',
    signal: opts.signal,
  })

  const ct = res.headers.get('content-type') || ''
  if (!ct.includes('application/json')) {
    if (!res.ok) throw new ApiError(res.status, 'http_error', `HTTP ${res.status}`)
    return undefined as T
  }

  const env = (await res.json()) as ApiEnvelope<T>
  if (!res.ok || !env.ok) {
    throw new ApiError(res.status, env.error?.code || 'api_error', env.error?.message || `HTTP ${res.status}`)
  }
  return env.data
}

export const api = {
  get: <T>(path: string, signal?: AbortSignal) => apiRequest<T>('GET', path, undefined, { signal }),
  post: <T>(path: string, body?: unknown, signal?: AbortSignal) => apiRequest<T>('POST', path, body, { signal }),
  put: <T>(path: string, body?: unknown, signal?: AbortSignal) => apiRequest<T>('PUT', path, body, { signal }),
  patch: <T>(path: string, body?: unknown, signal?: AbortSignal) => apiRequest<T>('PATCH', path, body, { signal }),
  del: <T>(path: string, body?: unknown, signal?: AbortSignal) => apiRequest<T>('DELETE', path, body, { signal }),
}
