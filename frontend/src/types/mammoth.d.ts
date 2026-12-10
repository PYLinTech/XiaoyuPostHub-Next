declare module 'mammoth/mammoth.browser.min.js' {
  interface MammothImage {
    contentType: string
    altText?: string
    readAsArrayBuffer(): Promise<ArrayBuffer>
  }
  interface MammothImageAttributes {
    src: string
    loading?: 'lazy' | 'eager'
    decoding?: 'async' | 'sync' | 'auto'
    alt?: string
    class?: string
    'data-xph-img'?: string
  }
  interface MammothOptions {
    convertImage?: unknown
  }
  interface MammothResult {
    value: string
    messages: Array<{ type: string; message: string }>
  }
  interface MammothBrowserApi {
    images: {
      imgElement(handler: (image: MammothImage) => Promise<MammothImageAttributes>): unknown
    }
    convertToHtml(input: { arrayBuffer: ArrayBuffer }, options?: MammothOptions): Promise<MammothResult>
  }
  const mammoth: MammothBrowserApi
  export default mammoth
}
