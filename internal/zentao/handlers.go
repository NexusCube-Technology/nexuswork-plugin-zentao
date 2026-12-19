package zentao

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
)

// RegisterHandlers 将全部 7 大切面处理器挂载到 NexusWork SDK Server
func RegisterHandlers(srv *sdk.Server) {
	srv.OnHealth = HandleHealth
	srv.OnResources = HandleResources
	srv.OnPanel = HandlePanel
	srv.OnAction = HandleAction
	srv.OnGuard = HandleGuard
	srv.OnPromptContext = HandlePromptContext
	srv.OnMCPTool = HandleMCPTool
	srv.OnEntityHook = HandleEntityHook
	srv.OnScheduledJob = HandleScheduledJob
	srv.OnWebhook = HandleWebhook
}

// HandleHealth 校验禅道 REST API v1 连通性并并发自省返回双边动态映射元数据（SyncSchema）
func HandleHealth(ctx context.Context, req sdk.HealthRequest) (*sdk.HealthResponse, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.HealthResponse{OK: false, Message: err.Error()}, nil
	}
	user, err := client.VerifyAuth(ctx)
	if err != nil {
		return &sdk.HealthResponse{OK: false, Message: fmt.Sprintf("禅道认证校验失败：%v", err)}, nil
	}
	syncSchema := DiscoverSyncSchema(ctx, client, req.Config)
	msg := fmt.Sprintf("禅道 REST API v1 连通正常（账号：%s，已发现 %d 个项目/产品、%d 类可映射实体）",
		firstNonEmpty(user.Realname, user.Account, client.Account),
		len(syncSchema.Projects),
		len(syncSchema.SourceTypes),
	)
	return &sdk.HealthResponse{
		OK:         true,
		PluginKey:  PluginKey,
		Version:    PluginVersion,
		Message:    msg,
		SyncSchema: syncSchema,
		Meta: map[string]any{
			"account":   user.Account,
			"boardType": syncSchema.BoardType,
		},
	}, nil
}

// parseItemExternalID 解析形如 "story:1024" / "task:301" / "bug:508" 的外部 ID
func parseItemExternalID(externalID string) (string, int, bool) {
	parts := strings.SplitN(strings.TrimSpace(externalID), ":", 2)
	if len(parts) != 2 {
		return "", 0, false
	}
	kind := strings.ToLower(strings.TrimSpace(parts[0]))
	id, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || id <= 0 {
		return "", 0, false
	}
	switch kind {
	case "story", "task", "bug":
		return kind, id, true
	default:
		return "", 0, false
	}
}

func collectEntityLinks(ent sdk.EntityContext, resourceType string) []sdk.ExternalLinkSnapshot {
	seen := map[string]struct{}{}
	out := make([]sdk.ExternalLinkSnapshot, 0)
	for _, list := range [][]sdk.ExternalLinkSnapshot{ent.DirectLinks, ent.InheritedLinks} {
		for _, lk := range list {
			if lk.ResourceType != resourceType {
				continue
			}
			if _, dup := seen[lk.ExternalID]; dup {
				continue
			}
			seen[lk.ExternalID] = struct{}{}
			out = append(out, lk)
		}
	}
	return out
}

// HandleResources 在实体详情抽屉提供实时搜索禅道需求/任务/缺陷或项目的能力（供实例级手动按需绑定）
func HandleResources(ctx context.Context, req sdk.ResourcesRequest) (*sdk.ResourcesResponse, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(req.Query))

	if req.ResourceType == ResourceTypeProject {
		projects, pErr := client.ListProjects(ctx)
		if pErr != nil {
			return nil, pErr
		}
		items := make([]sdk.ResourceSearchItem, 0, len(projects))
		for _, p := range projects {
			if q != "" && !strings.Contains(strings.ToLower(fmt.Sprintf("%d %s %s", int(p.ID), p.Name, p.Code)), q) {
				continue
			}
			items = append(items, sdk.ResourceSearchItem{
				ExternalID: fmt.Sprintf("project:%d", int(p.ID)),
				Title:      fmt.Sprintf("项目 #%d · %s", int(p.ID), p.Name),
				Subtitle:   "ZenTao Project",
				URL:        client.BrowseURL("project", int(p.ID)),
			})
		}
		return &sdk.ResourcesResponse{Items: items}, nil
	}

	// 支持直接按 story:12 / bug:34 / task:56 精确查找
	if kind, id, ok := parseItemExternalID(q); ok {
		item, err := fetchSingleSearchItem(ctx, client, kind, id)
		if err == nil && item != nil {
			return &sdk.ResourcesResponse{Items: []sdk.ResourceSearchItem{*item}}, nil
		}
	}

	// 按配置产品/项目范围汇总检索
	items := make([]sdk.ResourceSearchItem, 0, 20)
	targetProducts := parseIDList(req.Config.Get("productIds"))
	if len(targetProducts) == 0 {
		if list, lErr := client.ListProducts(ctx); lErr == nil && len(list) > 0 {
			targetProducts = []int{int(list[0].ID)}
		}
	}
	for _, pid := range targetProducts {
		if stories, sErr := client.ListProductStories(ctx, pid); sErr == nil {
			for _, s := range stories {
				if q != "" && !strings.Contains(strings.ToLower(fmt.Sprintf("story %d %s", int(s.ID), s.Title)), q) {
					continue
				}
				items = append(items, sdk.ResourceSearchItem{
					ExternalID: fmt.Sprintf("story:%d", int(s.ID)),
					Title:      fmt.Sprintf("Story #%d · %s", int(s.ID), s.Title),
					Subtitle:   fmt.Sprintf("研发需求 · %s · %s", s.Status, s.Stage),
					URL:        client.BrowseURL("story", int(s.ID)),
					Meta:       map[string]any{"kind": "story", "status": s.Status},
				})
				if len(items) >= 20 {
					return &sdk.ResourcesResponse{Items: items}, nil
				}
			}
		}
		if bugs, bErr := client.ListProductBugs(ctx, pid); bErr == nil {
			for _, b := range bugs {
				if q != "" && !strings.Contains(strings.ToLower(fmt.Sprintf("bug %d %s", int(b.ID), b.Title)), q) {
					continue
				}
				items = append(items, sdk.ResourceSearchItem{
					ExternalID: fmt.Sprintf("bug:%d", int(b.ID)),
					Title:      fmt.Sprintf("Bug #%d · %s", int(b.ID), b.Title),
					Subtitle:   fmt.Sprintf("缺陷 · %s · S%d", b.Status, int(b.Severity)),
					URL:        client.BrowseURL("bug", int(b.ID)),
					Meta:       map[string]any{"kind": "bug", "status": b.Status, "severity": int(b.Severity)},
				})
				if len(items) >= 20 {
					return &sdk.ResourcesResponse{Items: items}, nil
				}
			}
		}
	}
	return &sdk.ResourcesResponse{Items: items}, nil
}

