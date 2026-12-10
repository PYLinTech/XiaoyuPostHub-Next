type DOMPurifyApi = (typeof import('dompurify'))['default']

let purifyPromise: Promise<DOMPurifyApi> | null = null

export function getSanitizer(): Promise<DOMPurifyApi> {
  if (!purifyPromise) {
    purifyPromise = import('dompurify')
      .then((mod) => mod.default)
      .catch((err) => {
        purifyPromise = null
        throw err
      })
  }
  return purifyPromise
}
