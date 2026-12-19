package zentao

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/NexusCube-Technology/nexuswork-plugin-sdk-go"
)

// tokenCache 按禅道实例凭据指纹缓存 API v1 Token，避免高频重登
var (
	tokenCacheMu sync.RWMutex
	tokenCache   = map[string]cachedToken{}
)

type cachedToken struct {
	token     string
	expiresAt time.Time
}

// ResetTokenCache 仅用于单元测试或强制刷新凭据缓存
func ResetTokenCache() {
	tokenCacheMu.Lock()
	tokenCache = map[string]cachedToken{}
	tokenCacheMu.Unlock()
}

// Client 禅道 REST API v1 客户端（兼容禅道 15.x ~ 21.x 开源/企业/旗舰版，零第三方依赖）
type Client struct {
	BaseURL    string // 站点根地址（不含 /api.php/v1，用于拼接浏览器链接）
	APIBaseURL string // REST API v1 根地址（<BaseURL>/api.php/v1）
	Account    string
	Password   string
	HTTPClient *http.Client
}

// NewClientFromConfig 从插件实例配置初始化禅道 REST API v1 客户端
func NewClientFromConfig(cfg sdk.ConfigMap) (*Client, error) {
	rawURL := strings.TrimSpace(cfg.Get("zentaoBaseUrl"))
	account := strings.TrimSpace(cfg.Get("account"))
	password := cfg.Get("password")

	if rawURL == "" {
		return nil, errors.New("缺少必填配置项：zentaoBaseUrl（禅道服务地址）")
	}
	if account == "" {
		return nil, errors.New("缺少必填配置项：account（禅道登录账号）")
	}
	if password == "" {
		return nil, errors.New("缺少必填配置项：password（禅道账号密码）")
	}

	baseURL, apiBaseURL, err := normalizeZenTaoURLs(rawURL)
	if err != nil {
		return nil, err
	}

	return &Client{
		BaseURL:    baseURL,
		APIBaseURL: apiBaseURL,
		Account:    account,
		Password:   password,
		HTTPClient: &http.Client{Timeout: 8 * time.Second},
	}, nil
}

func normalizeZenTaoURLs(raw string) (string, string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", "", fmt.Errorf("无效的禅道服务地址：%s", raw)
	}
	clean := u.String()
	lower := strings.ToLower(clean)
	if idx := strings.Index(lower, "/api.php/v1"); idx >= 0 {
		base := strings.TrimRight(clean[:idx], "/")
		return base, base + "/api.php/v1", nil
	}
	return clean, clean + "/api.php/v1", nil
}

// BrowseURL 构造禅道 Web 页面访问链接
func (c *Client) BrowseURL(kind string, id int) string {
	if id <= 0 {
		return c.BaseURL
	}
	switch kind {
	case "product":
		return fmt.Sprintf("%s/product-view-%d.html", c.BaseURL, id)
	case "project":
		return fmt.Sprintf("%s/project-view-%d.html", c.BaseURL, id)
	case "execution":
		return fmt.Sprintf("%s/execution-view-%d.html", c.BaseURL, id)
	case "story":
		return fmt.Sprintf("%s/story-view-%d.html", c.BaseURL, id)
	case "task":
		return fmt.Sprintf("%s/task-view-%d.html", c.BaseURL, id)
	case "bug":
		return fmt.Sprintf("%s/bug-view-%d.html", c.BaseURL, id)
	default:
		return c.BaseURL
	}
}

func (c *Client) cacheKey() string {
	sum := sha256.Sum256([]byte(c.APIBaseURL + "\x00" + c.Account + "\x00" + c.Password))
	return hex.EncodeToString(sum[:])
}