func fetchSingleSearchItem(ctx context.Context, client *Client, kind string, id int) (*sdk.ResourceSearchItem, error) {
	switch kind {
	case "story":
		s, err := client.GetStory(ctx, id)
		if err != nil {
			return nil, err
		}
		return &sdk.ResourceSearchItem{
			ExternalID: fmt.Sprintf("story:%d", int(s.ID)),
			Title:      fmt.Sprintf("Story #%d · %s", int(s.ID), s.Title),
			Subtitle:   fmt.Sprintf("研发需求 · %s", s.Status),
			URL:        client.BrowseURL("story", int(s.ID)),
		}, nil
	case "task":
		t, err := client.GetTask(ctx, id)
		if err != nil {
			return nil, err
		}
		return &sdk.ResourceSearchItem{
			ExternalID: fmt.Sprintf("task:%d", int(t.ID)),
			Title:      fmt.Sprintf("Task #%d · %s", int(t.ID), t.Name),
			Subtitle:   fmt.Sprintf("任务 · %s", t.Status),
			URL:        client.BrowseURL("task", int(t.ID)),
		}, nil
	case "bug":
		b, err := client.GetBug(ctx, id)
		if err != nil {
			return nil, err
		}
		return &sdk.ResourceSearchItem{
			ExternalID: fmt.Sprintf("bug:%d", int(b.ID)),
			Title:      fmt.Sprintf("Bug #%d · %s", int(b.ID), b.Title),
			Subtitle:   fmt.Sprintf("缺陷 · %s · S%d", b.Status, int(b.Severity)),
			URL:        client.BrowseURL("bug", int(b.ID)),
		}, nil
	default:
		return nil, fmt.Errorf("不支持的类型：%s", kind)
	}
}

// HandlePanel 构建实体详情抽屉的 L2 声明式富组件卡片（与 Jira 同构，支持按需搜索绑定、需求变更预警与一键解决 Bug）
func HandlePanel(ctx context.Context, req sdk.PanelRequest) (*sdk.PanelCard, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.PanelCard{
			Headline: "禅道协同",
			Warning:  err.Error(),
			Items:    []sdk.PanelItem{},
		}, nil
	}

	itemLinks := collectEntityLinks(req.Entity, ResourceTypeItem)
	projLinks := collectEntityLinks(req.Entity, ResourceTypeProject)

	card := &sdk.PanelCard{
		Headline:                "禅道协同",
		CanBindResource:         true,
		BindResourceType:        ResourceTypeItem,
		BindResourceCardinality: "multiple",
		BindResourceHint:        "搜索并绑定一个或多个禅道需求（story:ID）、任务（task:ID）或缺陷（bug:ID）",
		BoundResources:          itemLinks,
		Items:                   []sdk.PanelItem{},
	}
	if len(itemLinks) > 0 {
		lk := itemLinks[0]
		card.BoundResource = &lk
	} else if len(projLinks) > 0 {
		lk := projLinks[0]
		card.BoundResource = &lk
		card.Subtitle = fmt.Sprintf("已绑定禅道项目 %s", lk.ExternalID)
	}

	if len(itemLinks) == 0 {
		card.Subtitle = firstNonEmpty(card.Subtitle, "尚未绑定禅道事项，可搜索绑定或一键反向创建")
		card.Actions = []sdk.PanelAction{
			{
				ActionKey:   ActionCreateItem,
				Label:       "同步创建到禅道",
				Description: "基于当前实体标题与描述创建禅道需求、任务或缺陷并自动关联",
				Tone:        "primary",
				DefaultParams: map[string]string{
					"itemKind": "story",
				},
			},
			{
				ActionKey:   ActionTriggerSyncNow,
				Label:       "立即同步一次",
				Description: "按当前映射规则立即拉取禅道项目/执行/需求/任务/缺陷同步至看板",
				Tone:        "default",
			},
		}
		return card, nil
	}

	var (
		changedStories []string
		activeP1Bugs   []string
		firstActiveBug int
		firstOpenTask  int
	)

	for _, lk := range itemLinks {
		kind, id, ok := parseItemExternalID(lk.ExternalID)
		if !ok {
			continue
		}
		switch kind {
		case "story":
			s, gErr := client.GetStory(ctx, id)
			if gErr != nil {
				card.Items = append(card.Items, errorPanelItem(lk, gErr))
				continue
			}
			if strings.EqualFold(s.Status, "changed") {
				changedStories = append(changedStories, fmt.Sprintf("Story #%d（v%d %s）", id, int(s.Version), s.Title))
			}
			meta := []string{"研发需求", fmt.Sprintf("v%d", maxInt(int(s.Version), 1))}
			if s.Stage != "" {
				meta = append(meta, "阶段: "+s.Stage)
			}
			if float64(s.Estimate) > 0 {
				meta = append(meta, fmt.Sprintf("预计 %.1fh", float64(s.Estimate)))
			}
			card.Items = append(card.Items, sdk.PanelItem{
				Key:         lk.ExternalID,
				Kind:        "link",
				Title:       fmt.Sprintf("Story #%d · %s", id, s.Title),
				Subtitle:    sdk.TruncateRunes(HTMLToMarkdown(s.Spec, client.BaseURL), 120),
				URL:         client.BrowseURL("story", id),
				StatusBadge: &sdk.PanelBadge{Label: storyStatusLabel(s.Status), Tone: zentaoStatusTone(s.Status)},
				Meta:        meta,
			})
		case "task":
			t, gErr := client.GetTask(ctx, id)
			if gErr != nil {
				card.Items = append(card.Items, errorPanelItem(lk, gErr))
				continue
			}
			if firstOpenTask == 0 && !strings.EqualFold(t.Status, "done") && !strings.EqualFold(t.Status, "closed") {
				firstOpenTask = id
			}
			meta := []string{"任务", fmt.Sprintf("消耗 %.1fh / 预计 %.1fh", float64(t.Consumed), float64(t.Estimate))}
			if disp := t.AssignedTo.Display(); disp != "" {
				meta = append(meta, "指派: "+disp)
			}
			card.Items = append(card.Items, sdk.PanelItem{
				Key:         lk.ExternalID,
				Kind:        "link",
				Title:       fmt.Sprintf("Task #%d · %s", id, t.Name),
				Subtitle:    sdk.TruncateRunes(HTMLToMarkdown(t.Desc, client.BaseURL), 120),
				URL:         client.BrowseURL("task", id),
				StatusBadge: &sdk.PanelBadge{Label: t.Status, Tone: zentaoStatusTone(t.Status)},
				Meta:        meta,
			})
		case "bug":
			b, gErr := client.GetBug(ctx, id)
			if gErr != nil {
				card.Items = append(card.Items, errorPanelItem(lk, gErr))
				continue
			}
			if strings.EqualFold(b.Status, "active") {
				if firstActiveBug == 0 {
					firstActiveBug = id
				}
				if int(b.Severity) > 0 && int(b.Severity) <= 2 {
					activeP1Bugs = append(activeP1Bugs, fmt.Sprintf("Bug #%d（S%d %s）", id, int(b.Severity), b.Title))
				}
			}
			meta := []string{"缺陷", fmt.Sprintf("严重程度 S%d", int(b.Severity))}
			if b.Resolution != "" {
				meta = append(meta, "方案: "+b.Resolution)
			}
			if disp := b.AssignedTo.Display(); disp != "" {
				meta = append(meta, "指派: "+disp)
			}
			card.Items = append(card.Items, sdk.PanelItem{
				Key:         lk.ExternalID,
				Kind:        "link",
				Title:       fmt.Sprintf("Bug #%d · %s", id, b.Title),
				Subtitle:    sdk.TruncateRunes(HTMLToMarkdown(b.Steps, client.BaseURL), 120),
				URL:         client.BrowseURL("bug", id),
				StatusBadge: &sdk.PanelBadge{Label: bugStatusLabel(b.Status), Tone: zentaoStatusTone(b.Status)},
				Meta:        meta,
			})
		}
	}

	card.Blocks = append(card.Blocks, sdk.PanelUIBlock{
		Type: "metrics",
		Metrics: []sdk.PanelMetricItem{
			{Label: "关联禅道项", Value: fmt.Sprintf("%d", len(itemLinks)), Tone: "info"},
			{Label: "需求变更预警", Value: fmt.Sprintf("%d", len(changedStories)), Tone: ternary(len(changedStories) > 0, "warning", "success")},
			{Label: "未解严重 Bug", Value: fmt.Sprintf("%d", len(activeP1Bugs)), Tone: ternary(len(activeP1Bugs) > 0, "danger", "success")},
		},
	})
	if len(changedStories) > 0 {
		card.Blocks = append(card.Blocks, sdk.PanelUIBlock{
			Type:     "callout",
			Title:    "禅道需求已发生变更（待确认）",
			Tone:     "warning",
			Markdown: strings.Join(changedStories, "\n"),
		})
	}
	if len(activeP1Bugs) > 0 {
		card.Blocks = append(card.Blocks, sdk.PanelUIBlock{
			Type:     "callout",
			Title:    "存在未解决的 S1/S2 严重级缺陷",
			Tone:     "danger",
			Markdown: strings.Join(activeP1Bugs, "\n"),
		})
	}

	card.Actions = []sdk.PanelAction{
		{ActionKey: ActionRefreshSync, Label: "刷新禅道状态", Tone: "default"},
	}
	if firstActiveBug > 0 {
		card.Actions = append(card.Actions, sdk.PanelAction{
			ActionKey:   ActionResolveBug,
			Label:       "标记缺陷已解决",
			Description: "标记为 resolved (fixed) 交由 QA 验收关闭",
			Tone:        "primary",
			DefaultParams: map[string]string{
				"bugId":      strconv.Itoa(firstActiveBug),
				"resolution": "fixed",
			},
		})
	}
	if firstOpenTask > 0 {
		card.Actions = append(card.Actions, sdk.PanelAction{
			ActionKey:   ActionFinishTask,
			Label:       "登记任务完成",
			Description: "登记消耗工时并置为已完成（done）",
			Tone:        "default",
			DefaultParams: map[string]string{
				"taskId":   strconv.Itoa(firstOpenTask),
				"consumed": "1",
			},
		})
	}
	return card, nil
}

