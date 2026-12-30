# 单机离线 MCP 托管与验收

运行节点包包含 Linux amd64 的 mcp-runner、最小静态程序镜像文件系统、两种传输的仓储 ZIP、自检程序、Python / Node 示例和部署模板。公司主机只需已有的 Linux Docker、Bash 与常用系统工具。静态示例不用装 Python、Node、Go，不拉镜像，也不需要公司网络。平台默认关闭托管。

## 先验证本机 Docker

核对交付来源和外部校验值，在 Linux 本地可执行文件系统上解包，以有权访问本机 /var/run/docker.sock 的运维账号执行。不要把配置、密钥和业务 ZIP 放进自检目录。

```bash
sha256sum -c mcp-runner-linux-amd64.tar.gz.sha256
tar -xzf mcp-runner-linux-amd64.tar.gz
cd mcp-runner-linux-amd64
bash verify.sh
```

出现两条 PASS 后，可在现场选择一条完整链路验证命令。它会先重复上面的检查。第一条使用原离线包约定的本地镜像。其余两条演示指定镜像，需提前确认镜像存在且可信。

```bash
bash verify.sh --agent
bash verify.sh --agent pgvector/pgvector:pg17
bash verify.sh --agent pgvector/pgvector:pg17 bitnamilegacy/minio:latest
```

三条 PASS 才代表完整自检通过。默认 PostgreSQL 镜像名为 `capability-hub-postgres:20261101-pg17`，需要兼容官方 pgvector PostgreSQL 17 的初始化方式。第三个参数可选，镜像需支持 `minio server /data`。省略时对象存储使用进程内替身，上传走市场表单。指定时走网页同款分片上传、合并和校验流程。

| 检查 | 实际经过的路径 |
| --- | --- |
| 默认 | 临时 Unix 套接字、一次性随机密钥、导入带随机标签的空白基础镜像、ZIP 解包、创建容器、列工具、两次查询、停机拒绝、启动、重启、移除 |
| 追加 `--agent` | 进程内 Gin 路由、独立 PostgreSQL 容器和临时库、项目迁移、审核、权限拒绝、River 入队执行、工具授权、申请 Agent 外部令牌并调用、停机后 409、恢复、移除后重部署不继承授权、下线回收 |

临时数据库和可选 MinIO 使用随机口令和随机的 127.0.0.1 端口，脚本退出时清理本次创建的资源。无需公司站点、模型或飞书凭证。登录会话和模型响应为测试数据，模型按固定顺序请求两次真实工具调用并检查返回结果。未覆盖公司的反向代理、原有数据库升级、模型质量和外部渠道。仅需验证时，到此为止。

若提示镜像缺失，先向运维确认现有标签。若出现 `engine` 或 `probe`，检查 Docker 版本、可用磁盘、cgroup、可执行挂载点和 SELinux 拒绝记录。自检用 /tmp，应允许本机执行并支持 Docker 绑定挂载。异常中断后仅按脚本提示的临时目录和容器 ID 排查，切勿全局清理 Docker 或停掉现有站点。

## 接入同机平台