func (c *Client) getToken(ctx context.Context, forceRefresh bool) (string, error) {
	key := c.cacheKey()
	if !forceRefresh {
		tokenCacheMu.RLock()
		entry, ok := tokenCache[key]
		tokenCacheMu.RUnlock()
		if ok && entry.token != "" && time.Now().Before(entry.expiresAt) {
			return entry.token, nil
		}
	}

	payload, _ := json.Marshal(map[string]string{
		"account":  c.Account,
		"password": c.Password,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.APIBaseURL+"/tokens", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("连接禅道获取 Token 失败：%w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("禅道认证失败（HTTP %d）：%s", resp.StatusCode, extractZenTaoError(body))
	}

	var parsed struct {
		Token string `json:"token"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("解析禅道 Token 响应失败：%w", err)
	}
	if strings.TrimSpace(parsed.Token) == "" {
		msg := firstNonEmpty(parsed.Error, strings.TrimSpace(string(body)), "未返回 token")
		return "", fmt.Errorf("禅道未返回有效 Token：%s", msg)
	}

	tokenCacheMu.Lock()
	tokenCache[key] = cachedToken{
		token:     parsed.Token,
		expiresAt: time.Now().Add(20 * time.Minute),
	}
	tokenCacheMu.Unlock()
	return parsed.Token, nil
}

// doJSON 发起带自动 Token 注入与 401 自动续期重试的 JSON 请求
func (c *Client) doJSON(ctx context.Context, method, path string, reqBody any, respOut any) error {
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := c.getToken(ctx, attempt > 0)
		if err != nil {
			return err
		}

		var bodyReader io.Reader
		if reqBody != nil {
			b, mErr := json.Marshal(reqBody)
			if mErr != nil {
				return mErr
			}
			bodyReader = bytes.NewReader(b)
		}

		fullURL := c.APIBaseURL + path
		req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
		if err != nil {
			return err
		}
		req.Header.Set("Token", tok)
		req.Header.Set("Accept", "application/json")
		if reqBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}

		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			return fmt.Errorf("调用禅道接口 %s %s 失败：%w", method, path, err)
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()

		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			continue
		}
		if resp.StatusCode >= 300 {
			return fmt.Errorf("禅道接口 %s %s 返回 HTTP %d：%s", method, path, resp.StatusCode, extractZenTaoError(raw))
		}
		if respOut != nil && len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, respOut); err != nil {
				return fmt.Errorf("解析禅道响应 %s 失败：%w", path, err)
			}
		}
		return nil
	}
	return errors.New("禅道认证 Token 失效且重登失败")
}

func extractZenTaoError(raw []byte) string {
	var e struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) == nil {
		if msg := firstNonEmpty(e.Error, e.Message); msg != "" {
			return sdk.TruncateRunes(sdk.MaskSensitiveText(msg), 240)
		}
	}
	return sdk.TruncateRunes(sdk.MaskSensitiveText(strings.TrimSpace(string(raw))), 240)
}

// ==================== 灵活反序列化辅助类型（兼容多版本禅道 JSON 差异） ====================

// FlexInt 兼容禅道接口返回整数或数字字符串（如 12 或 "12" 或 ""）
type FlexInt int

func (f *FlexInt) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" || raw == `""` || raw == "false" {
		*f = 0
		return nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			*f = 0
			return nil
		}
		n, _ := strconv.Atoi(strings.TrimSpace(s))
		*f = FlexInt(n)
		return nil
	}
	var n int
	if err := json.Unmarshal(data, &n); err == nil {
		*f = FlexInt(n)
		return nil
	}
	var fl float64
	if err := json.Unmarshal(data, &fl); err == nil {
		*f = FlexInt(int(fl))
		return nil
	}
	*f = 0
	return nil
}

// FlexFloat 兼容禅道工时返回数字或字符串
type FlexFloat float64

func (f *FlexFloat) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" || raw == `""` {
		*f = 0
		return nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			*f = 0
			return nil
		}
		v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
		*f = FlexFloat(v)
		return nil
	}
	var v float64
	if err := json.Unmarshal(data, &v); err == nil {
		*f = FlexFloat(v)
	}
	return nil
}

// FlexUser 兼容禅道用户字段返回字符串（"admin"）或对象（{"account":"admin","realname":"管理员"}）
type FlexUser struct {
	Account  string
	Realname string
}

func (u *FlexUser) Display() string {
	return firstNonEmpty(strings.TrimSpace(u.Realname), strings.TrimSpace(u.Account))
}

func (u *FlexUser) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" || raw == "false" {
		return nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err == nil {
			u.Account = strings.TrimSpace(s)
			u.Realname = u.Account
		}
		return nil
	}
	if raw[0] == '{' {
		var obj struct {
			Account  string `json:"account"`
			Realname string `json:"realname"`
			Name     string `json:"name"`
		}
		if err := json.Unmarshal(data, &obj); err == nil {
			u.Account = strings.TrimSpace(obj.Account)
			u.Realname = firstNonEmpty(strings.TrimSpace(obj.Realname), strings.TrimSpace(obj.Name), u.Account)
		}
		return nil
	}
	return nil
}

// FlexString 兼容字符串、数组（如 openedBuild:["trunk"]）或对象（{"name":...}）
type FlexString string

func (fs *FlexString) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" || raw == "false" {
		*fs = ""
		return nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err == nil {
			*fs = FlexString(strings.TrimSpace(s))
		}
		return nil
	}
	if raw[0] == '[' {
		var arr []string
		if err := json.Unmarshal(data, &arr); err == nil {
			*fs = FlexString(strings.Join(arr, ", "))
		}
		return nil
	}
	if raw[0] == '{' {
		var obj struct {
			Name  string `json:"name"`
			Title string `json:"title"`
			Code  string `json:"code"`
		}
		if err := json.Unmarshal(data, &obj); err == nil {
			*fs = FlexString(firstNonEmpty(obj.Name, obj.Title, obj.Code))
		}
		return nil
	}
	*fs = FlexString(raw)
	return nil
}

// ==================== 禅道领域模型 ====================

type UserProfile struct {
	ID       FlexInt `json:"id"`
	Account  string  `json:"account"`
	Realname string  `json:"realname"`
	Email    string  `json:"email"`
}

type Product struct {
	ID     FlexInt `json:"id"`
	Name   string  `json:"name"`
	Code   string  `json:"code"`
	Status string  `json:"status"`
	Desc   string  `json:"desc"`
}

type Project struct {
	ID     FlexInt `json:"id"`
	Name   string  `json:"name"`
	Code   string  `json:"code"`
	Model  string  `json:"model"`
	Status string  `json:"status"`
	Begin  string  `json:"begin"`
	End    string  `json:"end"`
	Desc   string  `json:"desc"`
}

type Execution struct {
	ID      FlexInt `json:"id"`
	Project FlexInt `json:"project"`
	Name    string  `json:"name"`
	Code    string  `json:"code"`
	Status  string  `json:"status"`
	Begin   string  `json:"begin"`
	End     string  `json:"end"`
	Desc    string  `json:"desc"`
}

type Story struct {
	ID             FlexInt    `json:"id"`
	Product        FlexInt    `json:"product"`
	Module         FlexString `json:"module"`
	ModuleTitle    string     `json:"moduleTitle"`
	Title          string     `json:"title"`
	Spec           string     `json:"spec"`
	Verify         string     `json:"verify"`
	Pri            FlexInt    `json:"pri"`
	Estimate       FlexFloat  `json:"estimate"`
	Status         string     `json:"status"` // draft | active | changed | closed
	Stage          string     `json:"stage"`
	Version        FlexInt    `json:"version"`
	AssignedTo     FlexUser   `json:"assignedTo"`
	OpenedBy       FlexUser   `json:"openedBy"`
	LastEditedDate string     `json:"lastEditedDate"`
	ExecutionID    int        `json:"-"` // 同步上下文记录所属执行 ID
	ProjectID      int        `json:"-"` // 同步上下文记录所属项目 ID
}

type Task struct {
	ID             FlexInt   `json:"id"`
	Project        FlexInt   `json:"project"`
	Execution      FlexInt   `json:"execution"`
	Story          FlexInt   `json:"story"`
	Name           string    `json:"name"`
	Desc           string    `json:"desc"`
	Type           string    `json:"type"`
	Pri            FlexInt   `json:"pri"`
	Estimate       FlexFloat `json:"estimate"`
	Consumed       FlexFloat `json:"consumed"`
	Left           FlexFloat `json:"left"`
	Status         string    `json:"status"` // wait | doing | done | pause | cancel | closed
	AssignedTo     FlexUser  `json:"assignedTo"`
	OpenedBy       FlexUser  `json:"openedBy"`
	LastEditedDate string    `json:"lastEditedDate"`
}

type Bug struct {
	ID             FlexInt    `json:"id"`
	Product        FlexInt    `json:"product"`
	Project        FlexInt    `json:"project"`
	Execution      FlexInt    `json:"execution"`
	Story          FlexInt    `json:"story"`
	Module         FlexString `json:"module"`
	Title          string     `json:"title"`
	Steps          string     `json:"steps"`
	Type           string     `json:"type"`
	Pri            FlexInt    `json:"pri"`
	Severity       FlexInt    `json:"severity"` // 1 致命, 2 严重, 3 一般, 4 建议
	Status         string     `json:"status"`   // active | resolved | closed
	Resolution     string     `json:"resolution"`
	OpenedBuild    FlexString `json:"openedBuild"`
	ResolvedBuild  FlexString `json:"resolvedBuild"`
	AssignedTo     FlexUser   `json:"assignedTo"`
	OpenedBy       FlexUser   `json:"openedBy"`
	LastEditedDate string     `json:"lastEditedDate"`
}

// ==================== 禅道 REST API v1 调用实现 ====================

// VerifyAuth 验证禅道账号密码与 API v1 连通性
func (c *Client) VerifyAuth(ctx context.Context) (*UserProfile, error) {
	// 先显式换取 Token
	if _, err := c.getToken(ctx, true); err != nil {
		return nil, err
	}
	var resp struct {
		Profile *UserProfile `json:"profile"`
		UserProfile
	}
	if err := c.doJSON(ctx, http.MethodGet, "/user", nil, &resp); err != nil {
		return nil, err
	}
	if resp.Profile != nil && firstNonEmpty(resp.Profile.Account, resp.Profile.Realname) != "" {
		return resp.Profile, nil
	}
	if firstNonEmpty(resp.Account, resp.Realname) != "" {
		u := resp.UserProfile
		return &u, nil
	}
	return &UserProfile{Account: c.Account, Realname: c.Account}, nil
}

func (c *Client) ListProducts(ctx context.Context) ([]Product, error) {
	var resp struct {
		Products []Product `json:"products"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/products?limit=100", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Products, nil
}

func (c *Client) ListProjects(ctx context.Context) ([]Project, error) {
	var resp struct {
		Projects []Project `json:"projects"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/projects?limit=100", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Projects, nil
}

func (c *Client) ListProjectExecutions(ctx context.Context, projectID int) ([]Execution, error) {
	var resp struct {
		Executions []Execution `json:"executions"`
	}
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/projects/%d/executions?limit=100", projectID), nil, &resp); err != nil {
		return nil, err
	}
	for i := range resp.Executions {
		if int(resp.Executions[i].Project) == 0 {
			resp.Executions[i].Project = FlexInt(projectID)
		}
	}
	return resp.Executions, nil
}

func (c *Client) ListProductStories(ctx context.Context, productID int) ([]Story, error) {
	var resp struct {
		Stories []Story `json:"stories"`
	}
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/products/%d/stories?limit=100", productID), nil, &resp); err != nil {
		return nil, err
	}
	return resp.Stories, nil
}

func (c *Client) ListExecutionStories(ctx context.Context, executionID int) ([]Story, error) {
	var resp struct {
		Stories []Story `json:"stories"`
	}
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/executions/%d/stories?limit=100", executionID), nil, &resp); err != nil {
		return nil, err
	}
	for i := range resp.Stories {
		resp.Stories[i].ExecutionID = executionID
	}
	return resp.Stories, nil
}

func (c *Client) ListExecutionTasks(ctx context.Context, executionID int) ([]Task, error) {
	var resp struct {
		Tasks []Task `json:"tasks"`
	}
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/executions/%d/tasks?limit=100", executionID), nil, &resp); err != nil {
		return nil, err
	}
	for i := range resp.Tasks {
		if int(resp.Tasks[i].Execution) == 0 {
			resp.Tasks[i].Execution = FlexInt(executionID)
		}
	}
	return resp.Tasks, nil
}

func (c *Client) ListProductBugs(ctx context.Context, productID int) ([]Bug, error) {
	var resp struct {
		Bugs []Bug `json:"bugs"`
	}
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/products/%d/bugs?limit=100", productID), nil, &resp); err != nil {
		return nil, err
	}
	return resp.Bugs, nil
}

func (c *Client) ListExecutionBugs(ctx context.Context, executionID int) ([]Bug, error) {
	var resp struct {
		Bugs []Bug `json:"bugs"`
	}
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/executions/%d/bugs?limit=100", executionID), nil, &resp); err != nil {
		return nil, err
	}
	for i := range resp.Bugs {
		if int(resp.Bugs[i].Execution) == 0 {
			resp.Bugs[i].Execution = FlexInt(executionID)
		}
	}
	return resp.Bugs, nil
}

func (c *Client) GetStory(ctx context.Context, id int) (*Story, error) {
	var s Story
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/stories/%d", id), nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func (c *Client) GetTask(ctx context.Context, id int) (*Task, error) {
	var t Task
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/tasks/%d", id), nil, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (c *Client) GetBug(ctx context.Context, id int) (*Bug, error) {
	var b Bug
	if err := c.doJSON(ctx, http.MethodGet, fmt.Sprintf("/bugs/%d", id), nil, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

func (c *Client) CreateStory(ctx context.Context, productID int, title, spec, verify string, pri int) (*Story, error) {
	if pri <= 0 || pri > 4 {
		pri = 3
	}
	body := map[string]any{
		"product":  productID,
		"title":    title,
		"spec":     spec,
		"verify":   verify,
		"pri":      pri,
		"category": "feature",
		"reviewer": []string{c.Account},
	}
	var s Story
	if err := c.doJSON(ctx, http.MethodPost, "/stories", body, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func (c *Client) CreateTask(ctx context.Context, executionID int, name, desc string, pri int, estimate float64) (*Task, error) {
	if pri <= 0 || pri > 4 {
		pri = 3
	}
	if estimate <= 0 {
		estimate = 4
	}
	body := map[string]any{
		"name":       name,
		"desc":       desc,
		"type":       "devel",
		"pri":        pri,
		"estimate":   estimate,
		"assignedTo": []string{c.Account},
		"estStarted": time.Now().Format("2006-01-02"),
		"deadline":   time.Now().AddDate(0, 0, 7).Format("2006-01-02"),
	}
	var t Task
	if err := c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/executions/%d/tasks", executionID), body, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (c *Client) CreateBug(ctx context.Context, productID, executionID int, title, steps string, pri, severity int) (*Bug, error) {
	if pri <= 0 || pri > 4 {
		pri = 2
	}
	if severity <= 0 || severity > 4 {
		severity = 2
	}
	body := map[string]any{
		"title":       title,
		"steps":       steps,
		"type":        "codeerror",
		"pri":         pri,
		"severity":    severity,
		"openedBuild": []string{"trunk"},
	}
	if executionID > 0 {
		body["execution"] = executionID
	}
	var b Bug
	if err := c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/products/%d/bugs", productID), body, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// ResolveBug 将禅道缺陷标记为已解决（resolved，绝不直接关闭 close）
// 兼容不同禅道 REST API v1 版本的 resolve 端点与 PUT 降级
func (c *Client) ResolveBug(ctx context.Context, bugID int, resolution, resolvedBuild, comment string) (*Bug, error) {
	if strings.TrimSpace(resolution) == "" {
		resolution = "fixed"
	}
	if strings.TrimSpace(resolvedBuild) == "" {
		resolvedBuild = "trunk"
	}
	body := map[string]any{
		"resolution":    resolution,
		"resolvedBuild": resolvedBuild,
		"status":        "resolved",
	}
	if strings.TrimSpace(comment) != "" {
		body["comment"] = strings.TrimSpace(comment) + "\n\n" + nwSyncCommentMarker
	}

	var out Bug
	// 优先尝试标准 REST v1 PUT /bugs/{id}（禅道 18.x~21.x 支持更新 status/resolution），若失败尝试 POST /bugs/{id}/resolve
	if err := c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/bugs/%d/resolve", bugID), body, &out); err != nil {
		if putErr := c.doJSON(ctx, http.MethodPut, fmt.Sprintf("/bugs/%d", bugID), body, &out); putErr != nil {
			return nil, fmt.Errorf("标记 Bug #%d 已解决失败（resolve=%v; put=%v）", bugID, err, putErr)
		}
	}
	if int(out.ID) == 0 {
		return c.GetBug(ctx, bugID)
	}
	return &out, nil
}

// FinishTask 登记任务完成与消耗工时（推进至 done，绝不直接关闭 close）
func (c *Client) FinishTask(ctx context.Context, taskID int, consumed float64, comment string) (*Task, error) {
	if consumed <= 0 {
		consumed = 1
	}
	nowStr := time.Now().Format("2006-01-02 15:04:05")
	body := map[string]any{
		"currentConsumed": consumed,
		"consumed":        consumed,
		"left":            0,
		"status":          "done",
		"realStarted":     nowStr,
		"finishedDate":    nowStr,
	}
	if strings.TrimSpace(comment) != "" {
		body["comment"] = strings.TrimSpace(comment) + "\n\n" + nwSyncCommentMarker
	}

	var out Task
	if err := c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/tasks/%d/finish", taskID), body, &out); err != nil {
		if putErr := c.doJSON(ctx, http.MethodPut, fmt.Sprintf("/tasks/%d", taskID), body, &out); putErr != nil {
			return nil, fmt.Errorf("登记 Task #%d 完成失败（finish=%v; put=%v）", taskID, err, putErr)
		}
	}
	if int(out.ID) == 0 {
		return c.GetTask(ctx, taskID)
	}
	return &out, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
