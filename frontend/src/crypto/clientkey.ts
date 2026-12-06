export interface ClientRSAJWK {
  kty: string
  n: string
  e: string
}

interface KeyState {
  pair: CryptoKeyPair
  jwk: ClientRSAJWK
}

let cachedPromise: Promise<KeyState | null> | null = null

export function hasWebCrypto(): boolean {
  return typeof globalThis.crypto !== 'undefined' && !!globalThis.crypto.subtle
}

async function createEphemeralPair(): Promise<KeyState | null> {
  if (!hasWebCrypto()) return null
  try {
    const pair = await crypto.subtle.generateKey(
      {
        name: 'RSA-OAEP',
        modulusLength: 2048,
        publicExponent: new Uint8Array([1, 0, 1]),
        hash: 'SHA-256',
      },
      false,
      ['encrypt', 'decrypt'],
    )
    const exported = await crypto.subtle.exportKey('jwk', pair.publicKey)
    if (!exported.n || !exported.e) return null
    return {
      pair,
      jwk: { kty: 'RSA', n: exported.n, e: exported.e },
    }
  } catch {
    return null
  }
}

export function getKeyPairState(): Promise<KeyState | null> {
  if (!cachedPromise) {
    cachedPromise = createEphemeralPair()
  }
  return cachedPromise
}

export async function getClientJWK(): Promise<ClientRSAJWK | undefined> {
  const st = await getKeyPairState()
  return st?.jwk
}

export async function unwrapDEK(keyEnvelopeBase64: string): Promise<Uint8Array> {
  const st = await getKeyPairState()
  if (!st) throw new Error('当前环境不支持 WebCrypto RSA 解密')
  const bin = atob(keyEnvelopeBase64)
  const buf = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) buf[i] = bin.charCodeAt(i)
  const plainBuf = await crypto.subtle.decrypt({ name: 'RSA-OAEP' }, st.pair.privateKey, buf)
  return new Uint8Array(plainBuf)
}