以下步骤会修改现场主机，仅在验收通过、确认变更窗口后执行。运行节点是主机上的独立进程，使用本机 Docker CLI。后端只挂载专用 Unix 套接字目录，工具容器看不到该套接字、Docker API 或平台环境。Docker 控制权限很高，账号仅供可信运维使用，禁止给平台账号或用户开放。[Docker 守护进程的安全边界](https://docs.docker.com/engine/security/)

1. 核对现场 Linux amd64、Docker CLI、`/var/run/docker.sock`、systemd 和 docker 用户组。准备无交互登录的系统用户 `hub-mcp`，其主组同名，GID 不为 0。服务仅通过 systemd 附加 docker 组。若启用了 SELinux，请由运维按最小范围配置允许容器读取程序和探针的挂载标签，保留系统防护。
2. 在新解出的节点目录执行以下命令。首次配置只创建 `/opt/hub-mcp` 和独立的本地基础镜像。脚本拒绝覆盖现有目录，生成两份权限为 0600 的环境文件，令牌只在服务器产生。不要开启 shell 跟踪，避免打印环境和渲染后的 Compose 配置。

```bash
sudo bash configure.sh
sudo install -m 644 /opt/hub-mcp/hub-mcp.service /etc/systemd/system/hub-mcp.service
sudo systemctl daemon-reload
sudo systemctl enable hub-mcp.service
sudo systemctl start hub-mcp.service
sudo systemctl is-active hub-mcp.service
sudo test -S /opt/hub-mcp/socket/node.sock
```

3. 应用需要本次前后端和迁移 0035。另一个应用更新包的 README 说明如何用现场旧镜像生成新标签，单独安装节点不会改变旧版站点。先备份配置和数据库并验证可恢复性。确认实际旧版本、接入的对象存储、回调地址、模型和原有数据库的向量维度。在原离线部署目录更新经批准的新应用镜像标签，再运行 `bash scripts/verify-migrations.sh` 验证空白临时库升级与回退。另用脱敏备份演练存量升级。后端启动时会执行项目和 River 迁移。
4. 原离线包 `scripts/common.sh` 显式指定了基础 Compose 文件。要让该版本的启动和后续重建均使用节点，先在现场备份此文件，在 `dc()` 两个分支中已有的 `-f "$ROOT/compose.yaml"` 后各加 `-f /opt/hub-mcp/compose.runner.yaml`。新配置只给 backend 增加 env_file、socket GID 与只读目录挂载。现场若用其它编排方式，请对照该文件配置，并确认原环境中没有同名空变量覆盖。以能读取两份环境文件的运维账号执行。先执行 `source scripts/common.sh` 和 `dc --profile app config -q`，再按原站点流程更新 frontend、gateway 并运行 `bash scripts/start-backend.sh`，保留已有的上线前检查。确认 backend 健康、`/api/v1` 仍走原后端，旧客户端若使用平台 A1 也要保留 `/mcp` 转发。无需为托管服务映射任何对外端口。
5. 确认功能后保管环境文件和持久目录，勿将它们加入升级包。轮换时在维护窗口同步替换两端的 `MCP_RUNNER_TOKEN` 并重启节点、重建后端容器。单独替换其中一个会中断通信。

## 在网页验收

| ZIP | 传输 | 运行环境 | 入口 |
| --- | --- | --- | --- |
| examples/warehouse-stdio.zip | stdio | Linux 可执行文件 | server |
| examples/warehouse-streamable-http.zip | streamable-http | Linux 可执行文件 | server |
| examples/warehouse-python.zip | stdio | Python | server.py |
| examples/warehouse-node.zip | stdio | Node.js | server.cjs |

1. 先选第一行。在发布 MCP 时上传 ZIP，填写新版本、选择对应传输、鉴权 `none`、留空 Endpoint，把 `examples/tools.json` 数组粘贴到工具清单，提交审核。上传不会启动任何代码。
2. 审核上线后由平台管理员在市场详情的「MCP 运行托管」核对来源和程序内容、填写运行环境与入口，点击「部署并启动」。核验后应显示「运行中」。声明的每个工具必须出现在实际清单中，inputSchema 以 JSON 对象比对，键顺序不影响，数组顺序和属性须一致。未登记工具不会自动开放。
3. 在 Agent 中心的「工具管理」核实两个工具只读并分别启用。新建或编辑 Agent，绑定此版本的 stock 和 location，选用已在平台配置的支持工具调用的模型。提示词可填「查询库存与库位时分别调用两个工具，严格依据返回值作答」。发布并启动 Agent。
4. 在调试对话输入「分别查物料 A 的库存和库位」，期望有两条工具记录以及「库存 16，库位 A-01」。物料 B 对应 8 和 B-02。若飞书和模型网络未开通，先用 `--agent` 证明执行路径，待接入真实模型再验收问答。飞书机器人继续绑定这个 Agent，无需为每个 MCP 新增机器人代码。
5. 停止服务后重试，调用应被拒绝。启动或重启后应重新核验并恢复。移除后市场 ZIP 仍可下载，重新部署必须重新授权。下线和换版都会撤销旧授权并异步移除旧容器，Agent 换版本需修改绑定并重新审核。操作和结果可在审计日志查看。

## 离线与隔离约束

- ZIP 上限 500 MiB，解压上限 2 GiB，最多 20,000 个条目，拒绝越界、链接、加密和重名路径。入口相对 ZIP 根目录，路径段仅允许英文字母、数字、点、下划线、连字符，以英文字母、数字或下划线开头。整条路径最多 240 字节。运行节点按已发布 SHA-256 复核，入口不接受命令和参数。
- 静态程序镜像没有 shell 和系统库，程序应为 Linux amd64 静态可执行文件。可选 Python / Node 必须预先将可信镜像离线导入 Docker，在 `/opt/hub-mcp/node.env` 写入 `MCP_IMAGE_PYTHON` 或 `MCP_IMAGE_NODE` 的本地镜像 ID 后重启节点。要求镜像有 python3 或 node，无内置凭证、无 VOLUME 声明，支持 UID 65532。依赖提前放入镜像，或以同架构同系统的普通文件随 ZIP 分发。不能把 Windows 虚拟环境、符号链接或需运行安装脚本的项目直接打包。节点不会运行 pip、npm 或 Dockerfile。
- 每个服务一个容器，非 root，根目录与 /app 只读，/tmp 64 MiB 临时盘，1 CPU、256 MiB 内存、64 个进程。无端口映射、无自动拉取、无服务日志持久化，程序应无状态。stdio 每次调用启动新进程，容器内 HTTP 固定为 `http://127.0.0.1:8080/mcp`。首次就绪检查约 20 秒，单次探针约 8 秒。控制台的运行状态反映容器和最近一次启动检查，不能代替业务健康监控。
- 工具容器采用 `--network=none`，仅有回环接口。即使运维放开宿主机网络，工具也无法访问 WMS、数据库和公网。[Docker 的 none 网络](https://docs.docker.com/engine/network/drivers/none/) 当前可跑离线计算和随包数据。需要访问业务接口时，先约定目标主机、协议、端口和只读凭据，再增加受控出口，或使用既有的可信远程 MCP 接口。模型和飞书由平台后端另行访问。仅部署审过源码与依赖的内部包，隔离措施无法证明上传代码安全或真的只读。
- River 工作队列 `mcp_runtime` 两个执行槽，任务按版本与修订号去重。数据库等执行异常最多尝试三次，未完成记录由巡检重新投递。停止、移除失败时按 1、2、4、8、16、32、60 分钟退避，之后最多每小时一次，恢复前禁止调用。节点无法联系时不能保证物理容器已停，请核对节点状态。容器不随 Docker 自动重启，主机重启后需检查市场运行状态，按需重新部署和授权。持久化整个 `/opt/hub-mcp/data`，其中 `.revision-*` 用来拒绝旧操作，移除实例后也要保留。一个数据目录只允许一个节点进程使用。
- 回退前先在平台移除所有实例并等候回收，核对未完成任务、Docker 容器和审计结果。0035 遇到非空部署会拒绝降级。按演练好的对应版本回退方案操作，不直接复用旧镜像覆盖已迁移数据库。

## 后续拆分为独立运行机

运行节点无需访问 PostgreSQL、对象存储、飞书或模型。平台仅发送版本元数据、ZIP 流和获准的调用请求。新节点准备相同镜像与可执行文件。配置 `MCP_RUNNER_LISTEN=https://内网地址:端口` 和证书路径 `MCP_RUNNER_TLS_CERT`、`MCP_RUNNER_TLS_KEY`。平台改为 `MCP_RUNNER_URL=https://证书对应的内部域名:端口`，若用内部 CA，则只读挂载证书并配置 `MCP_RUNNER_CA_FILE` 为容器内路径。两端使用同一个独立随机令牌，至少 32 个字符。仅放行平台后端到该节点的 HTTPS。禁止暴露 Docker TCP API。

首版每套平台配置一个节点。先移除旧机部署并确认回收，再切换地址、移除单机 socket 挂载，在新机重新部署和授权。暂不提供自动搬迁、多机调度或故障切换。

## 构建机复现

仓库根目录在已有依赖缓存的 WSL 或 Linux 中运行 `bash deploy/mcp-runner/package.sh /tmp/mcp-release`。构建机需要项目 Go 工具链、Python 3 和 tar，发布包不包含本机配置或令牌。应用更新包的独立构建方法见源码目录的 APP-OFFLINE.md。
