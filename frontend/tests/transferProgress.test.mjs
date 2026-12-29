import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import test from 'node:test'
import ts from 'typescript'

const source = await readFile(new URL('../src/lib/transferProgress.ts', import.meta.url), 'utf8')
const { outputText } = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ESNext },
})
const { summarizeTransferProgress } = await import(
  `data:text/javascript;base64,${Buffer.from(outputText).toString('base64')}`
)

function transfer(id, transferredBytes, totalBytes, state = 'active') {
  return { id, state, totalBytes, transferredBytes }
}

test('weights queued and running uploads and downloads by bytes', () => {
  const progress = summarizeTransferProgress([
    transfer('upload', 200, 800),
    transfer('queued', 0, 100),
    transfer('download', 100, 100),
  ])
  assert.equal(progress.percent, 30)
})

test('completed work stays in the active round after its record is removed', () => {
  const ongoing = transfer('slow', 0, 100)
  let progress = summarizeTransferProgress([transfer('fast', 270, 300), ongoing])
  assert.equal(progress.percent, 67)

  progress = summarizeTransferProgress([transfer('fast', 300, 300, 'done'), ongoing], progress)
  assert.equal(progress.percent, 75)

  progress = summarizeTransferProgress([transfer('slow', 20, 100)], progress)
  assert.equal(progress.percent, 80)
})

test('stopped transfers keep their sent bytes while releasing unneeded bytes', () => {
  const ongoing = transfer('slow', 10, 100)
  let progress = summarizeTransferProgress([transfer('stopped', 50, 100), ongoing])
  assert.equal(progress.percent, 30)

  progress = summarizeTransferProgress([transfer('stopped', 50, 100, 'stopped'), ongoing], progress)
  assert.equal(progress.percent, 40)

  progress = summarizeTransferProgress([transfer('stopped', 0, 100), ongoing], progress)
  assert.equal(progress.percent, 24)
})

test('ignores deduplicated work and downloads that move to the browser', () => {
  const unknown = transfer('browser', 0, undefined)
  const active = transfer('upload', 25, 100)
  let progress = summarizeTransferProgress([unknown, active, transfer('dedup', 0, 100)])
  assert.equal(progress.percent, 12)

  progress = summarizeTransferProgress([
    transfer('browser', 0, undefined, 'skipped'),
    active,
    transfer('dedup', 100, 100, 'skipped'),
  ], progress)
  assert.equal(progress.percent, 25)
})

test('shows a percentage only while there is measurable work, and resets when idle', () => {
  const unknown = transfer('preparing', 0, undefined)
  let progress = summarizeTransferProgress([transfer('saving', 100, 100), unknown])
  assert.equal(progress.percent, 100)

  progress = summarizeTransferProgress([transfer('saving', 100, 100, 'done'), unknown], progress)
  assert.equal(progress.percent, null)
  assert.equal(progress.settledBytes, 100)

  progress = summarizeTransferProgress([], progress)
  assert.equal(progress.settledBytes, 0)
  assert.equal(summarizeTransferProgress([transfer('next', 5, 100)], progress).percent, 5)
})