// HandleAction 处理抽屉快捷动作与同步触发动作
func HandleAction(ctx context.Context, req sdk.ActionRequest) (*sdk.ActionResult, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.ActionResult{OK: false, Message: err.Error()}, nil
	}

	switch req.ActionKey {
	case ActionRefreshSync:
		links := collectEntityLinks(req.Entity, ResourceTypeItem)
		if len(links) == 0 {
			return &sdk.ActionResult{OK: true, Message: "当前实体尚未绑定禅道条目"}, nil
		}
		var summaries []string
		for _, lk := range links {
			kind, id, ok := parseItemExternalID(lk.ExternalID)
			if !ok {
				continue
			}
			switch kind {
			case "story":
				if s, err := client.GetStory(ctx, id); err == nil {
					summaries = append(summaries, fmt.Sprintf("Story #%d=%s(v%d)", id, s.Status, int(s.Version)))
				}
			case "task":
				if t, err := client.GetTask(ctx, id); err == nil {
					summaries = append(summaries, fmt.Sprintf("Task #%d=%s", id, t.Status))
				}
			case "bug":
				if b, err := client.GetBug(ctx, id); err == nil {
					summaries = append(summaries, fmt.Sprintf("Bug #%d=%s(S%d)", id, b.Status, int(b.Severity)))
				}
			}
		}
		return &sdk.ActionResult{
			OK:      true,
			Message: "已刷新禅道状态：" + firstNonEmpty(strings.Join(summaries, "，"), "无变更"),
		}, nil

	case ActionTriggerSyncNow:
		plan, err := BuildIncrementalSyncPlan(ctx, client, req.Config)
		if err != nil {
			return &sdk.ActionResult{OK: false, Message: "立即同步失败：" + err.Error()}, nil
		}
		return &sdk.ActionResult{
			OK:            true,
			Message:       fmt.Sprintf("已触发禅道立即同步：产出 %d 个实体（产品 %d / 项目 %d / 执行 %d / 事项 %d，忽略 %d 条）", len(plan.Upserts), plan.ProductCount, plan.ProjectCount, plan.ExecutionCount, plan.ItemCount, plan.IgnoredCount),
			EntityUpserts: plan.Upserts,
		}, nil

	case ActionDryRunSync:
		plan, err := BuildIncrementalSyncPlan(ctx, client, req.Config)
		if err != nil {
			return &sdk.ActionResult{OK: false, Message: "试跑检测失败：" + err.Error()}, nil
		}
		return &sdk.ActionResult{
			OK:      true,
			Message: fmt.Sprintf("试跑检测完成：预计同步 %d 个实体（产品 %d / 项目 %d / 执行 %d / 事项 %d），忽略 %d 条（只读预演，未写入数据）。", len(plan.Upserts), plan.ProductCount, plan.ProjectCount, plan.ExecutionCount, plan.ItemCount, plan.IgnoredCount),
			Data: map[string]any{
				"total":          len(plan.Upserts),
				"productCount":   plan.ProductCount,
				"projectCount":   plan.ProjectCount,
				"executionCount": plan.ExecutionCount,
				"itemCount":      plan.ItemCount,
				"ignoredCount":   plan.IgnoredCount,
			},
		}, nil

	case ActionResolveBug:
		bugID, _ := strconv.Atoi(strings.TrimSpace(req.Params["bugId"]))
		if bugID <= 0 {
			bugID = firstLinkedIDByKind(req.Entity, "bug")
		}
		if bugID <= 0 {
			return &sdk.ActionResult{OK: false, Message: "未找到目标禅道 Bug ID，请先绑定缺陷或在参数中指定 bugId"}, nil
		}
		b, err := client.ResolveBug(ctx, bugID, req.Params["resolution"], req.Params["resolvedBuild"], req.Params["comment"])
		if err != nil {
			return &sdk.ActionResult{OK: false, Message: err.Error()}, nil
		}
		return &sdk.ActionResult{
			OK:      true,
			Message: fmt.Sprintf("已将禅道 Bug #%d 标记为已解决（status=%s, resolution=%s），待 QA 验收关闭。", bugID, firstNonEmpty(b.Status, "resolved"), firstNonEmpty(b.Resolution, "fixed")),
		}, nil

	case ActionFinishTask:
		taskID, _ := strconv.Atoi(strings.TrimSpace(req.Params["taskId"]))
		if taskID <= 0 {
			taskID = firstLinkedIDByKind(req.Entity, "task")
		}
		if taskID <= 0 {
			return &sdk.ActionResult{OK: false, Message: "未找到目标禅道 Task ID，请先绑定任务或在参数中指定 taskId"}, nil
		}
		consumed, _ := strconv.ParseFloat(strings.TrimSpace(req.Params["consumed"]), 64)
		t, err := client.FinishTask(ctx, taskID, consumed, req.Params["comment"])
		if err != nil {
			return &sdk.ActionResult{OK: false, Message: err.Error()}, nil
		}
		return &sdk.ActionResult{
			OK:      true,
			Message: fmt.Sprintf("已登记禅道 Task #%d 完成（status=%s）。", taskID, firstNonEmpty(t.Status, "done")),
		}, nil

	case ActionCreateItem:
		kind := strings.ToLower(strings.TrimSpace(firstNonEmpty(req.Params["itemKind"], "story")))
		targetID, _ := strconv.Atoi(strings.TrimSpace(req.Params["targetId"]))
		title := firstNonEmpty(req.Entity.Title, req.Entity.EntityCode, "NexusWork 协同事项")
		desc := firstNonEmpty(req.Entity.Description, title)
		pri := 3

		switch kind {
		case "story":
			if targetID <= 0 {
				targetID = firstProductID(ctx, client, req.Config)
			}
			if targetID <= 0 {
				return &sdk.ActionResult{OK: false, Message: "未指定目标产品 ID 且禅道无可用产品"}, nil
			}
			s, err := client.CreateStory(ctx, targetID, title, desc, "", pri)
			if err != nil {
				return &sdk.ActionResult{OK: false, Message: err.Error()}, nil
			}
			browseURL := client.BrowseURL("story", int(s.ID))
			return &sdk.ActionResult{
				OK:          true,
				Message:     fmt.Sprintf("已在禅道产品 #%d 创建研发需求 Story #%d", targetID, int(s.ID)),
				ExternalURL: browseURL,
				UpsertLinks: []sdk.ExternalLinkUpsert{
					{
						ResourceType: ResourceTypeItem,
						ExternalID:   fmt.Sprintf("story:%d", int(s.ID)),
						Title:        fmt.Sprintf("Story #%d · %s", int(s.ID), s.Title),
						URL:          browseURL,
						Status:       firstNonEmpty(s.Status, "active"),
					},
				},
			}, nil
		case "task":
			if targetID <= 0 {
				targetID = firstExecutionID(ctx, client, req.Config)
			}
			if targetID <= 0 {
				return &sdk.ActionResult{OK: false, Message: "未指定目标执行 ID 且禅道无可用执行"}, nil
			}
			t, err := client.CreateTask(ctx, targetID, title, desc, pri, 4)
			if err != nil {
				return &sdk.ActionResult{OK: false, Message: err.Error()}, nil
			}
			browseURL := client.BrowseURL("task", int(t.ID))
			return &sdk.ActionResult{
				OK:          true,
				Message:     fmt.Sprintf("已在禅道执行 #%d 创建任务 Task #%d", targetID, int(t.ID)),
				ExternalURL: browseURL,
				UpsertLinks: []sdk.ExternalLinkUpsert{
					{
						ResourceType: ResourceTypeItem,
						ExternalID:   fmt.Sprintf("task:%d", int(t.ID)),
						Title:        fmt.Sprintf("Task #%d · %s", int(t.ID), t.Name),
						URL:          browseURL,
						Status:       firstNonEmpty(t.Status, "wait"),
					},
				},
			}, nil
		case "bug":
			if targetID <= 0 {
				targetID = firstProductID(ctx, client, req.Config)
			}
			if targetID <= 0 {
				return &sdk.ActionResult{OK: false, Message: "未指定目标产品 ID 且禅道无可用产品"}, nil
			}
			b, err := client.CreateBug(ctx, targetID, 0, title, desc, pri, 2)
			if err != nil {
				return &sdk.ActionResult{OK: false, Message: err.Error()}, nil
			}
			browseURL := client.BrowseURL("bug", int(b.ID))
			return &sdk.ActionResult{
				OK:          true,
				Message:     fmt.Sprintf("已在禅道产品 #%d 创建缺陷 Bug #%d", targetID, int(b.ID)),
				ExternalURL: browseURL,
				UpsertLinks: []sdk.ExternalLinkUpsert{
					{
						ResourceType: ResourceTypeItem,
						ExternalID:   fmt.Sprintf("bug:%d", int(b.ID)),
						Title:        fmt.Sprintf("Bug #%d · %s", int(b.ID), b.Title),
						URL:          browseURL,
						Status:       firstNonEmpty(b.Status, "active"),
					},
				},
			}, nil
		default:
			return &sdk.ActionResult{OK: false, Message: "不支持的 itemKind（请填 story / task / bug）"}, nil
		}

	default:
		return &sdk.ActionResult{OK: false, Message: "未知动作：" + req.ActionKey}, nil
	}
}

