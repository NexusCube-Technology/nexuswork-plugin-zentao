package zentao

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
)

func setupMockZenTaoServer(t *testing.T, bugStatus *atomic.Value, storyStatus *atomic.Value, tokenCalls *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()

	mux.HandleFunc("/api.php/v1/tokens", func(w http.ResponseWriter, r *http.Request) {
		if tokenCalls != nil {
			tokenCalls.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "zt-tok-valid"})
	})

	checkAuth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Token") != "zt-tok-valid" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return false
		}
		return true
	}

	mux.HandleFunc("/api.php/v1/user", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"profile": map[string]any{"id": 1, "account": "nexuswork-bot", "realname": "研发协同机器人"},
		})
	})

	mux.HandleFunc("/api.php/v1/products", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"products": []map[string]any{
				{"id": 1, "name": "支付核心产品", "code": "PAY", "status": "normal", "desc": "<p>支付平台产品</p>"},
			},
		})
	})

	mux.HandleFunc("/api.php/v1/projects", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"projects": []map[string]any{
				{"id": 3, "name": "支付网关 2026", "code": "GW26", "model": "scrum", "status": "doing", "begin": "2026-01-01", "end": "2026-12-31"},
			},
		})
	})

	mux.HandleFunc("/api.php/v1/projects/3/executions", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"executions": []map[string]any{
				{"id": 18, "project": 3, "name": "执行 #18 · 分账稳定性", "status": "doing", "begin": "2026-12-14", "end": "2026-12-27"},
			},
		})
	})

	mux.HandleFunc("/api.php/v1/executions/18/stories", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		st := "active"
		if storyStatus != nil {
			if v, ok := storyStatus.Load().(string); ok && v != "" {
				st = v
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"stories": []map[string]any{
				{
					"id": 1024, "product": 1, "title": "支持微信分账阶梯配置",
					"spec": "<p>1. 支持阶梯比例；<br/>2. 校验总和 <strong>100%</strong></p>",
					"verify": "<ul><li>精确到分</li></ul>",
					"pri": 1, "estimate": 8, "status": st, "stage": "developing", "version": 2,
					"assignedTo": map[string]any{"account": "zhangwei", "realname": "张伟"},
				},
			},
		})
	})

	mux.HandleFunc("/api.php/v1/executions/18/tasks", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		if r.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 309, "name": "新任务", "status": "wait"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tasks": []map[string]any{
				{
					"id": 301, "project": 3, "execution": 18, "story": 1024,
					"name": "补充唯一索引与并发单测", "desc": "<p>覆盖 50 并发</p>",
					"pri": 2, "estimate": 4, "consumed": 1, "left": 3, "status": "doing",
					"assignedTo": "limin",
				},
			},
		})
	})

	mux.HandleFunc("/api.php/v1/executions/18/bugs", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		bs := "active"
		if bugStatus != nil {
			if v, ok := bugStatus.Load().(string); ok && v != "" {
				bs = v
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"bugs": []map[string]any{
				{
					"id": 508, "product": 1, "project": 3, "execution": 18, "story": 1024,
					"title": "边界金额精度丢失 1 分钱", "steps": "<p>1. 输入 10000.00</p><p>2. 多扣 0.01</p>",
					"pri": 1, "severity": 1, "status": bs, "openedBuild": []string{"build-2.5.0-rc1"},
					"assignedTo": map[string]any{"account": "wangqiang", "realname": "王强"},
				},
			},
		})
	})

	mux.HandleFunc("/api.php/v1/stories/1024", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		st := "active"
		if storyStatus != nil {
			if v, ok := storyStatus.Load().(string); ok && v != "" {
				st = v
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 1024, "product": 1, "title": "支持微信分账阶梯配置",
			"spec": "<p>校验总和 <strong>100%</strong></p>", "verify": "<p>精确到分</p>",
			"pri": 1, "estimate": 8, "status": st, "stage": "developing", "version": 2,
		})
	})

	mux.HandleFunc("/api.php/v1/tasks/301", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 301, "project": 3, "execution": 18, "story": 1024,
			"name": "补充唯一索引与并发单测", "status": "doing", "estimate": 4, "consumed": 1, "left": 3,
		})
	})

	mux.HandleFunc("/api.php/v1/tasks/301/finish", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 301, "status": "done", "consumed": 3, "left": 0})
	})

	mux.HandleFunc("/api.php/v1/bugs/508", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		bs := "active"
		if bugStatus != nil {
			if v, ok := bugStatus.Load().(string); ok && v != "" {
				bs = v
			}
		}
		res := ""
		if bs == "resolved" || bs == "closed" {
			res = "fixed"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 508, "product": 1, "project": 3, "execution": 18, "story": 1024,
			"title": "边界金额精度丢失 1 分钱", "steps": "<p>输入 10000.00 多扣 0.01</p>",
			"pri": 1, "severity": 1, "status": bs, "resolution": res, "openedBuild": "build-2.5.0-rc1",
		})
	})

	mux.HandleFunc("/api.php/v1/bugs/508/resolve", func(w http.ResponseWriter, r *http.Request) {
		if !checkAuth(w, r) {
			return
		}
		if bugStatus != nil {
			bugStatus.Store("resolved")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 508, "status": "resolved", "resolution": "fixed"})
	})

	return httptest.NewServer(mux)
}

