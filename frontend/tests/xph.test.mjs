import assert from 'node:assert/strict'
import test from 'node:test'
import {
  AAD_SIZE,
  ALGO_AES_GCM,
  DEFAULT_BLOCK_LOG2,
  HEADER_SIZE,
  MAGIC,
  TAG_SIZE,
  blockNonce,
  chunkRange,
  decryptAll,
  parseHeader,
} from '../src/crypto/xph.ts'

async function encryptXphForTest(plainBytes, rawDek, noncePrefix = 0x12345678, blockLog2 = DEFAULT_BLOCK_LOG2) {
  const blockSize = 1 << blockLog2
  const blockCount = plainBytes.byteLength === 0 ? 0 : Math.ceil(plainBytes.byteLength / blockSize)
  const cipherSize = HEADER_SIZE + plainBytes.byteLength + blockCount * TAG_SIZE
  const out = new Uint8Array(cipherSize)

  out.set(new TextEncoder().encode(MAGIC), 0)
  out[8] = ALGO_AES_GCM
  out[9] = blockLog2
  const dv = new DataView(out.buffer)
  dv.setUint16(10, 0, true)
  crypto.getRandomValues(out.subarray(12, 28))
  dv.setUint32(28, plainBytes.byteLength >>> 0, true)
  dv.setUint32(32, Math.floor(plainBytes.byteLength / 0x100000000) >>> 0, true)
  dv.setUint32(36, noncePrefix >>> 0, true)

  const aad = out.subarray(0, AAD_SIZE)
  const key = await crypto.subtle.importKey('raw', rawDek, { name: 'AES-GCM', length: 256 }, false, ['encrypt'])

  let writeOff = HEADER_SIZE
  for (let i = 0; i < blockCount; i++) {
    const start = i * blockSize
    const end = Math.min(plainBytes.byteLength, start + blockSize)
    const slice = plainBytes.subarray(start, end)
    const iv = blockNonce(noncePrefix, i)
    const sealed = await crypto.subtle.encrypt(
      { name: 'AES-GCM', iv, additionalData: aad, tagLength: TAG_SIZE * 8 },
      key,
      slice,
    )
    out.set(new Uint8Array(sealed), writeOff)
    writeOff += sealed.byteLength
  }
  return out
}

test('XPHCRPT1 multi-block WebCrypto encrypt -> parseHeader -> decryptAll round-trip', async () => {
  const rawDek = crypto.getRandomValues(new Uint8Array(32))
  // 2.25 MiB to span 3 blocks at 1 MiB block size (blockLog2 = 20)
  const plain = new Uint8Array(2 * 1024 * 1024 + 262144)
  for (let i = 0; i < plain.length; i++) plain[i] = (i * 31) & 0xff

  const cipher = await encryptXphForTest(plain, rawDek)
  const hdr = parseHeader(cipher)
  assert.equal(hdr.plainSize, plain.byteLength)
  assert.equal(hdr.blockCount, 3)
  assert.equal(hdr.cipherSize, cipher.byteLength)

  const dec = await decryptAll(cipher, rawDek)
  assert.deepEqual(dec, plain)

  // Tamper ciphertext byte -> must fail GCM authentication
  const tampered = new Uint8Array(cipher)
  tampered[HEADER_SIZE + 100] ^= 0xff
  await assert.rejects(() => decryptAll(tampered, rawDek))
})

test('XPHCRPT1 empty 0-byte file round-trip', async () => {
  const rawDek = crypto.getRandomValues(new Uint8Array(32))
  const cipher = await encryptXphForTest(new Uint8Array(0), rawDek)
  assert.equal(cipher.byteLength, HEADER_SIZE)
  const dec = await decryptAll(cipher, rawDek)
  assert.equal(dec.byteLength, 0)
})

test('XPHCRPT1 chunkRange alignment math', async () => {
  const rawDek = crypto.getRandomValues(new Uint8Array(32))
  const plain = new Uint8Array(2 * 1024 * 1024 + 1000)
  const cipher = await encryptXphForTest(plain, rawDek)
  const hdr = parseHeader(cipher)

  // Offset inside block 1, crossing into block 2
  const plan = chunkRange(hdr, 1024 * 1024 + 500, 1024 * 1024)
  assert.equal(plan.first, 1)
  assert.equal(plan.last, 2)
  assert.equal(plan.skip, 500)
  assert.equal(plan.start, HEADER_SIZE + 1 * (1024 * 1024 + TAG_SIZE))
})
