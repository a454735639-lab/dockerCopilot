/** @type {import('next').NextConfig} */
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))

const nextConfig = {
  output: 'export',
  basePath: '/m',
  assetPrefix: '/m',
  trailingSlash: true,
  // 固定构建 ID：Next 默认每次构建随机生成，会让 front/mobile 下
  // index.html、404.html 与 _next/static/<buildId>/ 的文件名变化，镜像无法复现。
  generateBuildId: async () => 'dockerCopilot',
  turbopack: {
    root: __dirname,
  },
  images: {
    unoptimized: true,
  },
}

export default nextConfig
