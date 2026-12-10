import { extensionOf } from '@/lib/filekind'
import { mediaKind } from '@/lib/mediaFormats'

export const MAX_NON_STREAM_PREVIEW_BYTES = 300 * 1024 * 1024

export type PreviewKind =
  | 'image'
  | 'special-image'
  | 'video'
  | 'audio'
  | 'pdf'
  | 'markdown'
  | 'text'
  | 'docx'
  | 'doc'
  | 'spreadsheet'
  | 'pptx'
  | 'ppt'
  | 'ebook'
  | 'archive'
  | 'unsupported'

const IMAGE_EXTS = new Set(['png', 'jpg', 'jpeg', 'gif', 'webp', 'avif', 'bmp', 'svg', 'ico'])
const SPECIAL_IMAGE_EXTS = new Set(['heic', 'heif', 'tif', 'tiff', 'psd'])
const MARKDOWN_EXTS = new Set(['md', 'markdown', 'mdx'])
const TEXT_EXTS = new Set([
  'txt', 'json', 'xml', 'yaml', 'yml', 'toml', 'ini', 'conf', 'cfg', 'env',
  'log', 'csv', 'tsv', 'html', 'htm', 'css', 'scss', 'less', 'js', 'mjs', 'cjs',
  'ts', 'mts', 'cts', 'jsx', 'tsx', 'vue', 'go', 'py', 'rs', 'java', 'kt',
  'c', 'h', 'cpp', 'hpp', 'sh', 'bash', 'zsh', 'sql',
])
const SPECIAL_TEXT_NAMES = new Set([
  'dockerfile', 'makefile', 'license', 'readme', 'gemfile', 'procfile', 'vagrantfile', 'cmakelists.txt',
])
const DOCX_EXTS = new Set(['docx'])
const DOC_EXTS = new Set(['doc', 'rtf'])
const SPREADSHEET_EXTS = new Set(['xlsx', 'xls', 'xlsm', 'xlsb', 'ods'])
const PPTX_EXTS = new Set(['pptx'])
const PPT_EXTS = new Set(['ppt'])
const EBOOK_EXTS = new Set(['epub', 'mobi', 'azw', 'azw3', 'kf8'])
const ARCHIVE_EXTS = new Set(['zip', 'tar', 'gz', 'tgz', 'rar', '7z', 'bz2', 'xz'])

export function isStreamPreviewKind(kind: PreviewKind): boolean {
  return kind === 'video' || kind === 'audio' || kind === 'pdf' || kind === 'image'
}

export function detectPreviewKind(fileName: string, mimeType = ''): PreviewKind {
  const media = mediaKind(fileName, mimeType)
  if (media) return media

  const mime = mimeType.split(';')[0].trim().toLowerCase()
  const ext = extensionOf(fileName)

  if (SPECIAL_IMAGE_EXTS.has(ext) || mime === 'image/heic' || mime === 'image/heif' || mime === 'image/tiff' || mime === 'image/vnd.adobe.photoshop') {
    return 'special-image'
  }
  if (IMAGE_EXTS.has(ext) || mime.startsWith('image/')) {
    return 'image'
  }
  if (ext === 'pdf' || mime === 'application/pdf') {
    return 'pdf'
  }
  if (DOCX_EXTS.has(ext) || mime === 'application/vnd.openxmlformats-officedocument.wordprocessingml.document') {
    return 'docx'
  }
  if (DOC_EXTS.has(ext) || mime === 'application/msword' || mime === 'application/rtf' || mime === 'text/rtf') {
    return 'doc'
  }
  if (
    SPREADSHEET_EXTS.has(ext) ||
    mime === 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet' ||
    mime === 'application/vnd.ms-excel' ||
    mime === 'application/vnd.oasis.opendocument.spreadsheet'
  ) {
    return 'spreadsheet'
  }
  if (PPTX_EXTS.has(ext) || mime === 'application/vnd.openxmlformats-officedocument.presentationml.presentation') {
    return 'pptx'
  }
  if (PPT_EXTS.has(ext) || mime === 'application/vnd.ms-powerpoint') {
    return 'ppt'
  }
  if (EBOOK_EXTS.has(ext) || mime === 'application/epub+zip' || mime === 'application/x-mobipocket-ebook') {
    return 'ebook'
  }
  if (
    ARCHIVE_EXTS.has(ext) ||
    mime === 'application/zip' ||
    mime === 'application/x-zip-compressed' ||
    mime === 'application/x-tar' ||
    mime === 'application/gzip' ||
    mime === 'application/x-rar-compressed' ||
    mime === 'application/vnd.rar' ||
    mime === 'application/x-7z-compressed'
  ) {
    return 'archive'
  }
  if (MARKDOWN_EXTS.has(ext) || mime === 'text/markdown') {
    return 'markdown'
  }
  if (
    TEXT_EXTS.has(ext) ||
    SPECIAL_TEXT_NAMES.has(fileName.trim().toLowerCase()) ||
    mime.startsWith('text/') ||
    mime === 'application/json' ||
    mime === 'application/xml'
  ) {
    return 'text'
  }
  return 'unsupported'
}
