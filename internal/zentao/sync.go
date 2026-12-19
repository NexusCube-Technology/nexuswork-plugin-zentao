package zentao

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
)

const (
	SourceTypeProduct   = "$product"
	SourceTypeProject   = "$project"
	SourceTypeExecution = "$execution"
	SourceTypeStory     = "$story"
	SourceTypeTask      = "$task"
	SourceTypeBug       = "$bug"
)

// parseIDList 解析逗号/空格分隔的整数 ID 列表
func parseIDList(raw string) []int {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == ';' || r == '\n'
	})
	seen := map[int]struct{}{}
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n <= 0 {
			continue
		}
		if _, ok := seen[n]; !ok {
			seen[n] = struct{}{}
			out = append(out, n)
		}
	}
	return out
}

func extractEntityTypeKey(val string) string {
	val = strings.TrimSpace(val)
	if strings.HasPrefix(val, "entity:") {
		return strings.TrimSpace(strings.TrimPrefix(val, "entity:"))
	}
	return ""
}

// DiscoverSyncSchema 并发动态拉取禅道站点的产品、项目、执行（迭代）与可映射类型、优先级、字段和状态
func DiscoverSyncSchema(ctx context.Context, client *Client, cfg sdk.ConfigMap) *sdk.ExternalSyncSchema {
	schema := &sdk.ExternalSyncSchema{
		BoardType:   "scrum",
		RefreshedAt: time.Now().UTC().Format(time.RFC3339),
	}

	var (
		products []Product
		projects []Project
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if list, err := client.ListProducts(ctx); err == nil {
			products = list
		}
	}()
	go func() {
		defer wg.Done()
		if list, err := client.ListProjects(ctx); err == nil {
			projects = list
		}
	}()
	wg.Wait()

	for _, p := range projects {
		schema.Projects = append(schema.Projects, sdk.ConfigFieldOption{
			Value: strconv.Itoa(int(p.ID)),
			Label: fmt.Sprintf("项目 #%d · %s", int(p.ID), p.Name),
		})
	}
	for _, pr := range products {
		schema.Projects = append(schema.Projects, sdk.ConfigFieldOption{
			Value: "product:" + strconv.Itoa(int(pr.ID)),
			Label: fmt.Sprintf("产品 #%d · %s", int(pr.ID), pr.Name),
		})
	}

	// 检测选定项目是否存在执行（迭代）
	targetProjects := parseIDList(cfg.Get("projectIds"))
	if len(targetProjects) == 0 && len(projects) > 0 {
		targetProjects = []int{int(projects[0].ID)}
	}
	hasExecutions := false
	if len(targetProjects) > 0 {
		var (
			execMu sync.Mutex
			execWG sync.WaitGroup
		)
		for _, pid := range targetProjects {
			projectID := pid
			execWG.Add(1)
			go func() {
				defer execWG.Done()
				if list, err := client.ListProjectExecutions(ctx, projectID); err == nil && len(list) > 0 {
					execMu.Lock()
					hasExecutions = true
					execMu.Unlock()
				}
			}()
		}
		execWG.Wait()
	}
	if !hasExecutions && len(projects) == 0 {
		schema.BoardType = "generic"
	}

	// 100% 纯类型维度源列表（绝不混入具体实例）
	schema.SourceTypes = []sdk.ExternalSyncSourceType{
		{
			ID:       SourceTypeProduct,
			Name:     "Product",
			SubLabel: "产品",
			Kind:     "product",
		},
		{
			ID:       SourceTypeProject,
			Name:     "Project",
			SubLabel: "项目",
			Kind:     "project",
		},
		{
			ID:       SourceTypeExecution,
			Name:     "Execution",
			SubLabel: "执行 / 迭代",
			Kind:     "sprint",
			AllowFieldModes: []sdk.ConfigFieldOption{
				{Value: "field:sprintLabel", Label: "仅写入迭代标签（sprintLabel）"},
			},
		},
		{
			ID:       SourceTypeStory,
			Name:     "Story",
			SubLabel: "研发需求",
			Kind:     "issue",
		},
		{
			ID:       SourceTypeTask,
			Name:     "Task",
			SubLabel: "任务",
			Kind:     "issue",
		},
		{
			ID:       SourceTypeBug,
			Name:     "Bug",
			SubLabel: "缺陷",
			Kind:     "issue",
		},
	}

	schema.Priorities = []string{"1", "2", "3", "4"}
	schema.Fields = []sdk.ExternalSyncField{
		{ID: "estimate", Label: "预计工时 (estimate)"},
		{ID: "stage", Label: "需求阶段 (stage)"},
		{ID: "severity", Label: "严重程度 (severity)"},
		{ID: "resolution", Label: "解决方案 (resolution)"},
		{ID: "openedBuild", Label: "影响版本 (openedBuild)"},
		{ID: "assignedTo", Label: "指派给 (assignedTo)"},
		{ID: "module", Label: "所属模块 (module)"},
	}
	schema.Statuses = []string{"draft", "wait", "active", "doing", "changed", "resolved", "done", "closed"}

	return schema
}

