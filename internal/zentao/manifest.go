package zentao

import sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"

const (
	PluginKey     = "zentao_sync"
	PluginVersion = "1.0.0"

	ResourceTypeProduct   = "zentao_product"
	ResourceTypeProject   = "zentao_project"
	ResourceTypeExecution = "zentao_execution"
	ResourceTypeItem      = "zentao_item"

	GuardStoryReviewed      = "zentao.story_reviewed"
	GuardNoActiveP1Bugs     = "zentao.no_active_p1_bugs"
	GuardLinkedBugsResolved = "zentao.linked_bugs_resolved"
	GuardAllLinkedClosed    = "zentao.all_linked_closed"

	ActionRefreshSync    = "refresh_sync"
	ActionTriggerSyncNow = "trigger_sync_now"
	ActionResolveBug     = "resolve_bug"
	ActionFinishTask     = "finish_task"
	ActionCreateItem     = "create_item"
	ActionDryRunSync     = "dry_run_sync"

	JobIncrementalSync = "zentao_incremental_sync"

	// nwSyncCommentMarker 写回禅道备注时附带的防回环标记
	nwSyncCommentMarker = "[nw-sync]"
)

// Manifest 返回生产级禅道协同插件自描述清单（Protocol v1.1，与 Jira 插件保持同构交互）
func Manifest() sdk.Manifest {
	return sdk.Manifest{
		Key:           PluginKey,
		DisplayName:   "禅道协同与无感同步",
		Category:      "registry",
		CategoryLabel: "项目管理与协同",
		Description:   "直连禅道 REST API v1（兼容 15.x~21.x 开源/企业/旗舰版，免装禅道端插件），与 Jira 插件同构交互：支持双边全动态实体类型映射（Product/Project/Execution/Story/Task/Bug）、多上级自动挂载与执行改排切边、HTML 富文本清洗、不死锁上线门禁、AI 上下文注入与分权 MCP 工具。",
		Author:        "NexusCube Technology",
		Version:       PluginVersion,
		HomepageURL:   "https://github.com/NexusCube-Technology/nexuswork-plugin-zentao",
		Tags:          []string{"zentao", "agile", "scrum", "sync", "guard", "mcp", "official"},
		Runtime: &sdk.RuntimeSpec{
			Type:        "container",
			Image:       "ghcr.io/nexuscube-technology/nexuswork-plugin-zentao:" + PluginVersion,
			Port:        8080,
			HealthPath:  "/health",
			CPULimit:    "200m",
			MemoryLimit: "256Mi",
		},
		// 严格遵循极简产品定稿：零多余左侧扩展视图（不注册 workspace_page），事项直接融入原生实体视图
		Traits: []string{
			"entity_panel",
			"action",
			"guard",
			"prompt_context",
			"mcp_tool",
			"webhook",
			"entity_hook",
			"scheduled_job",
		},
		ConfigSchema: []sdk.ConfigFieldSpec{
			{
				Key:         "zentaoBaseUrl",
				Label:       "禅道服务地址",
				Type:        "url",
				Required:    true,
				Placeholder: "https://zentao.company.com 或 http://zentao:80",
				HelpText:    "禅道站点根地址（自动兼容带或不带 /zentao 上下文路径，末尾无需斜杠）",
			},
			{
				Key:         "account",
				Label:       "禅道登录账号",
				Type:        "text",
				Required:    true,
				Placeholder: "nexuswork-bot 或 admin",
				HelpText:    "建议使用专用协同账号，并授予目标产品、项目与执行的访问权限",
			},
			{
				Key:         "password",
				Label:       "禅道账号密码",
				Type:        "password",
				Required:    true,
				Secret:      true,
				Placeholder: "输入禅道登录密码",
				HelpText:    "AES-256-GCM 加密存储，运行时自动通过 /api.php/v1/tokens 换取与续期 Token",
			},
			{
				Key:          "autoSyncEnabled",
				Label:        "开启自动同步到当前空间",
				Type:         "boolean",
				DefaultValue: "false",
				HelpText:     "默认关闭（仅在事项抽屉按需搜索绑定）；开启后按下方范围与实体类型映射自动同步到原生看板",
			},
			{
				Key:         "projectIds",
				Label:       "同步的禅道项目 ID",
				Type:        "text",
				Placeholder: "3,4（多个用英文逗号分隔，留空则拉取首个可见项目）",
				HelpText:    "限定自动同步与元数据发现覆盖的禅道项目与执行范围，避免拉入无关项目",
			},
			{
				Key:         "productIds",
				Label:       "同步的禅道产品 ID",
				Type:        "text",
				Placeholder: "1（多个用英文逗号分隔，留空则自动拉取首个可见产品）",
				HelpText:    "限定拉取产品级需求与缺陷的范围，可在点「测试」后查看可用产品/项目列表",
			},
			{
				Key:          "syncScope",
				Label:        "自动同步范围过滤",
				Type:         "select",
				DefaultValue: "active_and_wait_executions",
				Options: []sdk.ConfigFieldOption{
					{Value: "active_and_wait_executions", Label: "进行中与待开始执行（敏捷推荐）"},
					{Value: "active_execution", Label: "仅当前进行中执行"},
					{Value: "all_active", Label: "产品/项目内全部未关闭事项"},
				},
			},
			{
				Key:      "entityMapping",
				Label:    "实体类型与字段映射",
				Type:     "entity_mapping",
				HelpText: "双边 100% 动态发现：先保存并点「测试」拉取禅道产品/项目/执行/需求/任务/缺陷元数据，再按需下拉映射到当前空间实体",
			},
			{
				Key:          "allowAgentResolveBug",
				Label:        "允许 AI 智能体通过 MCP 标记禅道 Bug 为已解决",
				Type:         "boolean",
				Advanced:     true,
				DefaultValue: "false",
				HelpText:     "开启后智能体仅可将 Bug 标记为 resolved（固定解决方案 fixed，待 QA 验证）；永久禁止 AI 直接关闭（close）",
			},
			{
				Key:          "allowAgentFinishTask",
				Label:        "允许 AI 智能体通过 MCP 登记禅道任务完成与工时",
				Type:         "boolean",
				Advanced:     true,
				DefaultValue: "false",
				HelpText:     "开启后智能体可在交付完成后登记任务消耗工时并置为已完成（done），不直接关闭终态",
			},
			{
				Key:         "nodeCommentMapping",
				Label:       "流转节点回写禅道备注映射（每行 nodeId=备注前缀）",
				Type:        "textarea",
				Advanced:    true,
				Placeholder: "developing=已进入研发处理\nverifying=已完成交付待验收",
				HelpText:    "NexusWork 事项流转至对应节点后，可记录流转回写日志（不自动关闭禅道终态）",
			},
			{
				Key:      "webhookSecret",
				Label:    "禅道入站 Webhook 校验密钥",
				Type:     "password",
				Secret:   true,
				Advanced: true,
				HelpText: "可选：校验禅道 Webhook 请求头 X-Webhook-Secret 或 X-Hub-Signature-256",
			},
			{
				Key:      "signingSecret",
				Label:    "NexusWork 宿主双向 HMAC 签名密钥",
				Type:     "password",
				Secret:   true,
				Advanced: true,
				HelpText: "建议生产环境配置，与 NexusWork 宿主通信启用防重放签名校验",
			},
		},
		GuardChecks: []sdk.GuardCheckSpec{
			{
				CapabilityKey: GuardStoryReviewed,
				DisplayName:   "禅道关联需求已评审且无待确认变更",
				Description:   "实时检查关联禅道 Story 均已通过评审（非 draft/changed 变更待确认态），避免研发与 AI 按过期规格开发。",
			},
			{
				CapabilityKey: GuardNoActiveP1Bugs,
				DisplayName:   "禅道无未解决严重级缺陷 (S1/S2)",
				Description:   "实时校验关联禅道缺陷中不存在处于激活态（active）且严重程度为 1 级或 2 级的致命/严重 Bug。",
			},
			{
				CapabilityKey: GuardLinkedBugsResolved,
				DisplayName:   "禅道关联缺陷已解决或关闭（上线前防死锁）",
				Description:   "校验关联禅道 Bug 均已标记为 resolved（已解决待 QA 验证）或 closed，避免上线前强卡 closed 造成死锁。",
			},
			{
				CapabilityKey: GuardAllLinkedClosed,
				DisplayName:   "禅道关联需求/任务/缺陷全部已关闭",
				Description:   "校验所有关联禅道条目均已到达终态（closed），适合挂载在上线完成后的归档收口流转边。",
			},
		},
		Actions: []sdk.ActionSpec{
			{
				ActionKey:   ActionRefreshSync,
				DisplayName: "刷新禅道状态",
				Description: "立即拉取最新禅道需求/任务/缺陷状态、版本与字段并同步回当前实体。",
			},
			{
				ActionKey:   ActionTriggerSyncNow,
				DisplayName: "立即同步禅道事项",
				Description: "无需等待定时巡检周期，立即按当前同步范围与动态映射规则拉取禅道实体并写入工作空间看板。",
			},
			{
				ActionKey:   ActionResolveBug,
				DisplayName: "标记禅道缺陷已解决",
				Description: "将关联的禅道 Bug 标记为已解决（resolved，解决方案 fixed），交由 QA 验收关闭。",
				Params: []sdk.ActionParamSpec{
					{Key: "bugId", Label: "禅道 Bug ID（留空取首个关联缺陷）", Type: "text", Placeholder: "508"},
					{Key: "resolution", Label: "解决方案", Type: "text", DefaultValue: "fixed", Placeholder: "fixed / bydesign / duplicate"},
					{Key: "resolvedBuild", Label: "解决版本（可选）", Type: "text", DefaultValue: "trunk", Placeholder: "trunk"},
					{Key: "comment", Label: "修复说明（可选）", Type: "textarea", Placeholder: "填写根因与修复要点"},
				},
			},
			{
				ActionKey:   ActionFinishTask,
				DisplayName: "登记禅道任务完成",
				Description: "将关联的禅道 Task 登记工时并推进为已完成（done）。",
				Params: []sdk.ActionParamSpec{
					{Key: "taskId", Label: "禅道 Task ID（留空取首个关联任务）", Type: "text", Placeholder: "301"},
					{Key: "consumed", Label: "本次消耗工时（小时）", Type: "text", DefaultValue: "1", Placeholder: "2"},
					{Key: "comment", Label: "完成说明（可选）", Type: "textarea", Placeholder: "填写交付与自测结果"},
				},
			},
			{
				ActionKey:   ActionCreateItem,
				DisplayName: "同步创建到禅道",
				Description: "将当前 NexusWork 实体反向创建为禅道需求（story）、任务（task）或缺陷（bug）并自动建立关联。",
				Params: []sdk.ActionParamSpec{
					{Key: "itemKind", Label: "禅道条目类型", Type: "text", Required: true, DefaultValue: "story", Placeholder: "story / task / bug"},
					{Key: "targetId", Label: "目标产品 ID（story/bug）或执行 ID（task）", Type: "text", Placeholder: "留空自动取首个配置产品或执行"},
				},
			},
			{
				ActionKey:   ActionDryRunSync,
				DisplayName: "试跑同步检测",
				Description: "按当前同步范围与动态映射规则执行只读预演，汇报预计同步的容器、工作项数量与被忽略项（不写入数据）。",
			},
		},
		MCPTools: []sdk.MCPToolSpec{
			{
				Name:        "list_products_and_executions",
				Description: "列出当前禅道可见的产品、项目及执行（迭代）清单（只读），便于定位同步范围与目标 ID。",
				ReadOnly:    true,
				InputSchema: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
			{
				Name:        "list_execution_items",
				Description: "按执行 ID 或产品 ID 列出禅道的需求、任务与缺陷列表（只读）。",
				ReadOnly:    true,
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"executionId": map[string]any{"type": "integer", "description": "禅道执行（迭代）ID"},
						"productId":   map[string]any{"type": "integer", "description": "禅道产品 ID（当未指定 executionId 时生效）"},
						"kind":        map[string]any{"type": "string", "description": "过滤类型：all / story / task / bug（默认 all）"},
					},
				},
			},
			{
				Name:        "get_story",
				Description: "读取单条禅道研发需求详情（只读），包含经脱敏与 HTML→Markdown 清洗的需求描述、验收标准与变更版本。",
				ReadOnly:    true,
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"storyId"},
					"properties": map[string]any{
						"storyId": map[string]any{"type": "integer", "description": "禅道需求 ID，如 1024"},
					},
				},
			},
			{
				Name:        "get_bug",
				Description: "读取单条禅道缺陷详情（只读），包含经脱敏与 HTML→Markdown 清洗的复现步骤、严重程度与解决方案。",
				ReadOnly:    true,
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"bugId"},
					"properties": map[string]any{
						"bugId": map[string]any{"type": "integer", "description": "禅道缺陷 ID，如 508"},
					},
				},
			},
			{
				Name:        "resolve_bug",
				Description: "标记禅道缺陷为已解决（resolved + fixed，待 QA 验收）。需在插件实例开启 allowAgentResolveBug；永久禁止 AI 直接关闭（close）。",
				ReadOnly:    false,
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"bugId"},
					"properties": map[string]any{
						"bugId":         map[string]any{"type": "integer", "description": "禅道缺陷 ID"},
						"resolvedBuild": map[string]any{"type": "string", "description": "解决版本（默认 trunk）"},
						"comment":       map[string]any{"type": "string", "description": "修复根因与验证说明"},
					},
				},
			},
			{
				Name:        "finish_task",
				Description: "登记禅道任务消耗工时并置为已完成（done）。需在插件实例开启 allowAgentFinishTask；永久禁止 AI 直接关闭（close）。",
				ReadOnly:    false,
				InputSchema: map[string]any{
					"type":     "object",
					"required": []string{"taskId"},
					"properties": map[string]any{
						"taskId":   map[string]any{"type": "integer", "description": "禅道任务 ID"},
						"consumed": map[string]any{"type": "number", "description": "本次消耗工时（小时，默认 1）"},
						"comment":  map[string]any{"type": "string", "description": "交付与自测摘要"},
					},
				},
			},
		},
		EntityHooks:       []string{"after_transition"},
		SupportsWebhook:   true,
		SupportsMultiInst: true,
		ScheduledJobs: []sdk.ScheduledJobSpec{
			{
				JobKey:          JobIncrementalSync,
				DisplayName:     "禅道增量镜像同步",
				Description:     "定时增量拉取配置范围内的禅道产品、项目、执行（迭代）、需求、任务与缺陷，幂等更新到 NexusWork 原生实体。",
				IntervalSeconds: 600,
			},
		},
	}
}
