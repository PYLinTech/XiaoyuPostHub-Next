export interface DroppedFileBatch {
  files: File[]
  /** 与 files 一一对应，相对路径包含拖入/选择的顶层目录名。 */
  relativePaths: string[]
  /** 相对路径，不含目标根目录前缀；包含空目录（仅目录入口可枚举）。 */
  directories: string[]
}

interface RootItem {
  entry?: FileSystemEntry
  file?: File
}

function relativePathOf(file: File): string {
  const path = (file as File & { webkitRelativePath?: string }).webkitRelativePath
  return path || file.name
}

async function collectEntry(
  entry: FileSystemEntry,
  prefix: string,
  result: DroppedFileBatch,
): Promise<void> {
  const path = prefix ? `${prefix}/${entry.name}` : entry.name
  if (entry.isFile) {
    const fileEntry = entry as FileSystemFileEntry
    const file = await new Promise<File>((resolve, reject) => fileEntry.file(resolve, reject))
    result.files.push(file)
    result.relativePaths.push(path)
    return
  }
  if (!entry.isDirectory) return

  result.directories.push(path)
  const reader = (entry as FileSystemDirectoryEntry).createReader()
  while (true) {
    const entries = await new Promise<FileSystemEntry[]>((resolve, reject) =>
      reader.readEntries(resolve, reject),
    )
    if (entries.length === 0) return
    await Promise.all(entries.map((child) => collectEntry(child, path, result)))
  }
}

/**
 * 递归读取拖入的目录与文件；DataTransfer.files 在 Chromium/Safari 中
 * 不会包含目录子文件，必须通过 webkitGetAsEntry 展开。
 */
export async function collectDroppedFiles(
  items: readonly DataTransferItem[],
  fallbackFiles: ArrayLike<File>,
): Promise<DroppedFileBatch> {
  const fallback = Array.from(fallbackFiles)
  const roots: RootItem[] = []
  for (const item of items) {
    if (item.kind !== 'file') continue
    const entry = typeof item.webkitGetAsEntry === 'function' ? item.webkitGetAsEntry() : null
    if (entry) {
      roots.push({ entry })
      continue
    }
    const file = item.getAsFile()
    if (file) roots.push({ file })
  }

  const fromFallback = (): DroppedFileBatch => ({
    files: fallback,
    relativePaths: fallback.map((file) => relativePathOf(file)),
    directories: [],
  })
  if (roots.length === 0) return fromFallback()

  const result: DroppedFileBatch = { files: [], relativePaths: [], directories: [] }
  try {
    await Promise.all(
      roots.map(async (root) => {
        if (root.entry) {
          await collectEntry(root.entry, '', result)
        } else if (root.file) {
          result.files.push(root.file)
          result.relativePaths.push(relativePathOf(root.file))
        }
      }),
    )
  } catch (error) {
    if (result.files.length === 0 && fallback.length > 0) return fromFallback()
    throw error
  }

  if (result.files.length === 0 && result.directories.length === 0 && fallback.length > 0) {
    return fromFallback()
  }
  return result
}