// SyncPlanResult 增量同步构造结果（复用于 ScheduledJob、Webhook、立即同步与试跑检测）
type SyncPlanResult struct {
	Upserts        []sdk.EntityUpsertSpec
	ProductCount   int
	ProjectCount   int
	ExecutionCount int
	ItemCount      int
	IgnoredCount   int
}

// BuildIncrementalSyncPlan 拉取配置范围内的禅道产品/项目/执行/需求/任务/缺陷，生成拓扑有序的 entityUpserts
func BuildIncrementalSyncPlan(ctx context.Context, client *Client, cfg sdk.ConfigMap) (*SyncPlanResult, error) {
	mapping := sdk.ParseEntityMappingConfig(cfg.Get("entityMapping"))
	plan := &SyncPlanResult{}
	if len(mapping.TypeMap) == 0 {
		return plan, nil
	}

	var (
		allProducts []Product
		allProjects []Project
		wg          sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		allProducts, _ = client.ListProducts(ctx)
	}()
	go func() {
		defer wg.Done()
		allProjects, _ = client.ListProjects(ctx)
	}()
	wg.Wait()

	productMap := map[int]Product{}
	for _, p := range allProducts {
		productMap[int(p.ID)] = p
	}
	projectMap := map[int]Project{}
	for _, p := range allProjects {
		projectMap[int(p.ID)] = p
	}

	targetProducts := parseIDList(cfg.Get("productIds"))
	if len(targetProducts) == 0 && len(allProducts) > 0 {
		targetProducts = []int{int(allProducts[0].ID)}
	}
	targetProjects := parseIDList(cfg.Get("projectIds"))
	if len(targetProjects) == 0 && len(allProjects) > 0 {
		targetProjects = []int{int(allProjects[0].ID)}
	}

	rebuildHierarchy := mapping.ShouldRebuildHierarchy()
	productTarget := extractEntityTypeKey(mapping.TypeMap[SourceTypeProduct])
	projectTarget := extractEntityTypeKey(mapping.TypeMap[SourceTypeProject])
	execTarget := extractEntityTypeKey(mapping.TypeMap[SourceTypeExecution])
	execVal := mapping.TypeMap[SourceTypeExecution]
	storyTarget := extractEntityTypeKey(mapping.TypeMap[SourceTypeStory])
	taskTarget := extractEntityTypeKey(mapping.TypeMap[SourceTypeTask])
	bugTarget := extractEntityTypeKey(mapping.TypeMap[SourceTypeBug])

	// 1. Product 容器（拓扑最前）
	if productTarget != "" {
		for _, pid := range targetProducts {
			p, ok := productMap[pid]
			if !ok {
				continue
			}
			spec := sdk.EntityUpsertSpec{
				ExternalID:     fmt.Sprintf("product:%d", pid),
				ResourceType:   ResourceTypeProduct,
				ExternalURL:    client.BrowseURL("product", pid),
				EntityTypeKey:  productTarget,
				Title:          p.Name,
				Description:    HTMLToMarkdown(p.Desc, client.BaseURL),
				ExternalStatus: firstNonEmpty(p.Status, "normal"),
				Meta:           map[string]any{"zentaoProductId": pid, "code": p.Code},
			}
			spec.SyncHash = sdk.ComputeSyncHash(map[string]any{"id": pid, "name": p.Name, "status": p.Status})
			plan.Upserts = append(plan.Upserts, spec)
			plan.ProductCount++
		}
	}

	// 2. Project 容器
	if projectTarget != "" {
		for _, pid := range targetProjects {
			p, ok := projectMap[pid]
			if !ok {
				continue
			}
			attrs := map[string]string{}
			if p.Begin != "" || p.End != "" {
				attrs["起止周期"] = strings.TrimSpace(p.Begin + " ~ " + p.End)
			}
			spec := sdk.EntityUpsertSpec{
				ExternalID:     fmt.Sprintf("project:%d", pid),
				ResourceType:   ResourceTypeProject,
				ExternalURL:    client.BrowseURL("project", pid),
				EntityTypeKey:  projectTarget,
				Title:          p.Name,
				Description:    HTMLToMarkdown(p.Desc, client.BaseURL),
				ExternalStatus: firstNonEmpty(p.Status, "doing"),
				Attributes:     attrs,
				Meta:           map[string]any{"zentaoProjectId": pid, "model": p.Model},
			}
			spec.SyncHash = sdk.ComputeSyncHash(map[string]any{"id": pid, "name": p.Name, "status": p.Status, "begin": p.Begin, "end": p.End})
			plan.Upserts = append(plan.Upserts, spec)
			plan.ProjectCount++
		}
	}

	// 3. Execution（执行 / 迭代）容器
	scope := firstNonEmpty(cfg.Get("syncScope"), "active_and_wait_executions")
	var selectedExecs []Execution
	execNameByID := map[int]string{}
	execProjByID := map[int]int{}
	for _, pid := range targetProjects {
		execs, err := client.ListProjectExecutions(ctx, pid)
		if err != nil {
			continue
		}
		for _, ex := range execs {
			st := strings.ToLower(strings.TrimSpace(ex.Status))
			if scope == "active_execution" && st != "doing" {
				continue
			}
			if scope == "active_and_wait_executions" && st != "doing" && st != "wait" {
				continue
			}
			if scope == "all_active" && st == "closed" {
				continue
			}
			selectedExecs = append(selectedExecs, ex)
			execNameByID[int(ex.ID)] = ex.Name
			execProjByID[int(ex.ID)] = int(ex.Project)
		}
	}

	if execTarget != "" {
		for _, ex := range selectedExecs {
			eid := int(ex.ID)
			attrs := map[string]string{}
			if ex.Begin != "" || ex.End != "" {
				attrs["起止周期"] = strings.TrimSpace(ex.Begin + " ~ " + ex.End)
			}
			var parents []sdk.EntitySyncParentLink
			if rebuildHierarchy && projectTarget != "" && int(ex.Project) > 0 {
				parents = append(parents, sdk.EntitySyncParentLink{
					ResourceType: ResourceTypeProject,
					ExternalID:   fmt.Sprintf("project:%d", int(ex.Project)),
					RelationType: "CONTAINS",
				})
			}
			spec := sdk.EntityUpsertSpec{
				ExternalID:     fmt.Sprintf("execution:%d", eid),
				ResourceType:   ResourceTypeExecution,
				ExternalURL:    client.BrowseURL("execution", eid),
				EntityTypeKey:  execTarget,
				Title:          ex.Name,
				Description:    HTMLToMarkdown(ex.Desc, client.BaseURL),
				ExternalStatus: firstNonEmpty(ex.Status, "doing"),
				Attributes:     attrs,
				ParentLinks:    parents,
				Meta:           map[string]any{"zentaoExecutionId": eid, "projectId": int(ex.Project)},
			}
			spec.SyncHash = sdk.ComputeSyncHash(map[string]any{"id": eid, "name": ex.Name, "status": ex.Status, "begin": ex.Begin, "end": ex.End})
			plan.Upserts = append(plan.Upserts, spec)
			plan.ExecutionCount++
		}
	}

	// 4. 拉取工作项（Story / Task / Bug）
	storyMap := map[int]Story{}
	taskMap := map[int]Task{}
	bugMap := map[int]Bug{}

	if len(selectedExecs) > 0 && scope != "all_active" {
		for _, ex := range selectedExecs {
			eid := int(ex.ID)
			pid := int(ex.Project)
			if stories, err := client.ListExecutionStories(ctx, eid); err == nil {
				for _, s := range stories {
					if strings.EqualFold(s.Status, "closed") {
						continue
					}
					s.ExecutionID = eid
					s.ProjectID = pid
					storyMap[int(s.ID)] = s
				}
			}
			if tasks, err := client.ListExecutionTasks(ctx, eid); err == nil {
				for _, t := range tasks {
					if strings.EqualFold(t.Status, "closed") || strings.EqualFold(t.Status, "cancel") {
						continue
					}
					if int(t.Project) == 0 {
						t.Project = FlexInt(pid)
					}
					taskMap[int(t.ID)] = t
				}
			}
			if bugs, err := client.ListExecutionBugs(ctx, eid); err == nil {
				for _, b := range bugs {
					if strings.EqualFold(b.Status, "closed") {
						continue
					}
					if int(b.Project) == 0 {
						b.Project = FlexInt(pid)
					}
					bugMap[int(b.ID)] = b
				}
			}
		}
	}

	// 若未找到执行或显式选择 all_active，也从产品侧兜底拉取未关闭需求与缺陷
	if scope == "all_active" || len(selectedExecs) == 0 {
		for _, prodID := range targetProducts {
			if stories, err := client.ListProductStories(ctx, prodID); err == nil {
				for _, s := range stories {
					if strings.EqualFold(s.Status, "closed") {
						continue
					}
					if _, exists := storyMap[int(s.ID)]; !exists {
						storyMap[int(s.ID)] = s
					}
				}
			}
			if bugs, err := client.ListProductBugs(ctx, prodID); err == nil {
				for _, b := range bugs {
					if strings.EqualFold(b.Status, "closed") {
						continue
					}
					if _, exists := bugMap[int(b.ID)]; !exists {
						bugMap[int(b.ID)] = b
					}
				}
			}
		}
		for _, ex := range selectedExecs {
			eid := int(ex.ID)
			if tasks, err := client.ListExecutionTasks(ctx, eid); err == nil {
				for _, t := range tasks {
					if strings.EqualFold(t.Status, "closed") || strings.EqualFold(t.Status, "cancel") {
						continue
					}
					if _, exists := taskMap[int(t.ID)]; !exists {
						taskMap[int(t.ID)] = t
					}
				}
			}
		}
	}

	// 5. 生成 Story / Task / Bug 的 EntityUpsertSpec（Story 先于 Task/Bug，保证父边可批内解析）
	for _, s := range storyMap {
		if storyTarget == "" {
			plan.IgnoredCount++
			continue
		}
		spec := buildStoryUpsert(client, s, storyTarget, mapping, rebuildHierarchy, productTarget, projectTarget, execTarget, execVal, execNameByID)
		plan.Upserts = append(plan.Upserts, spec)
		plan.ItemCount++
	}
	for _, t := range taskMap {
		if taskTarget == "" {
			plan.IgnoredCount++
			continue
		}
		spec := buildTaskUpsert(client, t, taskTarget, mapping, rebuildHierarchy, projectTarget, execTarget, execVal, storyTarget, execNameByID, execProjByID)
		plan.Upserts = append(plan.Upserts, spec)
		plan.ItemCount++
	}
	for _, b := range bugMap {
		if bugTarget == "" {
			plan.IgnoredCount++
			continue
		}
		spec := buildBugUpsert(client, b, bugTarget, mapping, rebuildHierarchy, productTarget, projectTarget, execTarget, execVal, storyTarget, execNameByID, execProjByID)
		plan.Upserts = append(plan.Upserts, spec)
		plan.ItemCount++
	}

	// 单次安全上限 50 条（与宿主幂等引擎对齐）
	if len(plan.Upserts) > 50 {
		plan.Upserts = plan.Upserts[:50]
	}
	return plan, nil
}