// HandleGuard 执行 4 条不死锁工作流流转硬门禁校验
func HandleGuard(ctx context.Context, req sdk.GuardRequest) (*sdk.GuardCheckResult, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.GuardCheckResult{Passed: false, Message: "禅道插件配置异常：" + err.Error()}, nil
	}
	links := collectEntityLinks(req.Entity, ResourceTypeItem)
	if len(links) == 0 {
		return &sdk.GuardCheckResult{Passed: true, Message: "当前实体未绑定禅道条目，默认放行"}, nil
	}

	switch req.CapabilityKey {
	case GuardStoryReviewed:
		var unreviewed []string
		for _, lk := range links {
			kind, id, ok := parseItemExternalID(lk.ExternalID)
			if !ok || kind != "story" {
				continue
			}
			s, gErr := client.GetStory(ctx, id)
			if gErr != nil {
				return &sdk.GuardCheckResult{Passed: false, Message: fmt.Sprintf("读取禅道 Story #%d 失败：%v", id, gErr)}, nil
			}
			st := strings.ToLower(strings.TrimSpace(s.Status))
			if st == "draft" || st == "reviewing" || st == "changed" {
				unreviewed = append(unreviewed, fmt.Sprintf("Story #%d（状态=%s, v%d）", id, st, int(s.Version)))
			}
		}
		if len(unreviewed) > 0 {
			return &sdk.GuardCheckResult{
				Passed:  false,
				Message: "存在未评审或变更待确认的禅道需求：" + strings.Join(unreviewed, "、"),
			}, nil
		}
		return &sdk.GuardCheckResult{Passed: true, Message: "关联禅道需求均已评审且无未确认变更"}, nil

	case GuardNoActiveP1Bugs:
		var blockers []string
		for _, lk := range links {
			kind, id, ok := parseItemExternalID(lk.ExternalID)
			if !ok || kind != "bug" {
				continue
			}
			b, gErr := client.GetBug(ctx, id)
			if gErr != nil {
				return &sdk.GuardCheckResult{Passed: false, Message: fmt.Sprintf("读取禅道 Bug #%d 失败：%v", id, gErr)}, nil
			}
			if strings.EqualFold(b.Status, "active") && int(b.Severity) > 0 && int(b.Severity) <= 2 {
				blockers = append(blockers, fmt.Sprintf("Bug #%d（S%d %s）", id, int(b.Severity), b.Title))
			}
		}
		if len(blockers) > 0 {
			return &sdk.GuardCheckResult{
				Passed:  false,
				Message: "存在未解决的 S1/S2 严重级禅道缺陷：" + strings.Join(blockers, "、"),
			}, nil
		}
		return &sdk.GuardCheckResult{Passed: true, Message: "无未解决的 S1/S2 严重级禅道缺陷"}, nil

	case GuardLinkedBugsResolved:
		var unresolved []string
		for _, lk := range links {
			kind, id, ok := parseItemExternalID(lk.ExternalID)
			if !ok || kind != "bug" {
				continue
			}
			b, gErr := client.GetBug(ctx, id)
			if gErr != nil {
				return &sdk.GuardCheckResult{Passed: false, Message: fmt.Sprintf("读取禅道 Bug #%d 失败：%v", id, gErr)}, nil
			}
			st := strings.ToLower(strings.TrimSpace(b.Status))
			// 上线前允许 resolved（待 QA 验收）与 closed 均放行，彻底避免上线死锁
			if st != "resolved" && st != "closed" {
				unresolved = append(unresolved, fmt.Sprintf("Bug #%d（状态=%s）", id, st))
			}
		}
		if len(unresolved) > 0 {
			return &sdk.GuardCheckResult{
				Passed:  false,
				Message: "尚有未标记解决的禅道缺陷：" + strings.Join(unresolved, "、"),
			}, nil
		}
		return &sdk.GuardCheckResult{Passed: true, Message: "关联禅道缺陷均已解决（resolved）或关闭（closed）"}, nil

	case GuardAllLinkedClosed:
		var unclosed []string
		for _, lk := range links {
			kind, id, ok := parseItemExternalID(lk.ExternalID)
			if !ok {
				continue
			}
			var st string
			switch kind {
			case "story":
				if s, err := client.GetStory(ctx, id); err == nil {
					st = s.Status
				}
			case "task":
				if t, err := client.GetTask(ctx, id); err == nil {
					st = t.Status
				}
			case "bug":
				if b, err := client.GetBug(ctx, id); err == nil {
					st = b.Status
				}
			}
			if !strings.EqualFold(st, "closed") {
				unclosed = append(unclosed, fmt.Sprintf("%s #%d（状态=%s）", kind, id, firstNonEmpty(st, "unknown")))
			}
		}
		if len(unclosed) > 0 {
			return &sdk.GuardCheckResult{
				Passed:  false,
				Message: "尚有未关闭（closed）的禅道条目：" + strings.Join(unclosed, "、"),
			}, nil
		}
		return &sdk.GuardCheckResult{Passed: true, Message: "关联禅道需求/任务/缺陷已全部关闭"}, nil

	default:
		return &sdk.GuardCheckResult{Passed: false, Message: "未知的禅道门禁检查：" + req.CapabilityKey}, nil
	}
}