func TestHTMLToMarkdownAndMask(t *testing.T) {
	raw := `<h3>复现步骤</h3><p>1. 请求携带 Authorization: Bearer abcdef1234567890 password=mySuperSecret123</p><ul><li>点击<strong>提交</strong></li></ul><img src="/data/upload/1.png">`
	md := HTMLToMarkdown(raw, "https://zentao.acme.com")
	if !strings.Contains(md, "### 复现步骤") {
		t.Fatalf("期望保留标题，实际：%s", md)
	}
	if !strings.Contains(md, "**提交**") {
		t.Fatalf("期望保留加粗，实际：%s", md)
	}
	if !strings.Contains(md, "https://zentao.acme.com/data/upload/1.png") {
		t.Fatalf("期望补全相对图片链接，实际：%s", md)
	}
	if strings.Contains(md, "mySuperSecret123") || strings.Contains(md, "abcdef1234567890") {
		t.Fatalf("期望敏感凭据被脱敏，实际：%s", md)
	}
}

func TestHealthAndDynamicSyncPlan(t *testing.T) {
	ResetTokenCache()
	var bugSt, storySt atomic.Value
	bugSt.Store("active")
	storySt.Store("active")
	var tokenCalls atomic.Int32

	mockZT := setupMockZenTaoServer(t, &bugSt, &storySt, &tokenCalls)
	defer mockZT.Close()

	mappingJSON, _ := json.Marshal(sdk.EntityMappingConfig{
		TypeMap: map[string]string{
			SourceTypeProject:   "entity:project",
			SourceTypeExecution: "entity:sprint",
			SourceTypeStory:     "entity:requirement",
			SourceTypeTask:      "entity:task",
			SourceTypeBug:       "entity:bug",
		},
		PriorityMap: map[string]string{"1": "P0", "2": "P1"},
		FieldMappings: map[string]string{
			"estimate":   "预计工时",
			"assignedTo": "指派人",
		},
	})

	cfg := sdk.ConfigMap{
		"zentaoBaseUrl":   mockZT.URL,
		"account":         "nexuswork-bot",
		"password":        "secret123",
		"autoSyncEnabled": "true",
		"projectIds":      "3",
		"productIds":      "1",
		"syncScope":       "active_and_wait_executions",
		"entityMapping":   string(mappingJSON),
	}

	// 1. 连通校验与元数据自省
	hResp, err := HandleHealth(context.Background(), sdk.HealthRequest{Config: cfg})
	if err != nil || !hResp.OK {
		t.Fatalf("HandleHealth 失败: err=%v resp=%+v", err, hResp)
	}
	if hResp.SyncSchema == nil || len(hResp.SyncSchema.SourceTypes) != 6 {
		t.Fatalf("期望动态发现 6 类纯类型源，实际：%d", len(hResp.SyncSchema.SourceTypes))
	}

	// 2. 定时任务增量同步：验证拓扑顺序与多父级挂载 + 执行切边标记
	jobResp, err := HandleScheduledJob(context.Background(), sdk.ScheduledJobRequest{
		JobKey: JobIncrementalSync,
		Config: cfg,
	})
	if err != nil {
		t.Fatalf("HandleScheduledJob 失败: %v", err)
	}
	// 1 project + 1 execution + 1 story + 1 task + 1 bug = 5
	if len(jobResp.EntityUpserts) != 5 {
		t.Fatalf("期望产出 5 条 entityUpserts，实际：%d (%s)", len(jobResp.EntityUpserts), jobResp.Summary)
	}
	if jobResp.EntityUpserts[0].ResourceType != ResourceTypeProject || jobResp.EntityUpserts[1].ResourceType != ResourceTypeExecution {
		t.Fatalf("期望容器按拓扑序排在最前：%s, %s", jobResp.EntityUpserts[0].ResourceType, jobResp.EntityUpserts[1].ResourceType)
	}
	foundExecReplace := false
	for _, u := range jobResp.EntityUpserts {
		if u.ExternalID == "story:1024" {
			if u.Priority != "P0" || u.Attributes["预计工时"] != "8.0h" {
				t.Fatalf("Story 映射异常: pri=%s attrs=%+v", u.Priority, u.Attributes)
			}
			for _, pl := range u.ParentLinks {
				if pl.ResourceType == ResourceTypeExecution && pl.ReplaceSameResourceType {
					foundExecReplace = true
				}
			}
		}
	}
	if !foundExecReplace {
		t.Fatalf("期望 Story 具备 ReplaceSameResourceType=true 的执行父边以支持改排自动切边")
	}
}