func mapZenTaoPriority(pri int, mapping sdk.EntityMappingConfig) string {
	key := strconv.Itoa(pri)
	if v, ok := mapping.PriorityMap[key]; ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	switch pri {
	case 1:
		return "P0"
	case 2:
		return "P1"
	case 3:
		return "P2"
	case 4:
		return "P3"
	default:
		return "P2"
	}
}

func applyFieldMappings(rawFields map[string]string, mapping sdk.EntityMappingConfig) map[string]string {
	attrs := map[string]string{}
	for srcFieldID, targetAttr := range mapping.FieldMappings {
		target := strings.TrimSpace(targetAttr)
		if target == "" {
			continue
		}
		if v := strings.TrimSpace(rawFields[srcFieldID]); v != "" {
			attrs[target] = v
		}
	}
	return attrs
}

func buildStoryUpsert(
	client *Client,
	s Story,
	targetType string,
	mapping sdk.EntityMappingConfig,
	rebuildHierarchy bool,
	productTarget, projectTarget, execTarget, execVal string,
	execNameByID map[int]string,
) sdk.EntityUpsertSpec {
	sid := int(s.ID)
	specMD := HTMLToMarkdown(s.Spec, client.BaseURL)
	verifyMD := HTMLToMarkdown(s.Verify, client.BaseURL)
	desc := specMD
	if verifyMD != "" {
		if desc != "" {
			desc += "\n\n### 验收标准\n" + verifyMD
		} else {
			desc = verifyMD
		}
	}

	rawFields := map[string]string{
		"stage":      s.Stage,
		"assignedTo": s.AssignedTo.Display(),
		"module":     firstNonEmpty(s.ModuleTitle, string(s.Module)),
	}
	if float64(s.Estimate) > 0 {
		rawFields["estimate"] = fmt.Sprintf("%.1fh", float64(s.Estimate))
	}
	attrs := applyFieldMappings(rawFields, mapping)

	var sprintLabel string
	if s.ExecutionID > 0 && execVal != "" {
		sprintLabel = execNameByID[s.ExecutionID]
	}

	var parents []sdk.EntitySyncParentLink
	if rebuildHierarchy {
		if productTarget != "" && int(s.Product) > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType: ResourceTypeProduct,
				ExternalID:   fmt.Sprintf("product:%d", int(s.Product)),
				RelationType: "CONTAINS",
			})
		} else if projectTarget != "" && s.ProjectID > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType: ResourceTypeProject,
				ExternalID:   fmt.Sprintf("project:%d", s.ProjectID),
				RelationType: "CONTAINS",
			})
		}
		if execTarget != "" && s.ExecutionID > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType:            ResourceTypeExecution,
				ExternalID:              fmt.Sprintf("execution:%d", s.ExecutionID),
				RelationType:            "CONTAINS",
				ReplaceSameResourceType: true,
			})
		}
	}

	spec := sdk.EntityUpsertSpec{
		ExternalID:     fmt.Sprintf("story:%d", sid),
		ResourceType:   ResourceTypeItem,
		ExternalURL:    client.BrowseURL("story", sid),
		EntityTypeKey:  targetType,
		Title:          s.Title,
		Description:    desc,
		Priority:       mapZenTaoPriority(int(s.Pri), mapping),
		SprintLabel:    sprintLabel,
		ExternalStatus: firstNonEmpty(s.Status, "active"),
		Attributes:     attrs,
		ParentLinks:    parents,
		Meta: map[string]any{
			"zentaoKind": "story",
			"zentaoId":   sid,
			"version":    int(s.Version),
			"stage":      s.Stage,
		},
	}
	spec.SyncHash = sdk.ComputeSyncHash(map[string]any{
		"kind": "story", "id": sid, "title": s.Title, "desc": desc, "status": s.Status,
		"stage": s.Stage, "version": int(s.Version), "pri": int(s.Pri), "exec": s.ExecutionID, "attrs": attrs,
	})
	return spec
}

