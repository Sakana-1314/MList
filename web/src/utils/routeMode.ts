/**
 * 路由模式：默认 History 路由（后端对非 API 路径回退 index.html）。
 * 静态托管（GitHub Pages 演示站）没有服务端回退，构建时用 VITE_HASH_ROUTER=1 切到 hash 路由。
 *
 * 两种模式下「虚拟路径」的承载方式不同：
 * - History 模式：路径放在 URL 的 `#` 后，如 `/files#/movies/2024`、`/watch#/movies/a.mp4`；
 * - hash 模式：整个路由都在 `#` 后，如 `#/files/movies/2024`（hash 里不能再嵌一层 `#`）。
 */
export const USE_HASH_ROUTER = import.meta.env.VITE_HASH_ROUTER === '1'