// HandlePromptContext 为 AI 自动注入经 HTML 清洗与脱敏的禅道实时上下文
func HandlePromptContext(ctx context.Context, req sdk.PromptContextRequest) (*sdk.PromptContextResponse, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.PromptContextResponse{}, nil
	}
	links := collectEntityLinks(req.Entity, ResourceTypeItem)
	if len(links) == 0 {
		return &sdk.PromptContextResponse{}, nil
	}

	var sections []string
	for _, lk := range links {
		kind, id, ok := parseItemExternalID(lk.ExternalID)
		if !ok {
			continue
		}
		switch kind {
		case "story":
			s, err := client.GetStory(ctx, id)
			if err != nil {
				continue
			}
			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("### 禅道研发需求 Story #%d：%s\n", id, s.Title))
			sb.WriteString(fmt.Sprintf("- 状态：%s | 阶段：%s | 版本：v%d\n", s.Status, s.Stage, maxInt(int(s.Version), 1)))
			if strings.EqualFold(s.Status, "changed") {
				sb.WriteString("- **⚠️ 变更警告**：该需求在禅道处于 `changed` 变更待确认态，请务必核对最新规格差异后再编码！\n")
			}
			if spec := HTMLToMarkdown(s.Spec, client.BaseURL); spec != "" {
				sb.WriteString("\n**需求描述**：\n" + sdk.TruncateRunes(spec, 1200) + "\n")
			}
			if verify := HTMLToMarkdown(s.Verify, client.BaseURL); verify != "" {
				sb.WriteString("\n**验收标准**：\n" + sdk.TruncateRunes(verify, 800) + "\n")
			}
			sections = append(sections, sb.String())
		case "task":
			t, err := client.GetTask(ctx, id)
			if err != nil {
				continue
			}
			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("### 禅道任务 Task #%d：%s\n", id, t.Name))
			sb.WriteString(fmt.Sprintf("- 状态：%s | 预计：%.1fh | 已消耗：%.1fh | 剩余：%.1fh\n", t.Status, float64(t.Estimate), float64(t.Consumed), float64(t.Left)))
			if desc := HTMLToMarkdown(t.Desc, client.BaseURL); desc != "" {
				sb.WriteString("\n**任务说明**：\n" + sdk.TruncateRunes(desc, 800) + "\n")
			}
			sections = append(sections, sb.String())
		case "bug":
			b, err := client.GetBug(ctx, id)
			if err != nil {
				continue
			}
			var sb strings.Builder
			sb.WriteString(fmt.Sprintf("### 禅道缺陷 Bug #%d：%s\n", id, b.Title))
			sb.WriteString(fmt.Sprintf("- 状态：%s | 严重程度：S%d | 影响版本：%s\n", b.Status, int(b.Severity), firstNonEmpty(string(b.OpenedBuild), "-")))
			if steps := HTMLToMarkdown(b.Steps, client.BaseURL); steps != "" {
				sb.WriteString("\n**复现步骤**：\n" + sdk.TruncateRunes(steps, 1200) + "\n")
			}
			sections = append(sections, sb.String())
		}
	}

	if len(sections) == 0 {
		return &sdk.PromptContextResponse{}, nil
	}
	return &sdk.PromptContextResponse{
		Snippets: []sdk.PromptContextSnippet{
			{
				Title:    "禅道实时上下文（已清洗脱敏）",
				Content:  strings.Join(sections, "\n---\n"),
				Priority: 50,
			},
		},
	}, nil
}

