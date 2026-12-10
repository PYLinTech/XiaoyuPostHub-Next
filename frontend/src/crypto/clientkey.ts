interface KeyState {
  pair: CryptoKeyPair
  publicKeySpki: string
}

let cachedPromise: Promise<KeyState | null> | null = null

export function hasWebCrypto(): boolean {
  return typeof globalThis.crypto !== 'undefined' && !!globalThis.crypto.subtle
}

function bytesToBase64(bytes: Uint8Array): string {
  let bin = ''
  for (let i = 0; i < bytes.length; i++) {
    bin += String.fromCharCode(bytes[i])
  }
  return btoa(bin)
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
    const spki = await crypto.subtle.exportKey('spki', pair.publicKey)
    return {
      pair,
      publicKeySpki: bytesToBase64(new Uint8Array(spki)),
    }
  } catch {
    return null
  }
}

function getKeyPairState(): Promise<KeyState | null> {
  if (!cachedPromise) {
    cachedPromise = createEphemeralPair().then((res) => {
      if (!res) cachedPromise = null
      return res
    })
  }
  return cachedPromise
}

export async function getClientPublicKey(): Promise<string | undefined> {
  const st = await getKeyPairState()
  return st?.publicKeySpki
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
