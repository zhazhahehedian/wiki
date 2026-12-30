# 离线更新 Capability Hub 应用镜像

此包只生成两个应用镜像。构建过程中不会连接数据库、更改现用标签、修改部署目录或启动应用。MCP 运行节点和运行镜像需单独部署。

## 在现场服务器生成镜像

使用 Linux amd64 的现有 Docker 引擎。此步骤适配公司离线环境的 Docker 26 本地构建器和 20261101-c0c150b 版前后端镜像。请将可信来源的完整更新包解压到全新目录，先核对发布方提供的整包校验值。进入包含 TAG 的 app-update 目录后执行

```sh
sha256sum -c SHA256SUMS
cat TAG
sudo bash build-images.sh
```

默认基础镜像为 `capability-hub-backend:20261101-c0c150b` 和 `capability-hub-frontend:20261101-c0c150b`。若现场已有兼容版本，可传一个共同的旧标签，或依次给出后端和前端的两个旧标签。例如

```sh
sudo bash build-images.sh 20261101-c0c150b 20261101-c0c150b
```

只需选一条构建命令。脚本会核对已有镜像及架构，任一目标标签已存在就停止。请勿并发构建同一标签。如果中途失败，已生成的新镜像将保留。排查原因后，使用新标签重新打包。不会拉取缺少的基础镜像。请使用最初发布的标准镜像作为基底，避免重复叠加升级层。

旧版后端需要 Alpine、app 用户、CA 证书和时区数据。前端需要 Node 20 Alpine、app 用户及 pnpm 布局中版本匹配的 sharp 和 libvips 的 linuxmusl-x64 原生模块。新版镜像在独立层中清除旧 /app 并重新放入应用，只复用这对兼容的原生库。前端构建最后会校验 server.js 语法并加载 Next 和 sharp。检查失败时请核对基础镜像，不要使用工作站的 glibc 模块替代 Alpine 模块。

## 切换前检查

成功后脚本输出 BACKEND_IMAGE 和 FRONTEND_IMAGE 两行供运维核对。运行中的站点依然使用旧镜像。切换需另行安排维护窗口，备份原配置和数据库并验证备份可读，在临时库验证迁移，核对新版后端配置、反向代理和 MCP 节点连通性后，按原站点发布流程更新配置和启动服务。不要直接将此包传给原先使用 docker load 的升级脚本。数据库已经迁移时，不能只切回旧镜像。

## 在构建机重新打包

在仓库根目录，使用 Linux amd64 或 WSL 原有的 Go、Node 和 Linux 前端依赖。要求本地 Go 模块缓存完整，frontend/node_modules 匹配当前锁文件。指定尚不存在的目录，最后一个参数可显式指定新镜像标签，省略时以 UTC 时间生成。

```sh
bash deploy/mcp-runner/package-app.sh /tmp/new-release/app-update 20261230-hub-app
```

脚本编译当前工作区的静态 server、migrate，并在 /tmp 的隔离副本中以空 NEXT_PUBLIC_API_BASE_URL 全新编译同源站点。只打包 standalone、静态资源和 public，不使用工作区 .next 或加载 .env 文件。依赖不完整会停止。请为 /tmp 留出复制 node_modules 及构建缓存的空间。

如果同一发布批次只有后端发生变更，可以显式复用本机刚完成的可信前端包。此操作会核对前一版的校验和，重新编译后端并写入另一个全新目录。前端代码或依赖更新时请完整重建。

```sh
bash deploy/mcp-runner/package-app.sh --reuse-frontend /tmp/new-release/app-update /tmp/new-release/app-final
```