func buildTaskUpsert(
	client *Client,
	t Task,
	targetType string,
	mapping sdk.EntityMappingConfig,
	rebuildHierarchy bool,
	projectTarget, execTarget, execVal, storyTarget string,
	execNameByID map[int]string,
	execProjByID map[int]int,
) sdk.EntityUpsertSpec {
	tid := int(t.ID)
	eid := int(t.Execution)
	pid := int(t.Project)
	if pid == 0 && eid > 0 {
		pid = execProjByID[eid]
	}

	rawFields := map[string]string{
		"assignedTo": t.AssignedTo.Display(),
	}
	if float64(t.Estimate) > 0 {
		rawFields["estimate"] = fmt.Sprintf("%.1fh", float64(t.Estimate))
	}
	attrs := applyFieldMappings(rawFields, mapping)

	var sprintLabel string
	if eid > 0 && execVal != "" {
		sprintLabel = execNameByID[eid]
	}

	var parents []sdk.EntitySyncParentLink
	if rebuildHierarchy {
		if storyTarget != "" && int(t.Story) > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType: ResourceTypeItem,
				ExternalID:   fmt.Sprintf("story:%d", int(t.Story)),
				RelationType: "CONTAINS",
			})
		} else if projectTarget != "" && pid > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType: ResourceTypeProject,
				ExternalID:   fmt.Sprintf("project:%d", pid),
				RelationType: "CONTAINS",
			})
		}
		if execTarget != "" && eid > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType:            ResourceTypeExecution,
				ExternalID:              fmt.Sprintf("execution:%d", eid),
				RelationType:            "CONTAINS",
				ReplaceSameResourceType: true,
			})
		}
	}

	desc := HTMLToMarkdown(t.Desc, client.BaseURL)
	spec := sdk.EntityUpsertSpec{
		ExternalID:     fmt.Sprintf("task:%d", tid),
		ResourceType:   ResourceTypeItem,
		ExternalURL:    client.BrowseURL("task", tid),
		EntityTypeKey:  targetType,
		Title:          t.Name,
		Description:    desc,
		Priority:       mapZenTaoPriority(int(t.Pri), mapping),
		SprintLabel:    sprintLabel,
		ExternalStatus: firstNonEmpty(t.Status, "wait"),
		Attributes:     attrs,
		ParentLinks:    parents,
		Meta: map[string]any{
			"zentaoKind": "task",
			"zentaoId":   tid,
			"execution":  eid,
			"story":      int(t.Story),
		},
	}
	spec.SyncHash = sdk.ComputeSyncHash(map[string]any{
		"kind": "task", "id": tid, "name": t.Name, "desc": desc, "status": t.Status,
		"pri": int(t.Pri), "exec": eid, "story": int(t.Story), "attrs": attrs,
	})
	return spec
}