// HandleMCPTool 执行 6 个分权禅道 MCP 工具（代码级永久禁止 AI 直接 close 关闭终态）
func HandleMCPTool(ctx context.Context, req sdk.MCPToolRequest) (*sdk.MCPToolResult, error) {
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.MCPToolResult{OK: false, IsError: true, Error: err.Error()}, nil
	}
	args := req.Arguments
	if len(args) == 0 {
		args = req.Args
	}

	switch req.ToolName {
	case "list_products_and_executions":
		products, _ := client.ListProducts(ctx)
		projects, _ := client.ListProjects(ctx)
		type projWithExecs struct {
			Project    Project     `json:"project"`
			Executions []Execution `json:"executions"`
		}
		resProjects := make([]projWithExecs, 0, len(projects))
		for _, p := range projects {
			execs, _ := client.ListProjectExecutions(ctx, int(p.ID))
			resProjects = append(resProjects, projWithExecs{Project: p, Executions: execs})
		}
		return jsonMCPResp(map[string]any{
			"products": products,
			"projects": resProjects,
		}), nil

	case "list_execution_items":
		execID := argInt(args, "executionId")
		prodID := argInt(args, "productId")
		kind := strings.ToLower(strings.TrimSpace(argString(args, "kind")))
		if kind == "" {
			kind = "all"
		}
		result := map[string]any{}
		if execID > 0 {
			if kind == "all" || kind == "story" {
				stories, _ := client.ListExecutionStories(ctx, execID)
				result["stories"] = stories
			}
			if kind == "all" || kind == "task" {
				tasks, _ := client.ListExecutionTasks(ctx, execID)
				result["tasks"] = tasks
			}
			if kind == "all" || kind == "bug" {
				bugs, _ := client.ListExecutionBugs(ctx, execID)
				result["bugs"] = bugs
			}
		} else {
			if prodID <= 0 {
				prodID = firstProductID(ctx, client, req.Config)
			}
			if kind == "all" || kind == "story" {
				stories, _ := client.ListProductStories(ctx, prodID)
				result["stories"] = stories
			}
			if kind == "all" || kind == "bug" {
				bugs, _ := client.ListProductBugs(ctx, prodID)
				result["bugs"] = bugs
			}
		}
		return jsonMCPResp(result), nil

	case "get_story":
		id := argInt(args, "storyId")
		if id <= 0 {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: "缺少有效参数 storyId"}, nil
		}
		s, err := client.GetStory(ctx, id)
		if err != nil {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: err.Error()}, nil
		}
		return jsonMCPResp(map[string]any{
			"id":        int(s.ID),
			"title":     s.Title,
			"status":    s.Status,
			"stage":     s.Stage,
			"version":   int(s.Version),
			"priority":  int(s.Pri),
			"estimate":  float64(s.Estimate),
			"specMD":    HTMLToMarkdown(s.Spec, client.BaseURL),
			"verifyMD":  HTMLToMarkdown(s.Verify, client.BaseURL),
			"browseUrl": client.BrowseURL("story", id),
		}), nil

	case "get_bug":
		id := argInt(args, "bugId")
		if id <= 0 {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: "缺少有效参数 bugId"}, nil
		}
		b, err := client.GetBug(ctx, id)
		if err != nil {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: err.Error()}, nil
		}
		return jsonMCPResp(map[string]any{
			"id":          int(b.ID),
			"title":       b.Title,
			"status":      b.Status,
			"severity":    int(b.Severity),
			"priority":    int(b.Pri),
			"resolution":  b.Resolution,
			"openedBuild": string(b.OpenedBuild),
			"stepsMD":     HTMLToMarkdown(b.Steps, client.BaseURL),
			"browseUrl":   client.BrowseURL("bug", id),
		}), nil

	case "resolve_bug":
		if !req.Config.GetBool("allowAgentResolveBug") {
			return &sdk.MCPToolResult{
				OK:      false,
				IsError: true,
				Error:   "拒绝执行：当前插件实例未开启 allowAgentResolveBug（允许 AI 标记禅道 Bug 为已解决）。",
			}, nil
		}
		bugID := argInt(args, "bugId")
		if bugID <= 0 {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: "缺少有效参数 bugId"}, nil
		}
		// 强制硬红线：仅允许置为 resolved + fixed，永久禁止 AI 直接 close
		resolvedBuild := firstNonEmpty(argString(args, "resolvedBuild"), "trunk")
		comment := firstNonEmpty(argString(args, "comment"), "[NexusWork AI] 已提交代码修复，请 QA 验证。")
		b, err := client.ResolveBug(ctx, bugID, "fixed", resolvedBuild, comment)
		if err != nil {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: err.Error()}, nil
		}
		return jsonMCPResp(map[string]any{
			"bugId":      bugID,
			"status":     firstNonEmpty(b.Status, "resolved"),
			"resolution": firstNonEmpty(b.Resolution, "fixed"),
			"message":    "已标记为已解决（resolved + fixed），等待 QA 验收关闭（AI 禁止直接关闭终态）。",
		}), nil

	case "finish_task":
		if !req.Config.GetBool("allowAgentFinishTask") {
			return &sdk.MCPToolResult{
				OK:      false,
				IsError: true,
				Error:   "拒绝执行：当前插件实例未开启 allowAgentFinishTask（允许 AI 登记禅道任务完成）。",
			}, nil
		}
		taskID := argInt(args, "taskId")
		if taskID <= 0 {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: "缺少有效参数 taskId"}, nil
		}
		consumed := argFloat(args, "consumed")
		comment := firstNonEmpty(argString(args, "comment"), "[NexusWork AI] 已完成交付并通过验证。")
		t, err := client.FinishTask(ctx, taskID, consumed, comment)
		if err != nil {
			return &sdk.MCPToolResult{OK: false, IsError: true, Error: err.Error()}, nil
		}
		return jsonMCPResp(map[string]any{
			"taskId":  taskID,
			"status":  firstNonEmpty(t.Status, "done"),
			"message": "已登记任务完成（done），不直接关闭终态。",
		}), nil

	default:
		return &sdk.MCPToolResult{
			OK:      false,
			IsError: true,
			Error:   fmt.Sprintf("未知或禁止的禅道 MCP 工具：%s（永久禁止 AI 直接 close 关闭需求或缺陷）", req.ToolName),
		}, nil
	}
}