func TestGuardsNoDeadlockAndMCPRedLines(t *testing.T) {
	ResetTokenCache()
	var bugSt, storySt atomic.Value
	bugSt.Store("active")
	storySt.Store("changed")

	mockZT := setupMockZenTaoServer(t, &bugSt, &storySt, nil)
	defer mockZT.Close()

	cfg := sdk.ConfigMap{
		"zentaoBaseUrl": mockZT.URL,
		"account":       "nexuswork-bot",
		"password":      "secret123",
	}
	ent := sdk.EntityContext{
		EntityCode: "REL-12",
		Title:      "支付分账 v2.5 发布",
		DirectLinks: []sdk.ExternalLinkSnapshot{
			{ResourceType: ResourceTypeItem, ExternalID: "story:1024"},
			{ResourceType: ResourceTypeItem, ExternalID: "bug:508"},
		},
	}

	// 1. 需求处于 changed 态时，story_reviewed 必须拦截
	g1, _ := HandleGuard(context.Background(), sdk.GuardRequest{CapabilityKey: GuardStoryReviewed, Config: cfg, Entity: ent})
	if g1.Passed {
		t.Fatalf("需求为 changed 态时应被拦截")
	}
	storySt.Store("active")
	g1b, _ := HandleGuard(context.Background(), sdk.GuardRequest{CapabilityKey: GuardStoryReviewed, Config: cfg, Entity: ent})
	if !g1b.Passed {
		t.Fatalf("需求确认评审后应放行：%s", g1b.Message)
	}

	// 2. Bug 为 active S1 时，no_active_p1_bugs 与 linked_bugs_resolved 均拦截
	g2, _ := HandleGuard(context.Background(), sdk.GuardRequest{CapabilityKey: GuardNoActiveP1Bugs, Config: cfg, Entity: ent})
	if g2.Passed {
		t.Fatalf("存在激活 S1 Bug 时应被拦截")
	}

	// 3. MCP 写权限默认关闭时拒绝 resolve_bug
	mDenied, _ := HandleMCPTool(context.Background(), sdk.MCPToolRequest{
		ToolName:  "resolve_bug",
		Arguments: map[string]any{"bugId": 508},
		Config:    cfg,
	})
	if !mDenied.IsError {
		t.Fatalf("未开启 allowAgentResolveBug 时应拒绝执行")
	}

	// 4. 开启权限后仅置为 resolved + fixed，上线前门禁立即不死锁放行，但归档门禁 all_linked_closed 仍拦（等待 QA 关闭）
	cfg["allowAgentResolveBug"] = "true"
	mOk, _ := HandleMCPTool(context.Background(), sdk.MCPToolRequest{
		ToolName:  "resolve_bug",
		Arguments: map[string]any{"bugId": 508, "comment": "改为整型分计算"},
		Config:    cfg,
	})
	if mOk.IsError {
		t.Fatalf("开启权限后 resolve_bug 应成功：%s", mOk.Error)
	}

	gResolved, _ := HandleGuard(context.Background(), sdk.GuardRequest{CapabilityKey: GuardLinkedBugsResolved, Config: cfg, Entity: ent})
	if !gResolved.Passed {
		t.Fatalf("Bug 标记 resolved 后上线前门禁应放行（防死锁）：%s", gResolved.Message)
	}
	gClosed, _ := HandleGuard(context.Background(), sdk.GuardRequest{CapabilityKey: GuardAllLinkedClosed, Config: cfg, Entity: ent})
	if gClosed.Passed {
		t.Fatalf("QA 尚未 close 前，归档收口门禁 all_linked_closed 应继续拦截")
	}

	// 5. 永久拒绝 AI 尝试 close
	mClose, _ := HandleMCPTool(context.Background(), sdk.MCPToolRequest{
		ToolName: "close_bug",
		Config:   cfg,
	})
	if !mClose.IsError {
		t.Fatalf("应永久拒绝 close_bug")
	}
}