func buildBugUpsert(
	client *Client,
	b Bug,
	targetType string,
	mapping sdk.EntityMappingConfig,
	rebuildHierarchy bool,
	productTarget, projectTarget, execTarget, execVal, storyTarget string,
	execNameByID map[int]string,
	execProjByID map[int]int,
) sdk.EntityUpsertSpec {
	bid := int(b.ID)
	eid := int(b.Execution)
	pid := int(b.Project)
	if pid == 0 && eid > 0 {
		pid = execProjByID[eid]
	}

	rawFields := map[string]string{
		"severity":    fmt.Sprintf("S%d", int(b.Severity)),
		"resolution":  b.Resolution,
		"openedBuild": string(b.OpenedBuild),
		"assignedTo":  b.AssignedTo.Display(),
		"module":      string(b.Module),
	}
	attrs := applyFieldMappings(rawFields, mapping)

	var sprintLabel string
	if eid > 0 && execVal != "" {
		sprintLabel = execNameByID[eid]
	}

	var parents []sdk.EntitySyncParentLink
	if rebuildHierarchy {
		if storyTarget != "" && int(b.Story) > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType: ResourceTypeItem,
				ExternalID:   fmt.Sprintf("story:%d", int(b.Story)),
				RelationType: "RELATES_TO",
			})
		} else if productTarget != "" && int(b.Product) > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType: ResourceTypeProduct,
				ExternalID:   fmt.Sprintf("product:%d", int(b.Product)),
				RelationType: "CONTAINS",
			})
		} else if projectTarget != "" && pid > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType: ResourceTypeProject,
				ExternalID:   fmt.Sprintf("project:%d", pid),
				RelationType: "CONTAINS",
			})
		}
		if execTarget != "" && eid > 0 {
			parents = append(parents, sdk.EntitySyncParentLink{
				ResourceType:            ResourceTypeExecution,
				ExternalID:              fmt.Sprintf("execution:%d", eid),
				RelationType:            "CONTAINS",
				ReplaceSameResourceType: true,
			})
		}
	}

	desc := HTMLToMarkdown(b.Steps, client.BaseURL)
	spec := sdk.EntityUpsertSpec{
		ExternalID:     fmt.Sprintf("bug:%d", bid),
		ResourceType:   ResourceTypeItem,
		ExternalURL:    client.BrowseURL("bug", bid),
		EntityTypeKey:  targetType,
		Title:          b.Title,
		Description:    desc,
		Priority:       mapZenTaoPriority(int(b.Pri), mapping),
		SprintLabel:    sprintLabel,
		ExternalStatus: firstNonEmpty(b.Status, "active"),
		Attributes:     attrs,
		ParentLinks:    parents,
		Meta: map[string]any{
			"zentaoKind": "bug",
			"zentaoId":   bid,
			"severity":   int(b.Severity),
			"resolution": b.Resolution,
		},
	}
	spec.SyncHash = sdk.ComputeSyncHash(map[string]any{
		"kind": "bug", "id": bid, "title": b.Title, "steps": desc, "status": b.Status,
		"severity": int(b.Severity), "resolution": b.Resolution, "pri": int(b.Pri), "exec": eid, "attrs": attrs,
	})
	return spec
}