// HandleEntityHook 在 NexusWork 节点流转后记录可选同步回写属性（绝不越权关单）
func HandleEntityHook(ctx context.Context, req sdk.EntityHookRequest) (*sdk.EntityHookResult, error) {
	if req.Hook != "after_transition" {
		return &sdk.EntityHookResult{}, nil
	}
	mapping := parseKeyValueLines(req.Config.Get("nodeCommentMapping"))
	if _, ok := mapping[strings.TrimSpace(req.Input.ToNodeID)]; !ok {
		return &sdk.EntityHookResult{}, nil
	}
	return &sdk.EntityHookResult{}, nil
}

// HandleScheduledJob 定时增量镜像禅道产品/项目/执行/需求/任务/缺陷
func HandleScheduledJob(ctx context.Context, req sdk.ScheduledJobRequest) (*sdk.ScheduledJobResult, error) {
	if !req.Config.GetBool("autoSyncEnabled") {
		return &sdk.ScheduledJobResult{
			OK:      true,
			Summary: "未开启自动同步（仅手动按需关联模式），跳过本次定时同步",
		}, nil
	}
	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.ScheduledJobResult{OK: false, Error: err.Error()}, nil
	}
	plan, err := BuildIncrementalSyncPlan(ctx, client, req.Config)
	if err != nil {
		return &sdk.ScheduledJobResult{OK: false, Error: err.Error()}, nil
	}
	return &sdk.ScheduledJobResult{
		OK: true,
		Summary: fmt.Sprintf("禅道增量同步完成：产出 %d 个实体（产品 %d / 项目 %d / 执行 %d / 事项 %d，忽略 %d 条）",
			len(plan.Upserts), plan.ProductCount, plan.ProjectCount, plan.ExecutionCount, plan.ItemCount, plan.IgnoredCount),
		EntityUpserts: plan.Upserts,
	}, nil
}