func TestWebhookSignatureAndSelfEchoLoopGuard(t *testing.T) {
	ResetTokenCache()
	var bugSt, storySt atomic.Value
	bugSt.Store("active")
	storySt.Store("active")
	mockZT := setupMockZenTaoServer(t, &bugSt, &storySt, nil)
	defer mockZT.Close()

	secret := "wh-top-secret"
	body := `{"objectType":"bug","objectID":508,"action":"resolved","comment":"修复完成 [nw-sync]"}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	cfg := sdk.ConfigMap{
		"zentaoBaseUrl":   mockZT.URL,
		"account":         "nexuswork-bot",
		"password":        "secret123",
		"autoSyncEnabled": "true",
		"webhookSecret":   secret,
	}

	// 错误签名拒绝
	bad, _ := HandleWebhook(context.Background(), sdk.WebhookRequest{
		Config:  cfg,
		Headers: map[string]string{"X-Webhook-Secret": "wrong"},
		Body:    body,
	})
	if bad.Accepted {
		t.Fatalf("错误签名应被拒绝")
	}

	// 正确签名 + 含 [nw-sync] 防回环标记 → 忽略自身回写
	ok, _ := HandleWebhook(context.Background(), sdk.WebhookRequest{
		Config:  cfg,
		Headers: map[string]string{"X-Hub-Signature-256": sig},
		Body:    body,
	})
	if !ok.Accepted || ok.EventType != "ignored_self_echo" {
		t.Fatalf("期望忽略自身回环事件，实际：%+v", ok)
	}
}

func TestHTTPServerEndToEnd(t *testing.T) {
	ResetTokenCache()
	var bugSt, storySt atomic.Value
	bugSt.Store("active")
	storySt.Store("active")
	mockZT := setupMockZenTaoServer(t, &bugSt, &storySt, nil)
	defer mockZT.Close()

	srv := sdk.NewServer(Manifest())
	RegisterHandlers(srv)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 校验 /manifest.json
	resp, err := http.Get(ts.URL + "/manifest.json")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /manifest.json 失败: %v", err)
	}
	resp.Body.Close()

	// 校验 /prompt-context
	reqPayload, _ := json.Marshal(sdk.PromptContextRequest{
		Config: sdk.ConfigMap{
			"zentaoBaseUrl": mockZT.URL,
			"account":       "nexuswork-bot",
			"password":      "secret123",
		},
		Entity: sdk.EntityContext{
			EntityCode: "REQ-42",
			DirectLinks: []sdk.ExternalLinkSnapshot{
				{ResourceType: ResourceTypeItem, ExternalID: "story:1024"},
			},
		},
	})
	pResp, err := http.Post(ts.URL+"/prompt-context", "application/json", bytes.NewReader(reqPayload))
	if err != nil || pResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /prompt-context 失败: %v", err)
	}
	defer pResp.Body.Close()
	var pc sdk.PromptContextResponse
	if err := json.NewDecoder(pResp.Body).Decode(&pc); err != nil {
		t.Fatalf("解析 prompt-context 失败: %v", err)
	}
	if len(pc.Snippets) == 0 || !strings.Contains(pc.Snippets[0].Content, "Story #1024") {
		t.Fatalf("期望注入禅道 Story #1024 上下文，实际：%+v", pc)
	}
}
