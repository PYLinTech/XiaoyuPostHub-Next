import { readdir, readFile } from 'node:fs/promises'
import { join, relative, resolve, sep } from 'node:path'
import { fileURLToPath, URL } from 'node:url'
import vue from '@vitejs/plugin-vue'
import { build as esbuildBuild } from 'esbuild'
import { defineConfig, type Plugin } from 'vite'

const srcDir = fileURLToPath(new URL('./src', import.meta.url))
const swEntry = fileURLToPath(new URL('./src/delivery/sw-worker.ts', import.meta.url))
const pdfDistDir = fileURLToPath(new URL('./node_modules/pdfjs-dist', import.meta.url))
const archiveDistDir = fileURLToPath(new URL('./node_modules/libarchive.js/dist', import.meta.url))

interface StaticMount {
  prefix: string
  dir: string
  files?: readonly string[]
}

const staticMounts: readonly StaticMount[] = [
  { prefix: '/pdfjs/cmaps/', dir: resolve(pdfDistDir, 'cmaps') },
  { prefix: '/pdfjs/standard_fonts/', dir: resolve(pdfDistDir, 'standard_fonts') },
  {
    prefix: '/libarchive/',
    dir: archiveDistDir,
    files: ['worker-bundle.js', 'libarchive.wasm'],
  },
]

async function bundleServiceWorker(minify: boolean): Promise<string> {
  const result = await esbuildBuild({
    entryPoints: [swEntry],
    bundle: true,
    write: false,
    format: 'iife',
    target: 'es2022',
    minify,
    alias: { '@': srcDir },
  })
  const output = result.outputFiles?.[0]
  if (!output) {
    throw new Error('esbuild 未生成 xph-sw.js 产物')
  }
  return output.text
}

function xphServiceWorkerPlugin(): Plugin {
  return {
    name: 'xph-service-worker',
    configureServer(server) {
      server.middlewares.use(async (req, res, next) => {
        const path = (req.url ?? '').split('?')[0]
        if (path !== '/xph-sw.js') {
          next()
          return
        }
        try {
          const code = await bundleServiceWorker(false)
          res.statusCode = 200
          res.setHeader('Content-Type', 'application/javascript; charset=utf-8')
          res.setHeader('Service-Worker-Allowed', '/')
          res.setHeader('Cache-Control', 'no-store')
          res.end(code)
        } catch (err) {
          next(err as Error)
        }
      })
    },
    async generateBundle() {
      const source = await bundleServiceWorker(true)
      this.emitFile({
        type: 'asset',
        fileName: 'xph-sw.js',
        source,
      })
    },
  }
}

async function collectFiles(dir: string, base = dir): Promise<string[]> {
  const entries = await readdir(dir, { withFileTypes: true })
  const out: string[] = []
  for (const entry of entries) {
    const full = join(dir, entry.name)
    if (entry.isDirectory()) {
      out.push(...(await collectFiles(full, base)))
    } else if (entry.isFile()) {
      out.push(relative(base, full))
    }
  }
  return out
}

function mimeTypeForAsset(filePath: string): string {
  if (filePath.endsWith('.js') || filePath.endsWith('.mjs')) return 'application/javascript; charset=utf-8'
  if (filePath.endsWith('.wasm')) return 'application/wasm'
  if (filePath.endsWith('.txt')) return 'text/plain; charset=utf-8'
  return 'application/octet-stream'
}

function previewStaticAssetsPlugin(): Plugin {
  return {
    name: 'xph-preview-static-assets',
    configureServer(server) {
      server.middlewares.use(async (req, res, next) => {
        const pathname = (req.url ?? '').split('?')[0]
        const mount = staticMounts.find((m) => pathname.startsWith(m.prefix))
        if (!mount) {
          next()
          return
        }
        const root = resolve(mount.dir)
        const rel = decodeURIComponent(pathname.slice(mount.prefix.length))
        if (mount.files && !mount.files.includes(rel)) {
          next()
          return
        }
        const target = resolve(root, rel)
        if (!target.startsWith(root + sep)) {
          res.statusCode = 403
          res.end()
          return
        }
        try {
          const data = await readFile(target)
          res.statusCode = 200
          res.setHeader('Content-Type', mimeTypeForAsset(target))
          res.setHeader('Cache-Control', 'public, max-age=3600')
          res.end(req.method === 'HEAD' ? undefined : data)
        } catch {
          next()
        }
      })
    },
    async generateBundle() {
      for (const mount of staticMounts) {
        const root = resolve(mount.dir)
        const files = mount.files ?? (await collectFiles(root))
        const outPrefix = mount.prefix.slice(1)
        for (const rel of files) {
          const source = await readFile(join(root, rel))
          this.emitFile({
            type: 'asset',
            fileName: `${outPrefix}${rel.split(sep).join('/')}`,
            source,
          })
        }
      }
    },
  }
}

export default defineConfig({
  plugins: [vue(), xphServiceWorkerPlugin(), previewStaticAssetsPlugin()],
  worker: {
    format: 'es',
  },
  optimizeDeps: {
    include: ['mammoth/mammoth.browser.min.js', 'utif2', 'cfb', 'fflate', 'dompurify', 'xlsx', 'pptx-preview'],
  },
  resolve: {
    alias: {
      '@': srcDir,
    },
  },
  server: {
    proxy: {
      '/api/': { target: 'http://127.0.0.1:8080', changeOrigin: false },
      '/d/': { target: 'http://127.0.0.1:8080', changeOrigin: false },
    },
  },
  build: {
    outDir: '../internal/webui/dist',
    emptyOutDir: true,
    sourcemap: false,
    target: 'es2022',
  },
})
