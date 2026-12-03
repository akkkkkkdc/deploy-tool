/**
 * 构建期注入的版本号。
 *
 * 值来自仓库根目录的 VERSION 文件（vite.config.ts 读进去 define 进来的），
 * 应用界面、GitHub Release、README 都以它为准 —— 只有一处要改。
 */
declare const __APP_VERSION__: string