// HandleWebhook 接收禅道入站 Webhook 事件并实时触发增量 entityUpserts
func HandleWebhook(ctx context.Context, req sdk.WebhookRequest) (*sdk.WebhookResult, error) {
	if secret := strings.TrimSpace(req.Config.Get("webhookSecret")); secret != "" {
		if !verifyWebhookSecret(req.Headers, req.Body, secret) {
			return &sdk.WebhookResult{
				Accepted:  false,
				EventType: "unauthorized",
				Summary:   "禅道 Webhook 密钥校验失败",
			}, nil
		}
	}

	var payload struct {
		ObjectType string  `json:"objectType"` // story | task | bug
		ObjectID   FlexInt `json:"objectID"`
		Action     string  `json:"action"`
		Comment    string  `json:"comment"`
	}
	_ = json.Unmarshal([]byte(req.Body), &payload)

	// 防回环：忽略由 NexusWork 自身回写触发的事件
	if strings.Contains(payload.Comment, nwSyncCommentMarker) {
		return &sdk.WebhookResult{
			Accepted:  true,
			EventType: "ignored_self_echo",
			Summary:   "检测到防回环标记，忽略自身回写事件",
		}, nil
	}

	eventName := firstNonEmpty(strings.TrimSpace(payload.ObjectType)+"."+strings.TrimSpace(payload.Action), "zentao.webhook")
	if !req.Config.GetBool("autoSyncEnabled") {
		return &sdk.WebhookResult{
			Accepted:  true,
			EventType: eventName,
			Summary:   "已接收禅道 Webhook（当前未开启自动同步入库）",
		}, nil
	}

	client, err := NewClientFromConfig(req.Config)
	if err != nil {
		return &sdk.WebhookResult{Accepted: false, EventType: eventName, Summary: err.Error()}, nil
	}

	mapping := sdk.ParseEntityMappingConfig(req.Config.Get("entityMapping"))
	rebuild := mapping.ShouldRebuildHierarchy()
	oid := int(payload.ObjectID)
	objType := strings.ToLower(strings.TrimSpace(payload.ObjectType))

	var upserts []sdk.EntityUpsertSpec
	switch objType {
	case "story":
		if target := extractEntityTypeKey(mapping.TypeMap[SourceTypeStory]); target != "" && oid > 0 {
			if s, gErr := client.GetStory(ctx, oid); gErr == nil {
				upserts = append(upserts, buildStoryUpsert(client, *s, target, mapping, rebuild,
					extractEntityTypeKey(mapping.TypeMap[SourceTypeProduct]),
					extractEntityTypeKey(mapping.TypeMap[SourceTypeProject]),
					extractEntityTypeKey(mapping.TypeMap[SourceTypeExecution]),
					mapping.TypeMap[SourceTypeExecution],
					map[int]string{},
				))
			}
		}
	case "task":
		if target := extractEntityTypeKey(mapping.TypeMap[SourceTypeTask]); target != "" && oid > 0 {
			if t, gErr := client.GetTask(ctx, oid); gErr == nil {
				upserts = append(upserts, buildTaskUpsert(client, *t, target, mapping, rebuild,
					extractEntityTypeKey(mapping.TypeMap[SourceTypeProject]),
					extractEntityTypeKey(mapping.TypeMap[SourceTypeExecution]),
					mapping.TypeMap[SourceTypeExecution],
					extractEntityTypeKey(mapping.TypeMap[SourceTypeStory]),
					map[int]string{}, map[int]int{},
				))
			}
		}
	case "bug":
		if target := extractEntityTypeKey(mapping.TypeMap[SourceTypeBug]); target != "" && oid > 0 {
			if b, gErr := client.GetBug(ctx, oid); gErr == nil {
				upserts = append(upserts, buildBugUpsert(client, *b, target, mapping, rebuild,
					extractEntityTypeKey(mapping.TypeMap[SourceTypeProduct]),
					extractEntityTypeKey(mapping.TypeMap[SourceTypeProject]),
					extractEntityTypeKey(mapping.TypeMap[SourceTypeExecution]),
					mapping.TypeMap[SourceTypeExecution],
					extractEntityTypeKey(mapping.TypeMap[SourceTypeStory]),
					map[int]string{}, map[int]int{},
				))
			}
		}
	}

	if len(upserts) == 0 && oid == 0 {
		if plan, pErr := BuildIncrementalSyncPlan(ctx, client, req.Config); pErr == nil {
			upserts = plan.Upserts
		}
	}

	return &sdk.WebhookResult{
		Accepted:      true,
		EventType:     eventName,
		Summary:       fmt.Sprintf("已处理禅道 Webhook（%s），产出 %d 条实体更新", eventName, len(upserts)),
		EntityUpserts: upserts,
	}, nil
}

// ==================== 辅助函数 ====================

func verifyWebhookSecret(headers map[string]string, body, secret string) bool {
	var tokenHeader, sigHeader string
	for k, v := range headers {
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "x-webhook-secret", "x-zentao-token":
			tokenHeader = strings.TrimSpace(v)
		case "x-hub-signature-256":
			sigHeader = strings.TrimSpace(v)
		}
	}
	if tokenHeader != "" && hmac.Equal([]byte(tokenHeader), []byte(secret)) {
		return true
	}
	if sigHeader != "" {
		sigHex := strings.TrimPrefix(strings.ToLower(sigHeader), "sha256=")
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(body))
		expected := hex.EncodeToString(mac.Sum(nil))
		if hmac.Equal([]byte(sigHex), []byte(expected)) {
			return true
		}
	}
	return false
}

func errorPanelItem(lk sdk.ExternalLinkSnapshot, err error) sdk.PanelItem {
	return sdk.PanelItem{
		Key:      lk.ExternalID,
		Kind:     "link",
		Title:    firstNonEmpty(lk.Title, lk.ExternalID),
		Subtitle: "实时拉取失败：" + err.Error(),
		URL:      lk.URL,
		StatusBadge: &sdk.PanelBadge{
			Label: "同步异常",
			Tone:  "warning",
		},
	}
}

func zentaoStatusTone(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "closed", "done", "resolved":
		return "success"
	case "changed", "draft", "reviewing", "pause":
		return "warning"
	case "active", "doing":
		return "info"
	default:
		return "default"
	}
}

func storyStatusLabel(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "draft":
		return "草稿待评审"
	case "reviewing":
		return "评审中"
	case "active":
		return "已激活"
	case "changed":
		return "已变更待确认"
	case "closed":
		return "已关闭"
	default:
		return s
	}
}

func bugStatusLabel(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "active":
		return "激活未解决"
	case "resolved":
		return "已解决待验证"
	case "closed":
		return "已关闭"
	default:
		return s
	}
}

func firstLinkedIDByKind(ent sdk.EntityContext, targetKind string) int {
	for _, lk := range collectEntityLinks(ent, ResourceTypeItem) {
		kind, id, ok := parseItemExternalID(lk.ExternalID)
		if ok && kind == targetKind {
			return id
		}
	}
	return 0
}

func firstProductID(ctx context.Context, client *Client, cfg sdk.ConfigMap) int {
	if ids := parseIDList(cfg.Get("productIds")); len(ids) > 0 {
		return ids[0]
	}
	if list, err := client.ListProducts(ctx); err == nil && len(list) > 0 {
		return int(list[0].ID)
	}
	return 0
}

func firstExecutionID(ctx context.Context, client *Client, cfg sdk.ConfigMap) int {
	pids := parseIDList(cfg.Get("projectIds"))
	if len(pids) == 0 {
		if list, err := client.ListProjects(ctx); err == nil && len(list) > 0 {
			pids = []int{int(list[0].ID)}
		}
	}
	for _, pid := range pids {
		if execs, err := client.ListProjectExecutions(ctx, pid); err == nil && len(execs) > 0 {
			return int(execs[0].ID)
		}
	}
	return 0
}

func parseKeyValueLines(raw string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 {
			k := strings.TrimSpace(parts[0])
			v := strings.TrimSpace(parts[1])
			if k != "" && v != "" {
				out[k] = v
			}
		}
	}
	return out
}

func jsonMCPResp(v map[string]any) *sdk.MCPToolResult {
	b, _ := json.MarshalIndent(v, "", "  ")
	return &sdk.MCPToolResult{OK: true, Text: string(b), Data: v}
}

func argInt(args map[string]any, key string) int {
	v, ok := args[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		i, _ := strconv.Atoi(strings.TrimSpace(n))
		return i
	default:
		return 0
	}
}

func argFloat(args map[string]any, key string) float64 {
	v, ok := args[key]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f
	default:
		return 0
	}
}

func argString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func ternary(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
