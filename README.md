# nexuswork-plugin-zentao

面向 **NexusWork** 人机协同作业平台的官方开源 **禅道（ZenTao）** 协同与无感同步插件（Protocol v1.1）。

直连禅道官方 **REST API v1（`/api.php/v1/`）**，无需在禅道服务端安装任何额外插件，兼容禅道 15.x ~ 21.x 开源版、企业版与旗舰版。

## 核心能力

- **与 Jira 插件同构的无感交互体验**：零多余侧边栏菜单，直接在 NexusWork 原生空间实体视图中协同；单栏插件配置页，支持双边全动态实体类型映射（`Product / Project / Execution / Story / Task / Bug` → 当前工作空间任意实体）。
- **多父级关系与执行改排自动切边**：基于平台 `entityUpserts` 幂等镜像引擎，自动重建项目、执行（迭代）、需求、任务与缺陷的上下级和归属关系；禅道调整所属执行时自动平滑切换迭代边，不破坏 AI 租约与交付物。
- **HTML 富文本清洗与脱敏**：自动将禅道需求描述、验收标准与 Bug 复现步骤中的 HTML 清洗为干净 Markdown 并脱敏敏感凭据，自动注入 AI 上下文（`prompt_context`）。
- **不死锁工作流硬门禁（4 条）**：
  - `zentao.story_reviewed`：研发启动前拦截未评审或变更待确认（`changed`）的需求；
  - `zentao.no_active_p1_bugs`：提测/上线前拦截未解决的 S1/S2 严重缺陷；
  - `zentao.linked_bugs_resolved`：上线前允许已解决（`resolved`）待 QA 验收与已关闭（`closed`）均放行，避免上线死锁；
  - `zentao.all_linked_closed`：上线后归档收口校验全部关联项已关闭。
- **6 个分权 MCP 工具与终态硬红线**：
  - 只读：`list_products_and_executions`、`list_execution_items`、`get_story`、`get_bug`；
  - 受控写：`resolve_bug`（仅置 `resolved + fixed`，需显式开启 `allowAgentResolveBug`）、`finish_task`（需显式开启 `allowAgentFinishTask`）；
  - **代码级永久禁止 AI 直接关闭（`close`）禅道需求或缺陷**。

## 容器与本地运行

```bash
# 拉取官方公开镜像（支持 linux/amd64 与 linux/arm64）
podman run -d --name nexuswork-plugin-zentao -p 8080:8080 \
  ghcr.io/nexuscube-technology/nexuswork-plugin-zentao:1.0.0

# 本地测试与构建
make vet
make test
make build
```

## 开源协议

[Apache License 2.0](./LICENSE)
